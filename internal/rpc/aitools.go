package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/citations"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/copilot"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/knowledge"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/partition"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

func stateName(s v1.JobState) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "JOB_STATE_"))
}

// toolErr turns a handler error into text the model can act on, without
// internal details (handler errors are already client-safe).
func toolErr(err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		msg := ce.Message()
		if i := strings.Index(msg, " (request_id="); i > 0 {
			msg = msg[:i]
		}
		return errors.New(msg)
	}
	return errors.New("lookup failed")
}

// copilotRunners binds the read-only tools to this server's handlers. They
// run with the asking user's context, so RLS and roles apply unchanged.
func (s *AiServer) copilotRunners(p tenancy.Principal) map[string]copilot.Runner {
	type in = map[string]string
	parse := func(raw json.RawMessage) in {
		m := in{}
		_ = json.Unmarshal(raw, &m)
		return m
	}
	return map[string]copilot.Runner{
		copilot.ToolGetJob: func(ctx context.Context, raw json.RawMessage, seen citations.Seen, labels map[citations.Ref]string) (any, error) {
			id := strings.TrimSpace(parse(raw)["job_id"])
			resp, err := s.jobs.GetJob(ctx, &v1.GetJobRequest{Id: id})
			if err != nil {
				return nil, toolErr(err)
			}
			j := resp.GetJob()
			info := copilot.JobInfo{ID: j.GetId(), Kind: j.GetKind(), Queue: j.GetQueue(), State: stateName(j.GetState()),
				Attempts: j.GetAttempts(), MaxAttempts: j.GetMaxAttempts(), LastError: j.GetLastError(), WorkflowRunID: j.GetWorkflowRunId()}
			seen.Add("job", info.ID)
			labels[citations.Ref{Type: "job", ID: info.ID}] = info.Kind
			if info.WorkflowRunID != "" {
				seen.Add("run", info.WorkflowRunID)
				labels[citations.Ref{Type: "run", ID: info.WorkflowRunID}] = "workflow run"
			}
			if info.State == "dead" {
				jid, _ := uuid.Parse(info.ID)
				_ = s.tx(ctx, p.TenantID, func(qs *q.Queries) error {
					t, err := qs.GetTriage(ctx, q.GetTriageParams{TenantID: p.TenantID, JobID: jid})
					if err == nil {
						info.Triage = &copilot.TriageInfo{Summary: t.Summary, SuspectedCause: t.SuspectedCause, Confidence: t.Confidence}
					}
					return nil
				})
			}
			return info, nil
		},
		copilot.ToolListDeadJobs: func(ctx context.Context, raw json.RawMessage, seen citations.Seen, labels map[citations.Ref]string) (any, error) {
			resp, err := s.jobs.ListDeadJobs(ctx, &v1.ListDeadJobsRequest{Queue: parse(raw)["queue"], PageSize: 200})
			if err != nil {
				return nil, toolErr(err)
			}
			groups := map[string]*copilot.DeadGroup{}
			out := copilot.DeadJobs{Groups: []copilot.DeadGroup{}}
			for _, j := range resp.GetJobs() {
				out.Total++
				g, ok := groups[j.GetFingerprint()]
				if !ok {
					g = &copilot.DeadGroup{Fingerprint: j.GetFingerprint(), Signature: j.GetErrorSignature(),
						SampleError: firstLine(j.GetLastError(), 300), Kind: j.GetKind(),
						Queue: j.GetQueue(), SampleJobID: j.GetId()}
					groups[j.GetFingerprint()] = g
				}
				g.Count++
			}
			for _, g := range groups {
				out.Groups = append(out.Groups, *g)
				seen.Add("job", g.SampleJobID)
				labels[citations.Ref{Type: "job", ID: g.SampleJobID}] = g.Kind
				seen.Add(copilot.SeenFingerprint, g.Fingerprint)
			}
			sort.Slice(out.Groups, func(a, b int) bool {
				if out.Groups[a].Count != out.Groups[b].Count {
					return out.Groups[a].Count > out.Groups[b].Count
				}
				return out.Groups[a].Fingerprint < out.Groups[b].Fingerprint
			})
			if len(out.Groups) > 10 {
				out.Groups = out.Groups[:10]
			}
			return out, nil
		},
		copilot.ToolQueueStats: func(ctx context.Context, raw json.RawMessage, seen citations.Seen, _ map[citations.Ref]string) (any, error) {
			name := parse(raw)["queue"]
			qs, err := s.queues.ListQueues(ctx, &v1.ListQueuesRequest{PageSize: 100})
			if err != nil {
				return nil, toolErr(err)
			}
			out := []copilot.QueueInfo{}
			for _, qu := range qs.GetQueues() {
				if (name != "" && qu.GetName() != name) || (name == "" && qu.GetSystem()) {
					continue
				}
				st, err := s.queues.GetQueueStats(ctx, &v1.GetQueueStatsRequest{Name: qu.GetName()})
				if err != nil {
					return nil, toolErr(err)
				}
				seen.Add(copilot.SeenQueue, qu.GetName())
				out = append(out, copilot.QueueInfo{Name: qu.GetName(), Paused: qu.GetPaused(), Depth: st.GetDepthByState(),
					Inflight: st.GetInflight(), OldestReadyLagS: st.GetOldestReadyLag().AsDuration().Seconds(),
					DispatchedPerSec: st.GetDispatchedPerSec(), MaxConcurrency: qu.GetMaxConcurrency()})
				if len(out) == 20 {
					break
				}
			}
			if name != "" && len(out) == 0 {
				return nil, errors.New("queue " + name + " not found")
			}
			return out, nil
		},
		copilot.ToolClusterStatus: func(ctx context.Context, _ json.RawMessage, _ citations.Seen, _ map[citations.Ref]string) (any, error) {
			nodes, err := s.cluster.ListNodes(ctx, &v1.ListNodesRequest{})
			if err != nil {
				return nil, toolErr(err)
			}
			parts, err := s.cluster.ListPartitions(ctx, &v1.ListPartitionsRequest{})
			if err != nil {
				return nil, toolErr(err)
			}
			out := copilot.ClusterInfo{Nodes: []copilot.NodeInfo{}, TotalPartitions: partition.NumPartitions}
			live := map[string]bool{}
			for _, n := range nodes.GetNodes() {
				live[n.GetId()] = n.GetLive()
				out.Nodes = append(out.Nodes, copilot.NodeInfo{ID: n.GetId(), Live: n.GetLive(), Partitions: n.GetPartitionsOwned()})
			}
			owned := 0
			for _, pt := range parts.GetPartitions() {
				if pt.GetOwnerNode() != "" && live[pt.GetOwnerNode()] {
					owned++
				}
			}
			out.Unowned = partition.NumPartitions - owned
			return out, nil
		},
		copilot.ToolSearchKnowledge: func(ctx context.Context, raw json.RawMessage, seen citations.Seen, labels map[citations.Ref]string) (any, error) {
			query := strings.TrimSpace(parse(raw)["query"])
			if query == "" {
				return nil, errors.New("query is empty")
			}
			if len(query) > 500 {
				query = query[:500]
			}
			out := []copilot.KnowledgeHit{}
			err := s.tx(ctx, p.TenantID, func(qs *q.Queries) error {
				hits, err := knowledge.Related(ctx, qs, s.ai.Embedder, query, nil, 5)
				for _, h := range hits {
					id := h.DocumentID.String()
					seen.Add("doc", id)
					labels[citations.Ref{Type: "doc", ID: id}] = h.Title
					out = append(out, copilot.KnowledgeHit{DocID: id, Title: h.Title, Section: h.HeadingPath, Source: h.SourceType,
						Snippet: h.Content})
				}
				return err
			})
			if err != nil {
				return nil, errors.New("search failed")
			}
			return out, nil
		},
		copilot.ToolGetWorkflowRun: func(ctx context.Context, raw json.RawMessage, seen citations.Seen, labels map[citations.Ref]string) (any, error) {
			resp, err := s.workflows.GetWorkflowRun(ctx, &v1.GetWorkflowRunRequest{Id: strings.TrimSpace(parse(raw)["run_id"])})
			if err != nil {
				return nil, toolErr(err)
			}
			r := resp.GetRun()
			out := copilot.RunInfo{ID: r.GetId(), Workflow: r.GetWorkflowName(), State: r.GetState(), Nodes: []copilot.RunNodeInfo{}}
			seen.Add("run", out.ID)
			labels[citations.Ref{Type: "run", ID: out.ID}] = out.Workflow
			for _, n := range r.GetNodes() {
				out.Nodes = append(out.Nodes, copilot.RunNodeInfo{Node: n.GetNode(), State: stateName(n.GetState()), JobID: n.GetJobId()})
				if n.GetJobId() != "" {
					seen.Add("job", n.GetJobId())
					labels[citations.Ref{Type: "job", ID: n.GetJobId()}] = n.GetNode()
				}
			}
			return out, nil
		},
	}
}

// firstLine returns the first line of s, cut to at most n bytes on a rune boundary.
func firstLine(s string, n int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

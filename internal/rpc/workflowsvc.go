package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/shashwatpandeyoffcog/kairos/internal/dag"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
	"github.com/shashwatpandeyoffcog/kairos/internal/tenancy"
)

// WorkflowServer implements kairos.v1.WorkflowService.
type WorkflowServer struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

func (s *WorkflowServer) wrap(ctx context.Context, err error, what string) error {
	var ie errInvalid
	if errors.As(err, &ie) {
		return newErr(ctx, connect.CodeInvalidArgument, "%s", string(ie))
	}
	return dbErr(ctx, s.log, err, what)
}

func parseDefinition(raw string) (*dag.Validated, error) {
	if len(raw) > 1<<20 {
		return nil, errInvalid("definition exceeds 1 MB")
	}
	var def dag.Definition
	if err := json.Unmarshal([]byte(raw), &def); err != nil {
		return nil, errInvalid("definition is not valid JSON: " + err.Error())
	}
	if !queueName.MatchString(def.Name) {
		return nil, errInvalid("workflow name must match " + queueName.String())
	}
	v, err := dag.Validate(def)
	if err != nil {
		return nil, errInvalid(err.Error()) // includes the cycle path for cycles
	}
	return v, nil
}

func workflowToProto(w q.Workflow) *v1.Workflow {
	return &v1.Workflow{Id: w.ID.String(), Name: w.Name, Version: w.Version, DefinitionJson: string(w.Definition),
		TopoOrder: w.TopoOrder, CreatedAt: timestamppb.New(w.CreatedAt)}
}

func (s *WorkflowServer) RegisterWorkflow(ctx context.Context, req *v1.RegisterWorkflowRequest) (*v1.RegisterWorkflowResponse, error) {
	p := principal(ctx)
	v, err := parseDefinition(req.GetDefinitionJson())
	if err != nil {
		return nil, s.wrap(ctx, err, "workflow")
	}
	var out *v1.Workflow
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		hasQueue := false
		for _, n := range v.Def.Nodes {
			if n.Kind == dag.KindSleep {
				continue
			}
			if n.Queue == "" || n.JobKind == "" {
				return errInvalid(fmt.Sprintf("node %q needs queue and job_kind", n.ID))
			}
			if _, err := qs.GetQueue(ctx, q.GetQueueParams{TenantID: p.TenantID, Name: n.Queue}); err != nil {
				return errInvalid(fmt.Sprintf("node %q: queue %q does not exist", n.ID, n.Queue))
			}
			hasQueue = true
		}
		if !hasQueue {
			return errInvalid("a workflow needs at least one task or branch node")
		}
		def, _ := json.Marshal(v.Def)
		w, err := qs.InsertWorkflow(ctx, q.InsertWorkflowParams{TenantID: p.TenantID, Name: v.Def.Name, Definition: def, TopoOrder: v.TopoOrder})
		if err != nil {
			return err
		}
		out = workflowToProto(w)
		return audit(ctx, qs, p, "workflow.register", w.Name, map[string]any{"version": w.Version})
	})
	if err != nil {
		return nil, s.wrap(ctx, err, "workflow")
	}
	return &v1.RegisterWorkflowResponse{Workflow: out}, nil
}

// sleepDuration resolves a sleep node's duration from its literal or from
// the workflow input (a Go duration string or a number of seconds).
func sleepDuration(n *dag.Node, input map[string]any) (time.Duration, error) {
	if n.Sleep != "" {
		return time.ParseDuration(n.Sleep)
	}
	switch v := input[n.SleepFromInput].(type) {
	case string:
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("input %q must be a positive duration", n.SleepFromInput)
		}
		return d, nil
	case float64:
		if v <= 0 {
			return 0, fmt.Errorf("input %q must be positive", n.SleepFromInput)
		}
		return time.Duration(v * float64(time.Second)), nil
	}
	return 0, fmt.Errorf("sleep node %q: input %q missing", n.ID, n.SleepFromInput)
}

func (s *WorkflowServer) StartWorkflow(ctx context.Context, req *v1.StartWorkflowRequest) (*v1.StartWorkflowResponse, error) {
	p := principal(ctx)
	policy := orStr(req.GetFailurePolicy(), string(dag.FailFast))
	if policy != string(dag.FailFast) && policy != string(dag.Continue) {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "failure_policy must be fail_fast or continue")
	}
	input, err := structToJSON(req.GetInput())
	if err != nil || len(input) > maxPayloadBytes {
		return nil, newErr(ctx, connect.CodeInvalidArgument, "input must be JSON under 256 KB")
	}
	var inputMap map[string]any
	_ = json.Unmarshal(input, &inputMap)
	var runID uuid.UUID
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		w, err := qs.GetWorkflow(ctx, q.GetWorkflowParams{TenantID: p.TenantID, Name: req.GetName(), Version: req.GetVersion()})
		if err != nil {
			return err
		}
		v, err := parseDefinition(string(w.Definition))
		if err != nil {
			return err
		}
		runID = uuid.Must(uuid.NewV7())
		part := jobs.PartitionOf(runID)
		if _, err := qs.InsertRun(ctx, q.InsertRunParams{ID: runID, TenantID: p.TenantID, WorkflowID: w.ID, FailurePolicy: policy, Input: input}); err != nil {
			return err
		}
		queues := map[string]q.Queue{}
		var anyQueue q.Queue
		for _, n := range v.Def.Nodes {
			if n.Kind == dag.KindSleep {
				continue
			}
			qu, err := qs.GetQueue(ctx, q.GetQueueParams{TenantID: p.TenantID, Name: n.Queue})
			if err != nil {
				return errInvalid(fmt.Sprintf("node %q: queue %q does not exist", n.ID, n.Queue))
			}
			queues[n.Queue] = qu
			anyQueue = qu
		}
		ids := map[string]uuid.UUID{}
		var due []jobs.Due
		now := time.Now()
		for _, nodeID := range v.TopoOrder {
			n := v.Node(nodeID)
			id := uuid.Must(uuid.NewV7())
			ids[nodeID] = id
			qu, kind, nk := queues[n.Queue], n.JobKind, q.NodeKindTask
			var sleepMs *int64
			switch n.Kind {
			case dag.KindSleep:
				qu, kind, nk = anyQueue, "sleep", q.NodeKindSleep
				d, err := sleepDuration(n, inputMap)
				if err != nil {
					return errInvalid(err.Error())
				}
				ms := d.Milliseconds()
				sleepMs = &ms
			case dag.KindBranch:
				nk = q.NodeKindBranch
			}
			state, runAt := q.JobStateBlocked, now
			if len(n.DependsOn) == 0 {
				state = q.JobStateScheduled
				if sleepMs != nil {
					runAt = now.Add(time.Duration(*sleepMs) * time.Millisecond)
				}
			}
			payload, _ := json.Marshal(map[string]any{"input": inputMap, "node": nodeID, "run_id": runID.String()})
			job, err := qs.InsertJob(ctx, q.InsertJobParams{ID: id, TenantID: p.TenantID, QueueID: qu.ID, PartitionID: part, Kind: kind,
				NodeKind: nk, Payload: payload, State: state, RunAt: runAt, MaxAttempts: qu.DefaultMaxAttempts, TimeoutS: qu.DefaultTimeoutS,
				WorkflowRunID: &runID, WorkflowNode: &nodeID, PendingDeps: int32(len(n.DependsOn)), BranchCondition: optStr(n.When),
				SleepMs: sleepMs, Traceparent: traceparent(ctx)})
			if err != nil {
				return err
			}
			if err := jobs.Event(ctx, qs, p.TenantID, id, nil, state, actorFor(p)); err != nil {
				return err
			}
			if state == q.JobStateScheduled {
				due = append(due, jobs.Due{ID: id, Partition: part, RunAt: job.RunAt})
			}
			for _, parent := range n.DependsOn {
				if err := qs.InsertEdge(ctx, q.InsertEdgeParams{WorkflowRunID: runID, TenantID: p.TenantID, ParentJobID: ids[parent], ChildJobID: id}); err != nil {
					return err
				}
			}
		}
		return jobs.Notify(ctx, qs, due)
	})
	if err != nil {
		return nil, s.wrap(ctx, err, "workflow "+req.GetName())
	}
	r, err := s.GetWorkflowRun(ctx, &v1.GetWorkflowRunRequest{Id: runID.String()})
	if err != nil {
		return nil, err
	}
	return &v1.StartWorkflowResponse{Run: r.GetRun()}, nil
}

func (s *WorkflowServer) loadRun(ctx context.Context, qs *q.Queries, tenant, id uuid.UUID) (*v1.WorkflowRun, error) {
	r, err := qs.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.TenantID != tenant {
		return nil, errNotFound
	}
	var def dag.Definition
	_ = json.Unmarshal(r.Definition, &def)
	byID := map[string]dag.Node{}
	for _, n := range def.Nodes {
		byID[n.ID] = n
	}
	out := &v1.WorkflowRun{Id: r.ID.String(), WorkflowId: r.WorkflowID.String(), WorkflowName: r.WorkflowName, State: r.State,
		FailurePolicy: r.FailurePolicy, StartedAt: timestamppb.New(r.StartedAt), FinishedAt: tsPtr(r.FinishedAt)}
	if len(r.Input) > 0 {
		var m map[string]any
		if json.Unmarshal(r.Input, &m) == nil {
			out.Input, _ = structpb.NewStruct(m)
		}
	}
	js, err := qs.RunJobs(ctx, &id)
	if err != nil {
		return nil, err
	}
	for _, j := range js {
		n := byID[str(j.WorkflowNode)]
		kind := string(n.Kind)
		if kind == "" {
			kind = "task"
		}
		out.Nodes = append(out.Nodes, &v1.RunNode{Node: str(j.WorkflowNode), JobId: j.ID.String(), State: stateToProto(j.State),
			Kind: kind, DependsOn: n.DependsOn, When: n.When, RunAt: timestamppb.New(j.RunAt)})
	}
	return out, nil
}

var errNotFound = errors.New("not found")

func (s *WorkflowServer) GetWorkflowRun(ctx context.Context, req *v1.GetWorkflowRunRequest) (*v1.GetWorkflowRunResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetId(), "id")
	if err != nil {
		return nil, err
	}
	var out *v1.WorkflowRun
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		var err error
		out, err = s.loadRun(ctx, qs, p.TenantID, id)
		return err
	})
	if errors.Is(err, errNotFound) {
		return nil, newErr(ctx, connect.CodeNotFound, "run not found")
	}
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "run")
	}
	return &v1.GetWorkflowRunResponse{Run: out}, nil
}

func (s *WorkflowServer) CancelWorkflowRun(ctx context.Context, req *v1.CancelWorkflowRunRequest) (*v1.CancelWorkflowRunResponse, error) {
	p := principal(ctx)
	id, err := parseID(ctx, req.GetId(), "id")
	if err != nil {
		return nil, err
	}
	var out *v1.WorkflowRun
	err = tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		if _, err := s.loadRun(ctx, qs, p.TenantID, id); err != nil {
			return err
		}
		rows, err := qs.CancelRunJobs(ctx, &id)
		if err != nil {
			return err
		}
		for _, r := range rows {
			from := r.FromState
			if err := jobs.Event(ctx, qs, r.TenantID, r.ID, &from, q.JobStateCancelled, actorFor(p)); err != nil {
				return err
			}
		}
		sum, err := qs.RunTerminalSummary(ctx, &id)
		if err != nil {
			return err
		}
		if sum.Open == 0 {
			if err := qs.FinishRun(ctx, q.FinishRunParams{State: "cancelled", ID: id}); err != nil {
				return err
			}
		}
		if err := audit(ctx, qs, p, "workflow.cancel", id.String(), nil); err != nil {
			return err
		}
		out, err = s.loadRun(ctx, qs, p.TenantID, id)
		return err
	})
	if errors.Is(err, errNotFound) {
		return nil, newErr(ctx, connect.CodeNotFound, "run not found")
	}
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "run")
	}
	return &v1.CancelWorkflowRunResponse{Run: out}, nil
}

func (s *WorkflowServer) ListWorkflows(ctx context.Context, _ *v1.ListWorkflowsRequest) (*v1.ListWorkflowsResponse, error) {
	p := principal(ctx)
	resp := &v1.ListWorkflowsResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListWorkflows(ctx, p.TenantID)
		for _, w := range rows {
			resp.Workflows = append(resp.Workflows, workflowToProto(w))
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "workflows")
	}
	return resp, nil
}

func (s *WorkflowServer) ListRuns(ctx context.Context, req *v1.ListRunsRequest) (*v1.ListRunsResponse, error) {
	p := principal(ctx)
	resp := &v1.ListRunsResponse{}
	err := tenancy.Tx(ctx, s.pool, tenancy.Scope{Tenant: &p.TenantID}, func(qs *q.Queries) error {
		rows, err := qs.ListRuns(ctx, q.ListRunsParams{TenantID: p.TenantID, MaxRows: pageSize(req.GetPageSize())})
		for _, r := range rows {
			resp.Runs = append(resp.Runs, &v1.WorkflowRun{Id: r.ID.String(), WorkflowId: r.WorkflowID.String(), WorkflowName: r.WorkflowName,
				State: r.State, FailurePolicy: r.FailurePolicy, StartedAt: timestamppb.New(r.StartedAt), FinishedAt: tsPtr(r.FinishedAt)})
		}
		return err
	})
	if err != nil {
		return nil, dbErr(ctx, s.log, err, "runs")
	}
	return resp, nil
}

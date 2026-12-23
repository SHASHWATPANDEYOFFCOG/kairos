package copilot

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/llm"
)

// LocalResponder is the offline Copilot. It routes the question to tools by
// keyword, then writes an extractive answer from what the tools returned. It
// follows the same protocol as a hosted model (tool calls, then text plus
// optional propose_action calls), so the loop, citation checks and action
// validation are exercised identically.
func LocalResponder(req llm.Request) (llm.Response, error) {
	if len(req.Messages) == 0 {
		return llm.Response{}, fmt.Errorf("empty conversation")
	}
	last := req.Messages[len(req.Messages)-1]
	var results []llm.Block
	for _, b := range last.Content {
		if b.Type == "tool_result" {
			results = append(results, b)
		}
	}
	question := lastQuestion(req.Messages)
	if len(results) == 0 {
		return plan(question), nil
	}
	return answer(question, results), nil
}

var (
	uuidRe    = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	ctxJobRe  = regexp.MustCompile(`\(asked from the page of job ([0-9a-f-]{36})\.\)`)
	queueRe   = regexp.MustCompile("(?:queue|queues)\\s+[\"'`]?([a-z0-9][a-z0-9_.\\-]*)|[\"'`]?([a-z0-9][a-z0-9_.\\-]*)[\"'`]?\\s+queue\\b")
	citeRe    = regexp.MustCompile(`\s*\[\[[^\]]*\]\]`)
	stopwords = map[string]bool{"the": true, "a": true, "my": true, "which": true, "each": true, "every": true, "any": true,
		"this": true, "that": true, "our": true, "is": true, "are": true, "for": true, "in": true, "of": true, "per": true, "all": true}
)

func lastQuestion(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		for _, b := range msgs[i].Content {
			if b.Type == "text" {
				return strings.ToLower(b.Text)
			}
		}
	}
	return ""
}

func has(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func queueName(q string) string {
	for _, m := range queueRe.FindAllStringSubmatch(q, -1) {
		for _, g := range m[1:] {
			if g != "" && !stopwords[g] {
				return g
			}
		}
	}
	return ""
}

func call(id, name string, in map[string]string) llm.Block {
	raw, _ := json.Marshal(in)
	return llm.Block{Type: "tool_use", ID: id, Name: name, Input: raw}
}

func plan(q string) llm.Response {
	var calls []llm.Block
	add := func(name string, in map[string]string) {
		if len(calls) < 3 {
			calls = append(calls, call(fmt.Sprintf("local_%d", len(calls)+1), name, in))
		}
	}
	text := ctxJobRe.ReplaceAllString(q, "")
	if m := ctxJobRe.FindStringSubmatch(q); m != nil && !uuidRe.MatchString(text) {
		add(ToolGetJob, map[string]string{"job_id": m[1]})
	}
	for _, id := range uuidRe.FindAllString(text, 2) {
		if has(text, "run", "workflow") {
			add(ToolGetWorkflowRun, map[string]string{"run_id": id})
		} else {
			add(ToolGetJob, map[string]string{"job_id": id})
		}
	}
	qn := queueName(text)
	lookups := len(calls)
	if has(text, "dead", "dlq", "dead-letter", "dead letter", "failing", "failure", "failed", "errors", "replay") {
		add(ToolListDeadJobs, map[string]string{"queue": qn})
	}
	if has(text, "queue", "backlog", "depth", "lag", "throughput", "stuck", "slow", "waiting", "pause", "resume") {
		add(ToolQueueStats, map[string]string{"queue": qn})
	}
	if has(text, "node", "partition", "cluster", "leader", "failover", "scheduler", "lease") {
		add(ToolClusterStatus, map[string]string{})
	}
	if len(calls) == lookups || has(text, "how ", "why", "runbook", "explain", "should", "fix", "mean") {
		add(ToolSearchKnowledge, map[string]string{"query": strings.TrimSpace(uuidRe.ReplaceAllString(text, ""))})
	}
	return llm.Response{Content: calls}
}

var sourceRe = regexp.MustCompile(`^<tool_result source="([a-z_]+)" untrusted="true">(?s)(.*)</tool_result>$`)

func answer(q string, results []llm.Block) llm.Response {
	var parts []string
	var actions []llm.Block
	propose := func(action, target, reason string) {
		actions = append(actions, call(fmt.Sprintf("local_action_%d", len(actions)+1), ToolProposeAction,
			map[string]string{"action": action, "target": target, "reason": reason}))
	}
	for _, r := range results {
		m := sourceRe.FindStringSubmatch(r.Content)
		if m == nil {
			continue
		}
		src, body := m[1], m[2]
		if r.IsError {
			parts = append(parts, fmt.Sprintf("I couldn't complete a lookup (%s): %s", strings.ReplaceAll(src, "_", " "), body))
			continue
		}
		switch src {
		case ToolGetJob:
			var j JobInfo
			if json.Unmarshal([]byte(body), &j) != nil {
				continue
			}
			s := fmt.Sprintf("Job [[job:%s]] (%s on queue %s) is %s after %d of %d attempts.", j.ID, j.Kind, j.Queue, j.State, j.Attempts, j.MaxAttempts)
			if j.LastError != "" {
				s += fmt.Sprintf(" Its last error was %q.", clip(j.LastError, 240))
			}
			if j.WorkflowRunID != "" {
				s += fmt.Sprintf(" It is part of workflow run [[run:%s]].", j.WorkflowRunID)
			}
			if j.Triage != nil {
				s += fmt.Sprintf("\n\nTriage (%s confidence): %s %s", j.Triage.Confidence,
					citeRe.ReplaceAllString(j.Triage.Summary, ""), citeRe.ReplaceAllString(j.Triage.SuspectedCause, ""))
			}
			parts = append(parts, s)
			switch j.State {
			case "dead":
				if has(q, "retry", "rerun", "re-run", "fix", "what should", "what do") {
					propose("retry_job", j.ID, fmt.Sprintf("It is dead after %d attempts [[job:%s]]; retry once the cause is fixed.", j.Attempts, j.ID))
				}
			case "scheduled", "ready", "leased":
				if has(q, "cancel", "stop", "kill") {
					propose("cancel_job", j.ID, fmt.Sprintf("You asked to stop it, and it is still %s [[job:%s]].", j.State, j.ID))
				}
			}
		case ToolListDeadJobs:
			var d DeadJobs
			if json.Unmarshal([]byte(body), &d) != nil {
				continue
			}
			if d.Total == 0 {
				parts = append(parts, "There are no dead jobs right now.")
				continue
			}
			lines := []string{fmt.Sprintf("There are %d dead jobs in %d failure groups:", d.Total, len(d.Groups))}
			for i, g := range d.Groups {
				if i == 4 {
					break
				}
				msg := g.SampleError
				if msg == "" {
					msg = g.Signature
				}
				lines = append(lines, fmt.Sprintf("- %d × %s on %s: %q (for example [[job:%s]])", g.Count, g.Kind, g.Queue, clip(msg, 160), g.SampleJobID))
			}
			parts = append(parts, strings.Join(lines, "\n"))
			if has(q, "replay", "retry", "rerun") && len(d.Groups) > 0 {
				g := d.Groups[0]
				propose("replay_dead_jobs", g.Fingerprint, fmt.Sprintf("The largest group is %d %s jobs failing with the same error [[job:%s]]; replay it once the cause is fixed.", g.Count, g.Kind, g.SampleJobID))
			}
		case ToolQueueStats:
			var qs []QueueInfo
			if json.Unmarshal([]byte(body), &qs) != nil {
				continue
			}
			if len(qs) == 0 {
				parts = append(parts, "There are no queues yet.")
				continue
			}
			lines := []string{}
			for i, x := range qs {
				if i == 8 {
					break
				}
				l := fmt.Sprintf("- %s: %d ready, %d scheduled, %d in flight (limit %d), %d dead", x.Name, x.Depth["ready"], x.Depth["scheduled"], x.Inflight, x.MaxConcurrency, x.Depth["dead"])
				if x.OldestReadyLagS > 1 {
					l += fmt.Sprintf("; the oldest ready job has waited %.0fs", x.OldestReadyLagS)
				}
				if x.Paused {
					l += "; paused"
				}
				lines = append(lines, l)
			}
			parts = append(parts, strings.Join(lines, "\n"))
			if len(qs) == 1 {
				x := qs[0]
				switch {
				case has(q, "resume", "unpause") && x.Paused:
					propose("resume_queue", x.Name, "The queue is paused and you asked to resume it.")
				case has(q, "pause") && !x.Paused:
					propose("pause_queue", x.Name, "You asked to pause it; in-flight jobs finish and nothing new is dispatched.")
				}
			}
		case ToolClusterStatus:
			var c ClusterInfo
			if json.Unmarshal([]byte(body), &c) != nil {
				continue
			}
			live, owned := 0, 0
			for _, n := range c.Nodes {
				if n.Live {
					live++
					owned += int(n.Partitions)
				}
			}
			s := fmt.Sprintf("%d of %d scheduler nodes are live and own %d of %d partitions.", live, len(c.Nodes), owned, c.TotalPartitions)
			if c.Unowned > 0 {
				s += fmt.Sprintf(" %d partitions are unowned right now; their due jobs wait until a node takes the lease.", c.Unowned)
			}
			parts = append(parts, s)
		case ToolSearchKnowledge:
			var hits []KnowledgeHit
			if json.Unmarshal([]byte(body), &hits) != nil {
				continue
			}
			if len(hits) == 0 {
				parts = append(parts, "The knowledge base has nothing on this.")
				continue
			}
			for i, h := range hits {
				if i == 2 {
					break
				}
				where := sectionPath(h.Title, h.Section)
				parts = append(parts, fmt.Sprintf("From %s [[doc:%s]]: %s", where, h.DocID, clip(lead(h.Snippet), 320)))
			}
		case ToolGetWorkflowRun:
			var r RunInfo
			if json.Unmarshal([]byte(body), &r) != nil {
				continue
			}
			s := fmt.Sprintf("Workflow run [[run:%s]] of %s is %s.", r.ID, r.Workflow, r.State)
			var bad []string
			for _, n := range r.Nodes {
				if n.State == "dead" || n.State == "cancelled" {
					if n.JobID != "" {
						bad = append(bad, fmt.Sprintf("%s (%s, [[job:%s]])", n.Node, n.State, n.JobID))
					} else {
						bad = append(bad, n.Node+" ("+n.State+")")
					}
				}
			}
			if len(bad) > 0 {
				s += " Failed nodes: " + strings.Join(bad, ", ") + "."
			}
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "I couldn't find anything relevant to that.")
	}
	content := append([]llm.Block{{Type: "text", Text: strings.Join(parts, "\n\n")}}, actions...)
	return llm.Response{Content: content, StopReason: "end_turn"}
}

// sectionPath joins a document title and a chunk's heading path without
// repeating the title ("Poison jobs › Prevention", not "Poison jobs › Poison
// jobs > Prevention").
func sectionPath(title, section string) string {
	parts := []string{title}
	for _, p := range strings.Split(section, ">") {
		p = strings.TrimSpace(p)
		if p != "" && !strings.EqualFold(p, parts[len(parts)-1]) && !strings.EqualFold(p, title) {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " › ")
}

var listMarkRe = regexp.MustCompile(`^(?:[#>*-]+|\d+[.)])\s*`)

// lead returns the first real sentence of a snippet: headings, list markers
// and fragments too short to stand alone are skipped.
func lead(s string) string {
	for line := range strings.Lines(s) {
		l := strings.TrimSpace(line)
		for {
			t := listMarkRe.ReplaceAllString(l, "")
			if t == l {
				break
			}
			l = strings.TrimSpace(t)
		}
		if len(l) < 25 {
			continue
		}
		if i := strings.Index(l[20:], ". "); i >= 0 {
			return l[:20+i+1]
		}
		return l
	}
	return strings.TrimSpace(s)
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

//go:build integration

package e2e

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

func register(t *testing.T, c *kairos.Client, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Workflows.RegisterWorkflow(context.Background(), &v1.RegisterWorkflowRequest{DefinitionJson: string(b)}); err != nil {
		t.Fatalf("register %s: %v", path, err)
	}
}

func runWorker(t *testing.T, url, key string, queues []string, handlers map[string]kairos.Handler) func() {
	w := kairos.NewWorker(kairos.WorkerOptions{URL: url, Token: key, Queues: queues, Concurrency: 8, ID: "dag-worker"})
	for k, h := range handlers {
		w.Handle(k, h)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = w.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func waitRun(t *testing.T, e *env, c *kairos.Client, id string) *v1.WorkflowRun {
	t.Helper()
	var run *v1.WorkflowRun
	e.eventually(20*time.Second, func() bool {
		r, err := c.Workflows.GetWorkflowRun(context.Background(), &v1.GetWorkflowRunRequest{Id: id})
		if err != nil {
			t.Fatalf("get run: %v", err)
		}
		run = r.GetRun()
		return run.GetFinishedAt() != nil
	}, "workflow run to finish")
	return run
}

func states(run *v1.WorkflowRun) map[string]string {
	out := map[string]string{}
	for _, n := range run.GetNodes() {
		out[n.GetNode()] = strings.TrimPrefix(n.GetState().String(), "JOB_STATE_")
	}
	return out
}

func ok(ctx context.Context, t *kairos.Task) (any, error) { return map[string]any{"ok": true}, nil }

func TestSettlementFanOutFanIn(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	e.waitOwned(n)
	ten := e.newTenant(n, "a@example.com", map[string]int32{"settlement": 1})
	register(t, ten.admin, "../../examples/workflows/settlement.json")
	stop := runWorker(t, n.srv.URL, ten.workerKey, []string{"settlement"}, map[string]kairos.Handler{
		"settle.start": ok, "settle.fetch": ok, "settle.reconcile": ok, "settle.report": ok})
	defer stop()
	r, err := ten.admin.Workflows.StartWorkflow(context.Background(), &v1.StartWorkflowRequest{Name: "settlement"})
	if err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, e, ten.admin, r.GetRun().GetId())
	if run.GetState() != "succeeded" {
		t.Fatalf("run state %s: %v", run.GetState(), states(run))
	}
	// DAG correctness (invariant 5): reconcile started only after all three fetches finished.
	if c := e.count(`SELECT count(*) FROM jobs child JOIN workflow_edges we ON we.child_job_id = child.id
		JOIN jobs parent ON parent.id = we.parent_job_id
		WHERE child.workflow_run_id = $1 AND
		  (SELECT min(at) FROM job_events WHERE job_id = child.id AND to_state = 'leased') <
		  (SELECT max(at) FROM job_events WHERE job_id = parent.id AND to_state = 'succeeded')`, r.GetRun().GetId()); c != 0 {
		t.Fatalf("%d children leased before a parent succeeded", c)
	}
	t.Logf("settlement: %v", states(run))
}

func TestDunningBranchAndSleep(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	e.waitOwned(n)
	ten := e.newTenant(n, "a@example.com", map[string]int32{"billing": 1})
	register(t, ten.admin, "../../examples/workflows/dunning.json")
	charge := func(ctx context.Context, task *kairos.Task) (any, error) {
		status := "failed" // first charge fails; the retry succeeds
		if task.Payload["node"] == "retry" {
			status = "ok"
		}
		return map[string]any{"status": status}, nil
	}
	stop := runWorker(t, n.srv.URL, ten.workerKey, []string{"billing"}, map[string]kairos.Handler{
		"billing.charge": charge, "billing.receipt": ok, "billing.email": ok, "billing.escalate": ok})
	defer stop()
	in, _ := structpb.NewStruct(map[string]any{"retry_delay": "1s"})
	start := time.Now()
	r, err := ten.admin.Workflows.StartWorkflow(context.Background(), &v1.StartWorkflowRequest{Name: "dunning", Input: in})
	if err != nil {
		t.Fatal(err)
	}
	run := waitRun(t, e, ten.admin, r.GetRun().GetId())
	got := states(run)
	want := map[string]string{"charge": "SUCCEEDED", "receipt": "SKIPPED", "wait": "SUCCEEDED", "retry": "SUCCEEDED",
		"receipt2": "SUCCEEDED", "email": "SKIPPED", "escalate": "SKIPPED"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("node %s = %s, want %s (all: %v)", k, got[k], v, got)
		}
	}
	if run.GetState() != "succeeded" || time.Since(start) < time.Second {
		t.Fatalf("run %s after %v", run.GetState(), time.Since(start))
	}
	// The sleep node never reached a worker.
	if c := e.count(`SELECT count(*) FROM job_attempts a JOIN jobs j ON j.id = a.job_id WHERE j.workflow_run_id = $1 AND j.node_kind = 'sleep'`, r.GetRun().GetId()); c != 0 {
		t.Fatalf("sleep node had %d attempts", c)
	}
	// No skipped node ever ran.
	if c := e.count(`SELECT count(*) FROM job_attempts a JOIN jobs j ON j.id = a.job_id WHERE j.workflow_run_id = $1 AND j.state = 'skipped'`, r.GetRun().GetId()); c != 0 {
		t.Fatalf("skipped nodes ran %d attempts", c)
	}
	t.Logf("dunning: %v in %v", got, time.Since(start).Round(time.Millisecond))
}

func TestFailurePolicies(t *testing.T) {
	for _, policy := range []string{"fail_fast", "continue"} {
		t.Run(policy, func(t *testing.T) {
			e := newEnv(t)
			n := e.startNode("node-a")
			e.waitOwned(n)
			ten := e.newTenant(n, "a@example.com", map[string]int32{"settlement": 1})
			register(t, ten.admin, "../../examples/workflows/settlement.json")
			fetch := func(ctx context.Context, task *kairos.Task) (any, error) {
				if task.Payload["node"] == "fetch_mc" {
					return nil, kairos.Permanent(errors.New("mastercard API returned 403"))
				}
				if task.Payload["node"] == "fetch_visa" {
					time.Sleep(300 * time.Millisecond) // still running when fetch_mc dies
				}
				return map[string]any{"ok": true}, nil
			}
			stop := runWorker(t, n.srv.URL, ten.workerKey, []string{"settlement"}, map[string]kairos.Handler{
				"settle.start": ok, "settle.fetch": fetch, "settle.reconcile": ok, "settle.report": ok})
			defer stop()
			r, err := ten.admin.Workflows.StartWorkflow(context.Background(), &v1.StartWorkflowRequest{Name: "settlement", FailurePolicy: policy})
			if err != nil {
				t.Fatal(err)
			}
			run := waitRun(t, e, ten.admin, r.GetRun().GetId())
			got := states(run)
			if run.GetState() != "failed" || got["fetch_mc"] != "DEAD" || got["reconcile"] != "CANCELLED" || got["report"] != "CANCELLED" {
				t.Fatalf("%s: run %s nodes %v", policy, run.GetState(), got)
			}
			t.Logf("%s: %v", policy, got)
		})
	}
}

func TestRegisterRejectsCycleWithPath(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	ten := e.newTenant(n, "a@example.com", map[string]int32{"q": 1})
	def := `{"name":"loop","nodes":[{"id":"a","kind":"task","queue":"q","job_kind":"k","depends_on":["c"]},
	{"id":"b","kind":"task","queue":"q","job_kind":"k","depends_on":["a"]},{"id":"c","kind":"task","queue":"q","job_kind":"k","depends_on":["b"]}]}`
	_, err := ten.admin.Workflows.RegisterWorkflow(context.Background(), &v1.RegisterWorkflowRequest{DefinitionJson: def})
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "->") {
		t.Fatalf("want InvalidArgument with cycle path, got %v", err)
	}
	t.Logf("cycle rejected: %v", err)
}

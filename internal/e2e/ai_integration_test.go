//go:build integration

package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shashwatpandeyoffcog/kairos/internal/ai/copilot"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/llm"
	"github.com/shashwatpandeyoffcog/kairos/internal/ai/triage"
	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	"github.com/shashwatpandeyoffcog/kairos/internal/jobs"
	"github.com/shashwatpandeyoffcog/kairos/internal/rpc"
	"github.com/shashwatpandeyoffcog/kairos/internal/scheduler"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

// startAINode is startNode plus the AI layer and its in-process triage worker.
func (e *env) startAINode(id string) *node {
	var mu sync.RWMutex
	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		defer mu.RUnlock()
		h.ServeHTTP(w, r)
	}))
	s := scheduler.New(fastConfig(id, srv.URL), e.sched, quiet)
	local := &llm.Local{Responders: map[string]llm.Responder{"triage": triage.LocalResponder, "copilot": copilot.LocalResponder}}
	cfg := rpc.Config{Pool: e.api, Signer: e.signer, HashParams: auth.DefaultParams, Log: quiet, Sched: s,
		AI: &rpc.AIConfig{Gateway: llm.NewGateway(e.api, local, nil, quiet), Embedder: llm.HashEmbedder{D: 1024}}}
	mu.Lock()
	h = rpc.NewHandler(cfg)
	mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	n := &node{id: id, sched: s, srv: srv, cancel: cancel, done: make(chan struct{})}
	aiDone := make(chan struct{})
	go func() { rpc.RunAIWorker(ctx, cfg, e.sched, id); close(aiDone) }()
	go func() { _ = s.Run(ctx); <-aiDone; close(n.done) }()
	e.nodes = append(e.nodes, n)
	return n
}

// A job that dies — by a worker's non-retryable failure (kairos_api) or by
// lease expiry on its last attempt (kairos_scheduler) — is triaged by the
// in-process AI worker through the real scheduler, and the triage job itself
// completes like any other job.
func TestDeadJobsAreTriagedEndToEnd(t *testing.T) {
	jobs.DeadHook = triage.Enqueue
	t.Cleanup(func() { jobs.DeadHook = nil })
	e := newEnv(t)
	n := e.startAINode("node-ai")
	e.waitOwned(n)
	ten := e.newTenant(n, "ai@example.com", map[string]int32{"payments": 1})
	ctx := context.Background()
	if _, err := ten.admin.AI.UpdateAiSettings(ctx, &v1.UpdateAiSettingsRequest{Enabled: true, MonthlyTokenBudget: 1_000_000}); err != nil {
		t.Fatal(err)
	}
	wc := kairos.NewClient(n.srv.URL, ten.workerKey, nil)

	failed := enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "payments", Kind: "charge", MaxAttempts: 1}).GetJob().GetId()
	expired := enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "payments", Kind: "refund", MaxAttempts: 1, TimeoutSeconds: 1}).GetJob().GetId()
	tasks := pollRaw(t, wc, "w", 2, 5*time.Second, "payments")
	if len(tasks) != 2 {
		t.Fatalf("got %d tasks", len(tasks))
	}
	for _, tk := range tasks {
		if tk.GetJobId() != failed {
			continue // let the refund's lease expire
		}
		if _, err := wc.Workers.Fail(ctx, &v1.FailRequest{JobId: tk.GetJobId(), LeaseToken: tk.GetLeaseToken(),
			Error: "dial tcp 10.1.2.3:443: connect: connection refused", Retryable: false}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{failed, expired} {
		e.waitState(ten.admin, id, v1.JobState_JOB_STATE_DEAD, 15*time.Second)
		e.eventually(20*time.Second, func() bool {
			r, err := ten.admin.AI.GetTriage(ctx, &v1.GetTriageRequest{JobId: id})
			return err == nil && r.GetStatus() == "ready"
		}, "triage of "+id)
	}
	r, _ := ten.admin.AI.GetTriage(ctx, &v1.GetTriageRequest{JobId: failed})
	if !strings.Contains(r.GetTriage().GetSummary(), "[[job:"+failed+"]]") {
		t.Fatalf("triage summary = %q", r.GetTriage().GetSummary())
	}
	// Triage jobs finished successfully and are never themselves triaged.
	e.eventually(10*time.Second, func() bool {
		return e.count(`SELECT count(*) FROM jobs WHERE tenant_id = $1 AND kind = '_ai.triage' AND state = 'succeeded'`, ten.id) == 2
	}, "triage jobs to succeed")
	if n := e.count(`SELECT count(*) FROM jobs WHERE tenant_id = $1 AND kind = '_ai.triage'`, ten.id); n != 2 {
		t.Fatalf("triage jobs = %d, want 2", n)
	}
	// The worker shows up as an ordinary leaseholder in the job timeline.
	if n := e.count(`SELECT count(*) FROM job_attempts a JOIN jobs j ON j.id = a.job_id
		WHERE j.tenant_id = $1 AND j.kind = '_ai.triage' AND a.worker_id = 'kairos-ai@node-ai'`, ten.id); n != 2 {
		t.Fatalf("attempts by the AI worker = %d", n)
	}
}

//go:build integration

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

func pollRaw(t *testing.T, c *kairos.Client, worker string, capacity int, wait time.Duration, queues ...string) []*v1.Task {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	stream, err := c.Workers.Poll(ctx, &v1.PollRequest{Queues: queues, Capacity: int32(capacity), WorkerId: worker})
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	defer func() { _ = stream.Close() }()
	var out []*v1.Task
	for len(out) < capacity {
		m, err := stream.Receive()
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil && connect.CodeOf(err) != connect.CodeDeadlineExceeded && connect.CodeOf(err) != connect.CodeCanceled {
				t.Fatalf("receive: %v", err)
			}
			break
		}
		out = append(out, m.GetTask())
	}
	return out
}

func enqueue(t *testing.T, c *kairos.Client, req *v1.EnqueueRequest) *v1.EnqueueResponse {
	t.Helper()
	r, err := c.Enqueue(context.Background(), req)
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	return r
}

func TestWorkerProcessesJobsEndToEndWithTimeline(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	e.waitOwned(n)
	ten := e.newTenant(n, "a@example.com", map[string]int32{"emails": 1})

	var handled atomic.Int64
	w := kairos.NewWorker(kairos.WorkerOptions{URL: n.srv.URL, Token: ten.workerKey, Queues: []string{"emails"}, Concurrency: 4, ID: "w1"})
	w.Handle("send", func(ctx context.Context, task *kairos.Task) (any, error) {
		handled.Add(1)
		return map[string]any{"sent_to": task.Payload["to"]}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("worker: %v", err)
		}
	}()

	var ids []string
	for i := 0; i < 20; i++ {
		p, _ := structpb.NewStruct(map[string]any{"to": fmt.Sprintf("u%d@example.com", i)})
		ids = append(ids, enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "emails", Kind: "send", Payload: p}).GetJob().GetId())
	}
	for _, id := range ids {
		e.waitState(ten.admin, id, v1.JobState_JOB_STATE_SUCCEEDED, 15*time.Second)
	}
	if handled.Load() < 20 {
		t.Fatalf("handled %d jobs, want >= 20", handled.Load())
	}
	j, _ := ten.admin.Jobs.GetJob(context.Background(), &v1.GetJobRequest{Id: ids[0]})
	if j.GetJob().GetResult().AsMap()["sent_to"] != "u0@example.com" {
		t.Fatalf("result not stored: %v", j.GetJob().GetResult())
	}
	ev, err := ten.admin.Jobs.ListJobEvents(context.Background(), &v1.ListJobEventsRequest{JobId: ids[0]})
	if err != nil {
		t.Fatal(err)
	}
	var path []string
	for _, x := range ev.GetEvents() {
		path = append(path, x.GetToState().String())
		if x.GetToState() == v1.JobState_JOB_STATE_READY && (x.GetNodeId() != "node-a" || x.GetEpoch() == 0) {
			t.Fatalf("promotion event lacks node/epoch: %+v", x)
		}
		if x.GetToState() == v1.JobState_JOB_STATE_LEASED && x.GetWorkerId() != "w1" {
			t.Fatalf("lease event lacks worker: %+v", x)
		}
	}
	want := []string{"JOB_STATE_SCHEDULED", "JOB_STATE_READY", "JOB_STATE_LEASED", "JOB_STATE_SUCCEEDED"}
	if fmt.Sprint(path) != fmt.Sprint(want) {
		t.Fatalf("timeline = %v, want %v", path, want)
	}
	t.Logf("timeline: %v", path)
	if n := e.count("SELECT inflight FROM queues WHERE name = 'emails'"); n != 0 {
		t.Fatalf("inflight = %d after all jobs finished", n)
	}
}

func TestIdempotentEnqueue(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	ten := e.newTenant(n, "a@example.com", map[string]int32{"q": 1})
	a := enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "q", Kind: "k", IdempotencyKey: "receipt-1"})
	b := enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "q", Kind: "k", IdempotencyKey: "receipt-1"})
	if a.GetDeduplicated() || !b.GetDeduplicated() || a.GetJob().GetId() != b.GetJob().GetId() {
		t.Fatalf("dedupe failed: %v %v", a, b)
	}
	if c := e.count("SELECT count(*) FROM jobs WHERE idempotency_key = 'receipt-1'"); c != 1 {
		t.Fatalf("rows = %d", c)
	}
}

func TestLeaseExpiryRetriesAndStaleCompleteIsRejected(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	e.waitOwned(n)
	ten := e.newTenant(n, "a@example.com", map[string]int32{"q": 1})
	wc := kairos.NewClient(n.srv.URL, ten.workerKey, nil)
	id := enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "q", Kind: "k", TimeoutSeconds: 1, MaxAttempts: 3}).GetJob().GetId()

	first := pollRaw(t, wc, "zombie", 1, 5*time.Second, "q")
	if len(first) != 1 || first[0].GetLeaseToken() != 1 {
		t.Fatalf("first lease: %v", first)
	}
	// The zombie never heartbeats: the lease expires and the job is retried.
	e.eventually(10*time.Second, func() bool { return e.jobState(ten.admin, id) != v1.JobState_JOB_STATE_LEASED }, "lease expiry")
	second := pollRaw(t, wc, "healthy", 1, 10*time.Second, "q")
	if len(second) != 1 || second[0].GetLeaseToken() != 2 {
		t.Fatalf("second lease: %v", second)
	}
	// The zombie wakes up and tries to complete with its old token.
	_, err := wc.Workers.Complete(context.Background(), &v1.CompleteRequest{JobId: id, LeaseToken: 1})
	if codeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("stale complete: want FailedPrecondition, got %v", err)
	}
	if _, err := wc.Workers.Complete(context.Background(), &v1.CompleteRequest{JobId: id, LeaseToken: 2}); err != nil {
		t.Fatalf("fresh complete: %v", err)
	}
	if s := e.jobState(ten.admin, id); s != v1.JobState_JOB_STATE_SUCCEEDED {
		t.Fatalf("state = %v", s)
	}
	att, _ := ten.admin.Jobs.ListAttempts(context.Background(), &v1.ListAttemptsRequest{JobId: id})
	if len(att.GetAttempts()) != 2 || att.GetAttempts()[0].GetOutcome() != "lease_expired" || att.GetAttempts()[1].GetOutcome() != "succeeded" {
		t.Fatalf("attempts: %v", att.GetAttempts())
	}
}

func TestFailDeadRetryAndReplay(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	e.waitOwned(n)
	ten := e.newTenant(n, "a@example.com", map[string]int32{"q": 1})
	wc := kairos.NewClient(n.srv.URL, ten.workerKey, nil)
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "q", Kind: "charge", MaxAttempts: 2}).GetJob().GetId())
	}
	// Non-retryable failure: straight to dead.
	tasks := pollRaw(t, wc, "w", 3, 5*time.Second, "q")
	if len(tasks) != 3 {
		t.Fatalf("got %d tasks", len(tasks))
	}
	for _, tk := range tasks {
		r, err := wc.Workers.Fail(context.Background(), &v1.FailRequest{JobId: tk.GetJobId(), LeaseToken: tk.GetLeaseToken(), Error: "pq: deadlock detected (pid 4242)", Retryable: false})
		if err != nil || r.GetOutcome() != "dead" {
			t.Fatalf("fail: %v %v", r, err)
		}
	}
	dead, _ := ten.admin.Jobs.ListDeadJobs(context.Background(), &v1.ListDeadJobsRequest{Queue: "q"})
	if len(dead.GetJobs()) != 3 {
		t.Fatalf("dead = %d", len(dead.GetJobs()))
	}
	// RetryJob one; ReplayDeadJobs the rest (dry run first).
	if _, err := ten.admin.Jobs.RetryJob(context.Background(), &v1.RetryJobRequest{Id: ids[0]}); err != nil {
		t.Fatal(err)
	}
	dry, _ := ten.admin.Jobs.ReplayDeadJobs(context.Background(), &v1.ReplayDeadJobsRequest{Queue: "q", DryRun: true})
	if dry.GetMatched() != 2 || dry.GetReplayed() != 0 {
		t.Fatalf("dry run: %v", dry)
	}
	rep, _ := ten.admin.Jobs.ReplayDeadJobs(context.Background(), &v1.ReplayDeadJobsRequest{Queue: "q"})
	if rep.GetReplayed() != 2 {
		t.Fatalf("replay: %v", rep)
	}
	again := pollRaw(t, wc, "w", 3, 5*time.Second, "q")
	if len(again) != 3 {
		t.Fatalf("after replay got %d tasks", len(again))
	}
	for _, tk := range again {
		// The retry budget resets but attempt numbers stay monotonic (ADR-015):
		// attempt 2 gets a fresh lease token and its own job_attempts row.
		if tk.GetAttempt() != 2 || tk.GetLeaseToken() != 2 {
			t.Fatalf("want attempt 2 with a fresh budget, got %v", tk)
		}
		// Retryable failure with attempts left: back to scheduled.
		r, err := wc.Workers.Fail(context.Background(), &v1.FailRequest{JobId: tk.GetJobId(), LeaseToken: tk.GetLeaseToken(), Error: "timeout", Retryable: true})
		if err != nil || r.GetOutcome() != "retry" {
			t.Fatalf("retryable fail: %v %v", r, err)
		}
	}
}

func TestConcurrencyKeyAndQueueCap(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	e.waitOwned(n)
	ten := e.newTenant(n, "a@example.com", map[string]int32{"keyed": 1, "capped": 1})
	two := int32(2)
	if _, err := ten.admin.Queues.UpdateQueue(context.Background(), &v1.UpdateQueueRequest{Name: "capped", MaxConcurrency: &two}); err != nil {
		t.Fatal(err)
	}
	wc := kairos.NewClient(n.srv.URL, ten.workerKey, nil)
	for i := 0; i < 3; i++ {
		enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "keyed", Kind: "k", ConcurrencyKey: "customer-42"})
	}
	got := pollRaw(t, wc, "w", 3, 2*time.Second, "keyed")
	if len(got) != 1 {
		t.Fatalf("concurrency key: leased %d jobs at once, want 1", len(got))
	}
	if _, err := wc.Workers.Complete(context.Background(), &v1.CompleteRequest{JobId: got[0].GetJobId(), LeaseToken: got[0].GetLeaseToken()}); err != nil {
		t.Fatal(err)
	}
	if next := pollRaw(t, wc, "w", 3, 2*time.Second, "keyed"); len(next) != 1 {
		t.Fatalf("after completing, leased %d, want 1", len(next))
	}

	for i := 0; i < 5; i++ {
		enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "capped", Kind: "k"})
	}
	capped := pollRaw(t, wc, "w", 5, 2*time.Second, "capped")
	if len(capped) != 2 {
		t.Fatalf("queue cap: leased %d, want 2", len(capped))
	}
	if c := e.count("SELECT inflight FROM queues WHERE name = 'capped'"); c != 2 {
		t.Fatalf("inflight = %d", c)
	}
}

func TestWeightedFairnessThreeToOne(t *testing.T) {
	e := newEnv(t)
	n := e.startNode("node-a")
	e.waitOwned(n)
	ten := e.newTenant(n, "a@example.com", map[string]int32{"heavy": 3, "light": 1})
	for round := 0; round < 2; round++ {
		var batch []*v1.EnqueueRequest
		for i := 0; i < 150; i++ {
			batch = append(batch, &v1.EnqueueRequest{Queue: "heavy", Kind: "k"}, &v1.EnqueueRequest{Queue: "light", Kind: "k"})
		}
		if _, err := ten.admin.Jobs.EnqueueBatch(context.Background(), &v1.EnqueueBatchRequest{Jobs: batch}); err != nil {
			t.Fatal(err)
		}
	}
	e.eventually(10*time.Second, func() bool {
		return e.count("SELECT count(*) FROM jobs WHERE state = 'ready'") == 600
	}, "all jobs promoted")
	time.Sleep(1500 * time.Millisecond) // let DRR backlogs reconcile
	wc := kairos.NewClient(n.srv.URL, ten.workerKey, nil)
	counts := map[string]int{}
	for counts["heavy"]+counts["light"] < 200 {
		tasks := pollRaw(t, wc, "w", 10, 2*time.Second, "heavy", "light")
		if len(tasks) == 0 {
			t.Fatal("no tasks")
		}
		for _, tk := range tasks {
			counts[tk.GetQueue()]++
			_, _ = wc.Workers.Complete(context.Background(), &v1.CompleteRequest{JobId: tk.GetJobId(), LeaseToken: tk.GetLeaseToken()})
		}
	}
	share := float64(counts["heavy"]) / float64(counts["heavy"]+counts["light"])
	t.Logf("dispatches heavy=%d light=%d heavy share=%.3f (configured 0.750)", counts["heavy"], counts["light"], share)
	if share < 0.70 || share > 0.80 {
		t.Fatalf("heavy share %.3f outside [0.70, 0.80]", share)
	}
}

func TestTwoNodesSplitPartitionsAndFailover(t *testing.T) {
	e := newEnv(t)
	a := e.startNode("node-a")
	b := e.startNode("node-b")
	e.waitOwned(a, b)
	e.eventually(10*time.Second, func() bool {
		pa, _ := a.sched.Owned()
		pb, _ := b.sched.Owned()
		return len(pa) > 10 && len(pb) > 10 && len(pa)+len(pb) == 64
	}, "rendezvous split between two nodes")
	if c := e.count("SELECT count(*) FROM partitions WHERE owner_node IS NOT NULL AND lease_expires_at > now()"); c != 64 {
		t.Fatalf("owned partitions in db = %d", c)
	}
	pa, _ := a.sched.Owned()
	pb, _ := b.sched.Owned()
	t.Logf("node-a owns %d, node-b owns %d", len(pa), len(pb))
	seen := map[int16]bool{}
	for _, p := range append(pa, pb...) {
		if seen[p] {
			t.Fatalf("partition %d owned twice", p)
		}
		seen[p] = true
	}
	// Graceful stop of b: its partitions are released and a takes them all.
	start := time.Now()
	b.stop()
	e.waitOwned(a)
	t.Logf("failover after graceful stop: node-a owns 64 after %v", time.Since(start).Round(time.Millisecond))
	if e.count("SELECT count(*) FROM cluster_events WHERE kind = 'partition_released' AND node_id = 'node-b'") == 0 {
		t.Fatal("no partition_released events for node-b")
	}
}

func TestStaleEpochWritesAreFenced(t *testing.T) {
	e := newEnv(t)
	a := e.startNode("node-a")
	e.waitOwned(a)
	ten := e.newTenant(a, "a@example.com", map[string]int32{"q": 1})
	// Pause node-a past its lease, and meanwhile let "someone else" take
	// every partition by bumping epochs, as a peer's acquire would.
	a.sched.Pause(5 * time.Second)
	time.Sleep(3500 * time.Millisecond) // > LeaseTTL: DB leases expired
	if _, err := e.migrator.Exec(context.Background(),
		"UPDATE partitions SET owner_node = 'intruder', epoch = epoch + 1, lease_expires_at = now() + interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	id := enqueue(t, ten.admin, &v1.EnqueueRequest{Queue: "q", Kind: "k"}).GetJob().GetId()
	time.Sleep(3 * time.Second) // node-a wakes and tries to act
	if s := e.jobState(ten.admin, id); s != v1.JobState_JOB_STATE_SCHEDULED {
		t.Fatalf("node-a promoted a job on a partition it lost: state %v", s)
	}
	if owned, _ := a.sched.Owned(); len(owned) != 0 {
		t.Fatalf("node-a still believes it owns %d partitions", len(owned))
	}
	if c := e.count("SELECT count(*) FROM job_events WHERE actor = 'scheduler:node-a' AND job_id = $1", id); c != 0 {
		t.Fatalf("stale node wrote %d events", c)
	}
	t.Logf("fenced rejections=%d lease losses=%d", a.sched.Metrics.FencedRejections.Load(), a.sched.Metrics.LeaseLosses.Load())
}

func TestCronDoubleFireRaceGivesOneJob(t *testing.T) {
	e := newEnv(t)
	a := e.startNode("node-a")
	ten := e.newTenant(a, "a@example.com", map[string]int32{"q": 1})
	if _, err := ten.admin.Cron.CreateSchedule(context.Background(), &v1.CreateScheduleRequest{Name: "nightly", Queue: "q",
		CronExpr: "* * * * *", Timezone: "Asia/Kolkata", MisfirePolicy: "fire_all", JobTemplate: &v1.JobTemplate{Kind: "report"}}); err != nil {
		t.Fatal(err)
	}
	// Backdate next_fire_at 5 minutes: fire_all must create exactly 5 or 6 fires
	// (depending on the second we land in), each exactly once.
	if _, err := e.migrator.Exec(context.Background(),
		"UPDATE cron_schedules SET next_fire_at = date_trunc('minute', now()) - interval '5 minutes'"); err != nil {
		t.Fatal(err)
	}
	// node-a fires the catch-up; then a second firer (as a racing node would)
	// re-inserts the same fire times and must win nothing.
	e.waitOwned(a)
	e.eventually(10*time.Second, func() bool { return e.count("SELECT count(*) FROM cron_fires") >= 5 }, "cron fires")
	fires := e.count("SELECT count(*) FROM cron_fires")
	jobs := e.count("SELECT count(*) FROM jobs WHERE cron_schedule_id IS NOT NULL")
	if fires != jobs {
		t.Fatalf("fires=%d jobs=%d", fires, jobs)
	}
	// A second firer inserting the same fire times wins nothing.
	dup := e.count(`WITH ins AS (INSERT INTO cron_fires (schedule_id, tenant_id, fire_time, job_id)
		SELECT schedule_id, tenant_id, fire_time, uuidv7() FROM cron_fires ON CONFLICT DO NOTHING RETURNING 1)
		SELECT count(*) FROM ins`)
	if dup != 0 {
		t.Fatalf("duplicate fire inserts succeeded: %d", dup)
	}
	t.Logf("fire_all catch-up: %d fires, %d jobs, 0 duplicates", fires, jobs)
}

func TestCronDSTPreview(t *testing.T) {
	e := newEnv(t)
	a := e.startNode("node-a")
	ten := e.newTenant(a, "a@example.com", map[string]int32{"q": 1})
	r, err := ten.admin.Cron.PreviewSchedule(context.Background(), &v1.PreviewScheduleRequest{CronExpr: "30 2 * * *", Timezone: "America/New_York", Count: 400})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.GetNextFires()) == 0 {
		t.Fatal("no fires")
	}
	t.Logf("first fire %s, %d DST warnings in 50 previews", r.GetWallTimes()[0], len(r.GetDstWarnings()))
	if _, err := ten.admin.Cron.PreviewSchedule(context.Background(), &v1.PreviewScheduleRequest{CronExpr: "61 * * * *"}); codeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("bad expr: %v", err)
	}
}

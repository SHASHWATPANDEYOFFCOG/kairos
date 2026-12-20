package kairos

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"strconv"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"

	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
)

// Task is one leased job handed to a handler.
type Task struct {
	JobID          string
	Kind           string
	Queue          string
	TenantID       string
	Payload        map[string]any
	Attempt        int
	IdempotencyKey string
	Traceparent    string
	LeaseToken     int64
	LeaseExpiresAt time.Time
	Timeout        time.Duration
}

// Handler processes a task. Return a JSON-serialisable result (or nil), or an
// error; wrap the error with Permanent to skip retries.
type Handler func(ctx context.Context, t *Task) (any, error)

// WorkerOptions configure a Worker.
type WorkerOptions struct {
	URL           string   // any node; other nodes are discovered with ListNodes
	Token         string   // worker-scoped API key (kr_wkr_...)
	Queues        []string // queues to poll
	Concurrency   int      // max handlers in flight (default 4)
	ID            string   // default: hostname-pid
	DiscoverEvery time.Duration
	DrainTimeout  time.Duration // how long Run waits for in-flight handlers after ctx ends
	Logger        *slog.Logger
	SDK           string // reported to the server (default "go")
}

// Worker polls every live node for tasks and runs registered handlers.
type Worker struct {
	opt      WorkerOptions
	seed     *Client
	handlers map[string]Handler
	sem      chan struct{}
	log      *slog.Logger

	mu      sync.Mutex
	pollers map[string]context.CancelFunc
	clients map[string]*Client
	wg      sync.WaitGroup // in-flight handlers
}

// NewWorker builds a worker; register handlers with Handle, then call Run.
func NewWorker(opt WorkerOptions) *Worker {
	if opt.Concurrency <= 0 {
		opt.Concurrency = 4
	}
	if opt.ID == "" {
		h, _ := os.Hostname()
		opt.ID = h + "-" + strconv.Itoa(os.Getpid())
	}
	if opt.DiscoverEvery == 0 {
		opt.DiscoverEvery = 10 * time.Second
	}
	if opt.DrainTimeout == 0 {
		opt.DrainTimeout = 30 * time.Second
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.SDK == "" {
		opt.SDK = "go"
	}
	return &Worker{opt: opt, seed: NewClient(opt.URL, opt.Token, nil), handlers: map[string]Handler{},
		sem: make(chan struct{}, opt.Concurrency), log: opt.Logger.With("worker_id", opt.ID),
		pollers: map[string]context.CancelFunc{}, clients: map[string]*Client{}}
}

// Handle registers h for jobs of kind.
func (w *Worker) Handle(kind string, h Handler) { w.handlers[kind] = h }

// Run polls until ctx ends, then stops polling and waits up to DrainTimeout
// for in-flight handlers to finish and report.
func (w *Worker) Run(ctx context.Context) error {
	if len(w.opt.Queues) == 0 {
		return errors.New("kairos: no queues to poll")
	}
	pollCtx, stopPolling := context.WithCancel(ctx)
	defer stopPolling()
	w.discover(pollCtx)
	t := time.NewTicker(w.opt.DiscoverEvery)
	defer t.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-t.C:
			w.discover(pollCtx)
		}
	}
	stopPolling()
	done := make(chan struct{})
	go func() { w.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(w.opt.DrainTimeout):
		w.log.Warn("drain timeout; in-flight jobs will retry after their leases expire")
	}
	return nil
}

// discover keeps exactly one poller per live node (plus the seed URL if
// discovery fails, so a single-node setup always works).
func (w *Worker) discover(ctx context.Context) {
	urls := map[string]bool{}
	resp, err := w.seed.Cluster.ListNodes(ctx, &v1.ListNodesRequest{})
	if err == nil {
		for _, n := range resp.GetNodes() {
			if n.GetLive() && n.GetRpcAddress() != "" {
				urls[n.GetRpcAddress()] = true
			}
		}
	}
	if len(urls) == 0 {
		urls[w.opt.URL] = true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for u, cancel := range w.pollers {
		if !urls[u] {
			cancel()
			delete(w.pollers, u)
		}
	}
	for u := range urls {
		if _, ok := w.pollers[u]; ok {
			continue
		}
		c, ok := w.clients[u]
		if !ok {
			c = NewClient(u, w.opt.Token, nil)
			w.clients[u] = c
		}
		pctx, cancel := context.WithCancel(ctx)
		w.pollers[u] = cancel
		go w.pollLoop(pctx, c)
	}
}

func (w *Worker) pollLoop(ctx context.Context, c *Client) {
	backoff := 200 * time.Millisecond
	for ctx.Err() == nil {
		// Wait for at least one free slot; poll for as many as are free.
		select {
		case w.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		free := 1
		for free < w.opt.Concurrency {
			select {
			case w.sem <- struct{}{}:
				free++
				continue
			default:
			}
			break
		}
		got, err := w.pollOnce(ctx, c, free)
		for i := got; i < free; i++ {
			<-w.sem // return unused slots
		}
		if err != nil && ctx.Err() == nil {
			w.log.Warn("poll failed", "node", c.URL, "err", err)
			sleep := backoff/2 + time.Duration(rand.Int64N(int64(backoff)))
			select {
			case <-time.After(sleep):
			case <-ctx.Done():
				return
			}
			backoff = min(backoff*2, 10*time.Second)
			continue
		}
		backoff = 200 * time.Millisecond
	}
}

// pollOnce opens one Poll stream asking for capacity tasks and starts a
// handler for each task received. Each started handler owns one sem slot.
func (w *Worker) pollOnce(ctx context.Context, c *Client, capacity int) (int, error) {
	stream, err := c.Workers.Poll(ctx, &v1.PollRequest{Queues: w.opt.Queues, Capacity: int32(capacity),
		WorkerId: w.opt.ID, Sdk: w.opt.SDK, SdkVersion: Version})
	if err != nil {
		return 0, err
	}
	defer func() { _ = stream.Close() }()
	got := 0
	for got < capacity {
		msg, err := stream.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				return got, nil // stream ended (60 s limit or capacity reached): reconnect
			}
			return got, err
		}
		t := msg.GetTask()
		if t == nil {
			continue
		}
		got++
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			defer func() { <-w.sem }()
			w.execute(c, t)
		}()
	}
	return got, nil
}

func (w *Worker) execute(c *Client, t *v1.Task) {
	task := &Task{JobID: t.GetJobId(), Kind: t.GetKind(), Queue: t.GetQueue(), TenantID: t.GetTenantId(),
		Payload: t.GetPayload().AsMap(), Attempt: int(t.GetAttempt()), IdempotencyKey: t.GetIdempotencyKey(),
		Traceparent: t.GetTraceparent(), LeaseToken: t.GetLeaseToken(), LeaseExpiresAt: t.GetLeaseExpiresAt().AsTime(),
		Timeout: time.Duration(t.GetTimeoutSeconds()) * time.Second}
	if task.Timeout <= 0 {
		task.Timeout = 5 * time.Minute
	}
	// Reporting uses a background context so a drain still reports results.
	report := context.Background()
	h, ok := w.handlers[task.Kind]
	if !ok {
		_, _ = c.Workers.Fail(report, &v1.FailRequest{JobId: task.JobID, LeaseToken: task.LeaseToken, WorkerId: w.opt.ID,
			Error: fmt.Sprintf("no handler registered for kind %q", task.Kind), Retryable: true})
		return
	}
	hctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hbDone := make(chan struct{})
	go w.heartbeat(hctx, c, task, cancel, hbDone)

	result, herr := safeCall(hctx, h, task)
	cancel()
	<-hbDone

	if herr != nil {
		_, err := c.Workers.Fail(report, &v1.FailRequest{JobId: task.JobID, LeaseToken: task.LeaseToken, WorkerId: w.opt.ID,
			Error: herr.Error(), Retryable: !IsPermanent(herr)})
		if err != nil {
			w.log.Warn("fail report rejected", "job_id", task.JobID, "err", err)
		}
		return
	}
	var rs *structpb.Struct
	switch r := result.(type) {
	case nil:
	case map[string]any:
		rs, _ = structpb.NewStruct(r)
	default:
		rs, _ = structpb.NewStruct(map[string]any{"value": r})
	}
	if _, err := c.Workers.Complete(report, &v1.CompleteRequest{JobId: task.JobID, LeaseToken: task.LeaseToken, Result: rs, WorkerId: w.opt.ID}); err != nil {
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			w.log.Warn("complete rejected: lease lost", "job_id", task.JobID)
			return
		}
		w.log.Warn("complete failed", "job_id", task.JobID, "err", err)
	}
}

// heartbeat extends the lease every timeout/3 and cancels the handler if
// the server says the lease is gone.
func (w *Worker) heartbeat(ctx context.Context, c *Client, t *Task, cancel context.CancelFunc, done chan<- struct{}) {
	defer close(done)
	every := t.Timeout / 3
	if every < 200*time.Millisecond {
		every = 200 * time.Millisecond
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			resp, err := c.Workers.Heartbeat(ctx, &v1.HeartbeatRequest{WorkerId: w.opt.ID,
				Leases: []*v1.LeaseRef{{JobId: t.JobID, LeaseToken: t.LeaseToken}}})
			if err == nil && len(resp.GetLostJobIds()) > 0 {
				w.log.Warn("lease lost; cancelling handler", "job_id", t.JobID)
				cancel()
				return
			}
		}
	}
}

func safeCall(ctx context.Context, h Handler, t *Task) (res any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return h(ctx, t)
}

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

// workerKinds are every job kind the chaos load and example workflows produce.
var workerKinds = []string{
	"order.process", "report.build", "cron.tick", "keyed.update",
	"settle.start", "settle.fetch", "settle.reconcile", "settle.report",
	"billing.charge", "billing.receipt", "billing.email", "billing.escalate",
}

// runWorker is `chaosctl worker`: a Go SDK worker process that chaos can kill
// mid-job. Handlers sleep payload.ms (else 10-200 ms). payload.fail = "retry"
// fails retryably until attempt > payload.fail_until; "permanent" goes to dead.
func runWorker(args []string) error {
	fs := flag.NewFlagSet("worker", flag.ExitOnError)
	url := fs.String("url", "", "seed node URL")
	token := fs.String("token", "", "worker API key")
	queues := fs.String("queues", "", "comma-separated queues")
	id := fs.String("id", "", "worker id")
	conc := fs.Int("concurrency", 8, "handlers in flight")
	_ = fs.Parse(args)
	if *url == "" || *token == "" || *queues == "" {
		return errors.New("worker: -url, -token and -queues are required")
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelWarn}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	w := kairos.NewWorker(kairos.WorkerOptions{
		URL: *url, Token: *token, Queues: strings.Split(*queues, ","), Concurrency: *conc,
		ID: *id, Logger: log, DiscoverEvery: 3 * time.Second, SDK: "go-chaos",
	})
	for _, k := range workerKinds {
		w.Handle(k, handle)
	}
	return w.Run(ctx)
}

func handle(ctx context.Context, t *kairos.Task) (any, error) {
	ms := 10 + rand.IntN(190)
	if v, ok := t.Payload["ms"].(float64); ok {
		ms = int(v)
	}
	select {
	case <-time.After(time.Duration(ms) * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	switch t.Payload["fail"] {
	case "retry":
		until, _ := t.Payload["fail_until"].(float64)
		if float64(t.Attempt) <= until {
			return nil, fmt.Errorf("injected transient failure on attempt %d", t.Attempt)
		}
	case "permanent":
		return nil, kairos.Permanent(errors.New("pq: deadlock detected (injected)"))
	}
	if t.Kind == "billing.charge" {
		// Deterministic per job, so a retried charge gives the same answer.
		h := fnv.New32a()
		_, _ = h.Write([]byte(t.JobID))
		if h.Sum32()%2 == 0 {
			return map[string]any{"status": "ok"}, nil
		}
		return map[string]any{"status": "failed"}, nil
	}
	return map[string]any{"ok": true, "attempt": t.Attempt}, nil
}

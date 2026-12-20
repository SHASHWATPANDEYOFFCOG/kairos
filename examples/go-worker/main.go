// Command go-worker is a minimal Kairos worker: it sends (pretend) emails and
// runs the settlement and dunning example workflows' handlers.
//
//	KAIROS_URL=http://localhost:8080 KAIROS_TOKEN=kr_wkr_... go run ./examples/go-worker
package main

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"syscall"
	"time"

	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	w := kairos.NewWorker(kairos.WorkerOptions{
		URL:         env("KAIROS_URL", "http://localhost:8080"),
		Token:       os.Getenv("KAIROS_TOKEN"),
		Queues:      []string{"emails", "settlement", "billing"},
		Concurrency: 8,
		Logger:      log,
	})
	w.Handle("email.send", func(ctx context.Context, t *kairos.Task) (any, error) {
		to, _ := t.Payload["to"].(string)
		if to == "" {
			return nil, kairos.Permanent(errors.New("payload.to is required"))
		}
		select { // simulated SMTP latency; respects lease loss and shutdown
		case <-time.After(time.Duration(20+rand.IntN(80)) * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return map[string]any{"delivered_to": to, "attempt": t.Attempt}, nil
	})
	ok := func(context.Context, *kairos.Task) (any, error) { return map[string]any{"ok": true}, nil }
	for _, k := range []string{"settle.start", "settle.fetch", "settle.reconcile", "settle.report", "billing.receipt", "billing.email", "billing.escalate"} {
		w.Handle(k, ok)
	}
	// Branch nodes read {"status": ...} from their parent's result.
	charge := func(_ context.Context, t *kairos.Task) (any, error) {
		if rand.IntN(2) == 0 {
			return map[string]any{"status": "ok"}, nil
		}
		return map[string]any{"status": "failed"}, nil
	}
	w.Handle("billing.charge", charge)

	if err := w.Run(ctx); err != nil {
		log.Error("worker stopped", "err", err)
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

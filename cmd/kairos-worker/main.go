// Command kairos-worker is the first-party worker (architecture §6.8). It runs the
// `http.request` handler: outbound callbacks go through the SSRF-checked dialer
// and are HMAC-signed with the tenant's current signing secret, which it
// re-reads from the server every minute so rotations take effect without a restart.
//
// Environment:
//
//	KAIROS_URL           any kairos-server node (others are discovered)
//	KAIROS_TOKEN         worker-scoped API key (kr_wkr_...)
//	KAIROS_QUEUES        comma-separated queues to poll (default "callbacks")
//	CONCURRENCY          handlers in flight (default 16)
//	CALLBACK_TIMEOUT     per-callback ceiling, Go duration (default 30s)
//	KAIROS_SIGNING_SECRET optional static secret (hex); overrides fetching
package main

import (
	"context"
	"encoding/hex"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shashwatpandeyoffcog/kairos/internal/callback"
	v1 "github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1"
	kairos "github.com/shashwatpandeyoffcog/kairos/sdk/go"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("kairos-worker exited", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	url, token := os.Getenv("KAIROS_URL"), os.Getenv("KAIROS_TOKEN")
	if url == "" || token == "" {
		return errMissing("KAIROS_URL and KAIROS_TOKEN are required")
	}
	queues := strings.Split(env("KAIROS_QUEUES", "callbacks"), ",")
	concurrency, err := strconv.Atoi(env("CONCURRENCY", "16"))
	if err != nil || concurrency <= 0 {
		return errMissing("CONCURRENCY must be a positive integer")
	}
	timeout, err := time.ParseDuration(env("CALLBACK_TIMEOUT", "30s"))
	if err != nil || timeout <= 0 {
		return errMissing("CALLBACK_TIMEOUT must be a positive duration")
	}

	var secrets callback.SecretSource
	if s := os.Getenv("KAIROS_SIGNING_SECRET"); s != "" {
		secrets = callback.Static(callback.ParseSecret(s))
	} else {
		client := kairos.NewClient(url, token, nil)
		secrets = &callback.Cached{TTL: time.Minute, Fetch: func(ctx context.Context) ([]byte, error) {
			r, err := client.Workers.GetSigningSecret(ctx, &v1.GetSigningSecretRequest{})
			if err != nil {
				return nil, err
			}
			return hex.DecodeString(r.GetSecret())
		}}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	w := kairos.NewWorker(kairos.WorkerOptions{
		URL: url, Token: token, Queues: queues, Concurrency: concurrency,
		Logger: log, SDK: "kairos-worker", DrainTimeout: timeout + 5*time.Second,
	})
	w.Handle(callback.Kind, callback.New(secrets, timeout).Handle)
	log.Info("kairos-worker started", "queues", queues, "concurrency", concurrency)
	return w.Run(ctx)
}

type errMissing string

func (e errMissing) Error() string { return string(e) }

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

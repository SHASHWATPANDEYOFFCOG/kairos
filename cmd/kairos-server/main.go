// Command kairos-server serves the Kairos API and runs this node's share of
// the scheduler (partition leases, promotion, dispatch, lease expiry, cron).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	"github.com/shashwatpandeyoffcog/kairos/internal/rpc"
	"github.com/shashwatpandeyoffcog/kairos/internal/scheduler"
)

func main() {
	nodeID := os.Getenv("NODE_ID")
	if nodeID == "" {
		host, _ := os.Hostname()
		nodeID = host + "-" + strconv.Itoa(os.Getpid())
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("node_id", nodeID)
	if err := run(log, nodeID); err != nil {
		log.Error("kairos-server stopped", "err", err)
		os.Exit(1)
	}
}

func envDur(name string, def time.Duration, unit time.Duration) time.Duration {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return time.Duration(v) * unit
	}
	return def
}

func run(log *slog.Logger, nodeID string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	apiURL, schedURL := os.Getenv("DATABASE_URL_API"), os.Getenv("DATABASE_URL_SCHEDULER")
	if apiURL == "" || schedURL == "" {
		return errors.New("DATABASE_URL_API (kairos_api) and DATABASE_URL_SCHEDULER (kairos_scheduler) are required")
	}
	signer, err := auth.NewSigner([]byte(os.Getenv("JWT_SIGNING_KEY")))
	if err != nil {
		return err
	}
	apiPool, err := pgxpool.New(ctx, apiURL)
	if err != nil {
		return err
	}
	defer apiPool.Close()
	schedPool, err := pgxpool.New(ctx, schedURL)
	if err != nil {
		return err
	}
	defer schedPool.Close()

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	advertise := os.Getenv("RPC_ADVERTISE_ADDR")
	if advertise == "" {
		advertise = "http://localhost" + addr
	}
	sched := scheduler.New(scheduler.Config{
		NodeID: nodeID, RPCAddr: advertise,
		LeaseTTL:     envDur("PARTITION_LEASE_SECONDS", 10*time.Second, time.Second),
		RenewEvery:   envDur("PARTITION_RENEW_SECONDS", 2*time.Second, time.Second),
		WheelTick:    envDur("WHEEL_TICK_MS", 100*time.Millisecond, time.Millisecond),
		WheelHorizon: envDur("WHEEL_HORIZON_SECONDS", 60*time.Second, time.Second),
	}, schedPool, log)
	rate, _ := strconv.ParseFloat(os.Getenv("ENQUEUE_RATE_PER_KEY"), 64)

	cfg := rpc.Config{Pool: apiPool, Signer: signer, HashParams: auth.DefaultParams, Log: log,
		Sched: sched, EnqueueRatePerKey: rate, SecureCookies: os.Getenv("INSECURE_COOKIES") != "true", AI: buildAI(ctx, apiPool, schedPool, log)}
	handler := rpc.NewHandler(cfg)
	if os.Getenv("CHAOS_MODE") == "true" {
		// Chaos-only fault injection: simulate a stop-the-world pause in this
		// process (the scheduler stops acting; leases lapse; on waking, fenced
		// writes are rejected). Off unless CHAOS_MODE=true; bind to localhost.
		mux := http.NewServeMux()
		mux.Handle("/", handler)
		mux.HandleFunc("POST /chaos/pause", func(w http.ResponseWriter, r *http.Request) {
			secs, _ := strconv.Atoi(r.URL.Query().Get("seconds"))
			if secs <= 0 || secs > 120 {
				secs = 15
			}
			sched.Pause(time.Duration(secs) * time.Second)
			_, _ = fmt.Fprintf(w, "paused %ds\n", secs)
		})
		handler = mux
	}

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true) // gRPC clients without TLS (Caddy terminates TLS in deploys)
	srv := &http.Server{Addr: addr, Handler: handler, Protocols: protocols, ReadHeaderTimeout: 5 * time.Second}

	schedCtx, stopSched := context.WithCancel(context.Background())
	schedDone := make(chan struct{})
	go func() { _ = sched.Run(schedCtx); close(schedDone) }()
	aiDone := make(chan struct{})
	go func() { rpc.RunAIWorker(schedCtx, cfg, schedPool, nodeID); close(aiDone) }()

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("kairos-server listening", "addr", addr)

	select {
	case err := <-errc:
		stopSched()
		<-schedDone
		<-aiDone
		return err
	case <-ctx.Done():
	}
	// Drain (architecture §8 "Deploy"): stop dispatching, close streams, release
	// partition leases so peers take over immediately.
	log.Info("draining")
	sched.Drain()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	stopSched()
	<-schedDone
	<-aiDone
	return err
}

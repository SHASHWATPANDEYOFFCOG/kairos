// Command kairos-server serves the Kairos API (Phase 1: auth and queues).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	"github.com/shashwatpandeyoffcog/kairos/internal/rpc"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("node_id", os.Getenv("NODE_ID"))
	if err := run(log); err != nil {
		log.Error("kairos-server stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbURL := os.Getenv("DATABASE_URL_API")
	if dbURL == "" {
		return errors.New("DATABASE_URL_API is required (connect as kairos_api)")
	}
	signer, err := auth.NewSigner([]byte(os.Getenv("JWT_SIGNING_KEY")))
	if err != nil {
		return err
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true) // gRPC clients without TLS (Caddy terminates TLS in deploys)
	srv := &http.Server{
		Addr:              addr,
		Handler:           rpc.NewHandler(rpc.Config{Pool: pool, Signer: signer, HashParams: auth.DefaultParams, Log: log}),
		Protocols:         protocols,
		ReadHeaderTimeout: 5 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("kairos-server listening", "addr", addr)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// Drain: stop accepting, let in-flight requests finish (SPEC §8 "Deploy").
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	log.Info("draining")
	return srv.Shutdown(shutdownCtx)
}

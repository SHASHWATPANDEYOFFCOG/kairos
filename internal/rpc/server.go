package rpc

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	"github.com/shashwatpandeyoffcog/kairos/internal/gen/kairos/v1/kairosv1connect"
)

// Config wires the request path. Pool must connect as kairos_api (RLS enforced).
type Config struct {
	Pool       *pgxpool.Pool
	Signer     *auth.Signer
	HashParams auth.Params
	Log        *slog.Logger
}

// NewHandler returns the HTTP handler serving every Connect service plus
// /healthz and /readyz. One handler speaks Connect JSON (curl), gRPC and gRPC-Web.
func NewHandler(c Config) http.Handler {
	server := connect.NewServer(requestIDInterceptor, recoveryInterceptor(c.Log), authInterceptor(c.Pool, c.Signer, c.Log))
	kairosv1connect.RegisterAuthServiceHandler(server, &AuthServer{pool: c.Pool, signer: c.Signer, params: c.HashParams, log: c.Log})
	kairosv1connect.RegisterQueueServiceHandler(server, &QueueServer{pool: c.Pool, log: c.Log})

	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := c.Pool.Ping(ctx); err != nil {
			http.Error(w, "postgres unreachable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ready\n"))
	})
	return mux
}

package main

import (
	"context"
	"log/slog"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5/pgxpool"
)

// extraServices registers services from later layers (the AI layer hooks in
// here). It returns nil when there is nothing extra to register.
func extraServices(_ context.Context, _ *pgxpool.Pool, _ *pgxpool.Pool, _ *slog.Logger) func(*connect.Server) {
	return nil
}

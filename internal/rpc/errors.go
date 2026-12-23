// Package rpc implements the Connect handlers and interceptors.
package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type requestIDKey struct{}

func requestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// newErr builds a client-visible error carrying the request id (architecture §5).
// Connect v2 sends only locally built *connect.Error values to clients, so
// internal error text can't leak by accident.
func newErr(ctx context.Context, code connect.Code, format string, args ...any) error {
	return connect.NewError(code, fmt.Sprintf(format, args...)+" (request_id="+requestID(ctx)+")")
}

// dbErr maps store errors to Connect codes and logs anything unexpected.
func dbErr(ctx context.Context, log *slog.Logger, err error, what string) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return newErr(ctx, connect.CodeNotFound, "%s not found", what)
	case errors.As(err, &pgErr) && pgErr.Code == "23505": // unique_violation
		return newErr(ctx, connect.CodeAlreadyExists, "%s already exists", what)
	case errors.As(err, &pgErr) && pgErr.Code == "23514": // check_violation
		return newErr(ctx, connect.CodeInvalidArgument, "%s violates a constraint", what)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	log.ErrorContext(ctx, "store error", "what", what, "err", err, "request_id", requestID(ctx))
	return newErr(ctx, connect.CodeInternal, "internal error")
}

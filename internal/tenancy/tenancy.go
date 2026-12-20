// Package tenancy carries the authenticated principal through a request and
// opens tenant-scoped transactions on the kairos_api pool.
package tenancy

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/auth"
	"github.com/shashwatpandeyoffcog/kairos/internal/store/q"
)

// Principal is who is calling. The tenant always comes from the credential
// (JWT claim or API key row), never from a request field.
type Principal struct {
	TenantID uuid.UUID
	UserID   *uuid.UUID // nil for API keys
	Role     auth.Role
	Scope    auth.Scope // "" for JWT sessions
	Actor    string     // "user:<id>" or "apikey:<prefix>", recorded in audit_log
}

type ctxKey struct{}

// With attaches a principal to ctx.
func With(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// From returns the principal, if authenticated.
func From(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(Principal)
	return p, ok
}

// Scope selects what the transaction may see under RLS.
type Scope struct {
	Tenant *uuid.UUID // sets app.tenant_id
	User   *uuid.UUID // sets app.user_id (memberships lookup at login)
}

// Tx runs fn in one transaction with the scope applied via
// set_config(name, value, is_local => true), the parameterised form of
// SET LOCAL: the setting dies with the transaction, so a pooled connection
// can never carry one tenant's id into another request.
func Tx(ctx context.Context, pool *pgxpool.Pool, s Scope, fn func(*q.Queries) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // no-op after Commit
	if s.Tenant != nil {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", s.Tenant.String()); err != nil {
			return fmt.Errorf("set tenant: %w", err)
		}
	}
	if s.User != nil {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.user_id', $1, true)", s.User.String()); err != nil {
			return fmt.Errorf("set user: %w", err)
		}
	}
	if err := fn(q.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

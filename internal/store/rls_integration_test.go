//go:build integration

package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/shashwatpandeyoffcog/kairos/internal/store/storetest"
)

// asRole runs fn in a transaction as `role`, with app.tenant_id set (if non-nil)
// exactly the way the request path sets it: set_config(..., true) = SET LOCAL.
func asRole(t *testing.T, pool *pgxpool.Pool, role string, tenant *uuid.UUID, fn func(pgx.Tx)) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	if tenant != nil {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenant.String()); err != nil {
			t.Fatal(err)
		}
	}
	fn(tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func seed(t *testing.T, pool *pgxpool.Pool) (a, b uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	a, b = uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, id := range []uuid.UUID{a, b} {
		if _, err := pool.Exec(ctx, "INSERT INTO tenants (id, name) VALUES ($1, $2)", id, "t-"+id.String()[:8]); err != nil {
			t.Fatal(err)
		}
	}
	// Near-identical data in both tenants: same queue names.
	for _, q := range []string{"emails", "reports", "webhooks"} {
		for _, id := range []uuid.UUID{a, b} {
			if _, err := pool.Exec(ctx, "INSERT INTO queues (tenant_id, name) VALUES ($1, $2)", id, q); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO api_keys (tenant_id, name, prefix, hash, scope) VALUES ($1, 'k', 'kr_live_bbbbbbbb', 'h', 'full')`, b); err != nil {
		t.Fatal(err)
	}
	return a, b
}

// SPEC §4 and Phase 1 gate: a query with its WHERE deliberately removed still
// cannot read another tenant's rows.
func TestRLSUnfilteredQueryReturnsZeroForeignRows(t *testing.T) {
	pool := storetest.New(t)
	a, _ := seed(t, pool)
	ctx := context.Background()

	asRole(t, pool, "kairos_api", &a, func(tx pgx.Tx) {
		rows, err := tx.Query(ctx, "SELECT tenant_id FROM queues") // no WHERE on purpose
		if err != nil {
			t.Fatal(err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			t.Fatal(err)
		}
		foreign := 0
		for _, id := range ids {
			if id != a {
				foreign++
			}
		}
		t.Logf("tenant A unfiltered SELECT: %d rows, %d foreign", len(ids), foreign)
		if foreign != 0 || len(ids) != 3 {
			t.Fatalf("got %d rows with %d foreign; want 3 own and 0 foreign", len(ids), foreign)
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM tenants").Scan(&n); err != nil || n != 1 {
			t.Fatalf("tenants visible = %d (%v), want 1", n, err)
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM api_keys").Scan(&n); err != nil || n != 0 {
			t.Fatalf("tenant A sees %d of tenant B's API keys", n)
		}
	})
}

func TestRLSNoTenantSeesNothing(t *testing.T) {
	pool := storetest.New(t)
	seed(t, pool)
	asRole(t, pool, "kairos_api", nil, func(tx pgx.Tx) {
		var n int
		if err := tx.QueryRow(context.Background(), "SELECT count(*) FROM queues").Scan(&n); err != nil || n != 0 {
			t.Fatalf("no tenant set: %d rows visible (%v), want 0", n, err)
		}
	})
}

func TestRLSWritesAreFenced(t *testing.T) {
	pool := storetest.New(t)
	a, b := seed(t, pool)
	ctx := context.Background()
	asRole(t, pool, "kairos_api", &a, func(tx pgx.Tx) {
		tag, err := tx.Exec(ctx, "UPDATE queues SET paused = true WHERE tenant_id = $1", b)
		if err != nil || tag.RowsAffected() != 0 {
			t.Fatalf("cross-tenant UPDATE affected %d rows (%v)", tag.RowsAffected(), err)
		}
		_, err = tx.Exec(ctx, "SAVEPOINT s")
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(ctx, "INSERT INTO queues (tenant_id, name) VALUES ($1, 'smuggled')", b)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" { // insufficient_privilege: WITH CHECK
			t.Fatalf("cross-tenant INSERT err = %v, want SQLSTATE 42501", err)
		}
		_, _ = tx.Exec(ctx, "ROLLBACK TO SAVEPOINT s")
	})
}

// SET LOCAL must not leak through a pooled connection into the next transaction.
func TestRLSTenantDoesNotLeakAcrossTransactions(t *testing.T) {
	pool := storetest.New(t)
	a, _ := seed(t, pool)
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	tx, _ := conn.Begin(ctx)
	_, _ = tx.Exec(ctx, "SET LOCAL ROLE kairos_api")
	_, _ = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", a.String())
	_ = tx.Commit(ctx)

	tx, _ = conn.Begin(ctx) // same physical connection
	defer func() { _ = tx.Rollback(ctx) }()
	_, _ = tx.Exec(ctx, "SET LOCAL ROLE kairos_api")
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM queues").Scan(&n); err != nil || n != 0 {
		t.Fatalf("next transaction on the same connection sees %d rows; tenant leaked", n)
	}
}

func TestSchedulerBypassesRLSAndAuthLookupWorksWithoutTenant(t *testing.T) {
	pool := storetest.New(t)
	seed(t, pool)
	ctx := context.Background()
	asRole(t, pool, "kairos_scheduler", nil, func(tx pgx.Tx) {
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM queues").Scan(&n); err != nil || n != 6 {
			t.Fatalf("scheduler sees %d queues (%v), want all 6", n, err)
		}
	})
	asRole(t, pool, "kairos_api", nil, func(tx pgx.Tx) {
		var scope string
		if err := tx.QueryRow(ctx, "SELECT scope FROM auth_lookup_api_key('kr_live_bbbbbbbb')").Scan(&scope); err != nil || scope != "full" {
			t.Fatalf("auth lookup without tenant = %q, %v", scope, err)
		}
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM api_keys").Scan(&n); err != nil || n != 0 {
			t.Fatalf("direct api_keys read without tenant returned %d rows", n)
		}
	})
}

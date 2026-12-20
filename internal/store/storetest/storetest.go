// Package storetest gives integration tests a fresh, fully migrated database.
//
// It needs KAIROS_TEST_DATABASE_URL: a superuser (migrator) URL to an existing
// database such as "postgres". Each call creates kairos_test_<random>, applies
// the embedded migrations and drops the database when the test ends. CI points
// it at the Compose Postgres; locally at any Postgres 18.
package storetest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/shashwatpandeyoffcog/kairos/db"
)

// New returns a pool connected as the migrator (superuser) to a fresh database.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	pool, _ := NewWithURL(t)
	return pool
}

// AsRole opens a pool on the same database as a login role such as
// kairos_api, whose password is KAIROS_TEST_ROLE_PASSWORD (default
// "kairos_dev_only", matching db/init/002-dev-roles.sql).
func AsRole(t testing.TB, dbURL, role string) *pgxpool.Pool {
	t.Helper()
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	pw := os.Getenv("KAIROS_TEST_ROLE_PASSWORD")
	if pw == "" {
		pw = "kairos_dev_only"
	}
	u.User = url.UserPassword(role, pw)
	pool, err := pgxpool.New(context.Background(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		t.Fatalf("connect as %s (does the role have LOGIN and a password?): %v", role, err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// NewWithURL is New that also returns the migrator URL of the fresh database.
func NewWithURL(t testing.TB) (*pgxpool.Pool, string) {
	t.Helper()
	base := os.Getenv("KAIROS_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("KAIROS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	name := "kairos_test_" + hex.EncodeToString(suffix)

	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})

	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	sqlDB, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	goose.SetBaseFS(db.Migrations)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		t.Fatal(err)
	}
	if err := goose.UpContext(ctx, sqlDB, "migrations"); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_ = sqlDB.Close()

	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, u.String()
}

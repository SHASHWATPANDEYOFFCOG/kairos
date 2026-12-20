// Command kairos-migrate applies the embedded goose migrations.
//
//	kairos-migrate [up|down|status]   (DATABASE_URL_MIGRATOR or DATABASE_URL)
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"

	_ "github.com/jackc/pgx/v5/stdlib" // database/sql driver "pgx"
	"github.com/pressly/goose/v3"

	"github.com/shashwatpandeyoffcog/kairos/db"
)

func main() {
	cmd := "up"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	url := os.Getenv("DATABASE_URL_MIGRATOR")
	if url == "" {
		url = os.Getenv("DATABASE_URL")
	}
	if url == "" {
		fmt.Fprintln(os.Stderr, "set DATABASE_URL_MIGRATOR")
		os.Exit(2)
	}
	if err := run(context.Background(), url, cmd); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, url, cmd string) error {
	conn, err := sql.Open("pgx", url)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	goose.SetBaseFS(db.Migrations)
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	return goose.RunContext(ctx, cmd, conn, "migrations")
}

// Package db embeds the SQL migrations so the migrate command and the
// integration tests apply exactly the files in db/migrations.
package db

import "embed"

//go:embed migrations/*.sql
var Migrations embed.FS

// Package migrations embeds the SQL migration files. schema_migrations stores
// a checksum of each file, so an applied file must not change.
package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

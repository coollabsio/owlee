// Package migrations embeds the SQL migration files. The Rust and the Go
// binary read the same files, so a checksum in schema_migrations matches both.
package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

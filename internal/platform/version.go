// Package platform is the shared base of Owlee: configuration, the
// SQLite/Postgres access layer, migrations, password hashing, identifiers,
// timestamps, and RFC 9457 problem bodies.
package platform

// Version is written to schema_migrations.app_version and sent in the
// User-Agent of outbound requests. It equals the Cargo workspace version:
// builds that ship set it with
// -ldflags "-X github.com/coollabsio/owlee/internal/platform.Version=$(scripts/version.sh)".
var Version = "0.1.0"

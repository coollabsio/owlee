// Package platform is the shared base of Owlee: configuration, the
// SQLite/Postgres access layer, migrations, password hashing, identifiers,
// timestamps, and RFC 9457 problem bodies.
package platform

// Version is the Owlee version. It is written to schema_migrations.app_version
// and sent in the User-Agent of outbound requests. scripts/version.sh reads and
// sets it; see RELEASE.md.
const Version = "0.1.0"

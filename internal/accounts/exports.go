package accounts

import (
	"context"
	"errors"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// ErrNoSMTP is SendMail's error when neither a saved mail server nor
// OWLEE_SMTP_* is configured. Its text is the reason Rust records on a
// "skipped" email delivery.
var ErrNoSMTP = errors.New("SMTP is not configured. Save a mail server in Admin, or set OWLEE_SMTP_HOST and OWLEE_SMTP_FROM.")

// MailError is a mail that SendMail could not hand to the server. Reason is
// at most 500 characters. Transient is true when a later attempt may pass: a
// connection or TLS failure, a timeout, or an SMTP 4xx reply. A bad address
// or an SMTP 5xx reply is not transient.
type MailError struct {
	Reason    string
	Transient bool
}

func (e *MailError) Error() string { return e.Reason }

// SendMail sends one text/plain mail through the effective mail server: the
// one saved in instance settings, else OWLEE_SMTP_*. It returns ErrNoSMTP
// when there is none (Rust records the delivery as "skipped"), and a
// *MailError otherwise on failure. The From header is the server's from
// address. The connection uses implicit TLS on the configured port, with
// PLAIN or LOGIN auth when a username and password are set, and a 60 second
// network timeout, as Rust's lettre `relay` transport does. App.Outbox does
// not capture these mails: Rust sends channel mail even in tests.
// (notify::send for the "email" provider, notify::send_email)
func SendMail(ctx context.Context, a *app.App, to, subject, text string) error {
	smtp, ok := effectiveSMTP(ctx, a)
	if !ok {
		return ErrNoSMTP
	}
	return sendEmail(ctx, smtp, to, subject, text)
}

// RecordName is the TXT record that proves ownership of domain.
func RecordName(domain string) string { return "_owlee-verify." + domain }

// RecordValue is the TXT value the record must hold.
func RecordValue(token string) string { return "owlee-verify=" + token }

// MapResolver answers TXT lookups from a map, for tests. Names are matched
// without a trailing dot and in lower case. An unknown name has no records.
type MapResolver struct{ records syncMap }

// Set replaces the records of name.
func (m *MapResolver) Set(name string, values []string) { m.records.set(dnsKey(name), values) }

func (m *MapResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	return m.records.get(dnsKey(name)), nil
}

// DefaultProjectColor is the color of a project created without one.
const DefaultProjectColor = "#4f46e5"

// CreatedWorkspace is a new workspace and its first project.
type CreatedWorkspace struct {
	WorkspaceID platform.ID
	ProjectID   platform.ID
}

// CreateWorkspace inserts a workspace, the owner membership, and a first
// project named projectName. Run it in a BeginImmediate transaction.
// (workspaces::create_workspace)
func CreateWorkspace(ctx context.Context, tx platform.Querier, ownerID platform.ID, name, projectName string, now platform.TimestampMillis) (CreatedWorkspace, error) {
	return createWorkspace(ctx, tx, ownerID, name, projectName, now)
}

// InsertMembership does nothing when the user is already a member.
func InsertMembership(ctx context.Context, tx platform.Querier, workspaceID, userID platform.ID, role app.Role, now platform.TimestampMillis) error {
	return insertMembership(ctx, tx, workspaceID, userID, role, now)
}

// InsertProject inserts a project. The caller checks that the name is free.
func InsertProject(ctx context.Context, tx platform.Querier, id, workspaceID platform.ID, name, color string, now platform.TimestampMillis) error {
	return insertProject(ctx, tx, id, workspaceID, name, color, now)
}

// MarkInitialized finishes setup without a token, with rootUserID as the
// root user. `owlee seed` uses it for the demo owner. (setup::mark_initialized)
func MarkInitialized(ctx context.Context, db *platform.Database, rootUserID platform.ID, now platform.TimestampMillis) error {
	return markInitialized(ctx, db, rootUserID, now)
}

// SetupComplete reports whether setup has run. (setup::is_complete)
func SetupComplete(ctx context.Context, db platform.Querier) (bool, error) {
	return isComplete(ctx, db)
}

// PermitSignup saves a placeholder mail server and opens registration. Tests
// on a reused Postgres database call it when setup already ran.
// (instance_settings::permit_signup)
func PermitSignup(ctx context.Context, db *platform.Database) error {
	return permitSignup(ctx, db)
}

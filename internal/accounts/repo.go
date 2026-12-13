package accounts

import (
	"context"
	"database/sql"

	"github.com/coollabsio/owlee/internal/platform"
)

const dayMillis = 86_400_000

type account struct {
	id                platform.ID
	email             string
	displayName       string
	installationAdmin bool
	disabled          bool
	workspaceCount    int64
	lastActiveAt      platform.NullTimestamp
}

func countUsers(ctx context.Context, db platform.Querier) (int64, error) {
	var count int64
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) AS n FROM users").Scan(&count)
	return count, err
}

func listAccounts(ctx context.Context, db platform.Querier) ([]account, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT id, email, display_name, installation_admin, disabled_at, last_active_at, "+
			"(SELECT COUNT(*) FROM memberships m WHERE m.user_id = users.id) AS workspace_count "+
			"FROM users ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []account
	for rows.Next() {
		var row account
		var admin int64
		var disabledAt sql.NullInt64
		if err := rows.Scan(&row.id, &row.email, &row.displayName, &admin, &disabledAt, &row.lastActiveAt, &row.workspaceCount); err != nil {
			return nil, err
		}
		row.installationAdmin = admin != 0
		row.disabled = disabledAt.Valid
		out = append(out, row)
	}
	return out, rows.Err()
}

func setInstallationAdmin(ctx context.Context, db platform.Querier, id platform.ID, admin bool, now platform.TimestampMillis) (bool, error) {
	result, err := db.ExecContext(ctx, "UPDATE users SET installation_admin = $1, updated_at = $2 WHERE id = $3",
		platform.Bit(admin), now.Millis(), id.String())
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

func insertUser(ctx context.Context, db platform.Querier, id platform.ID, email, normalized, displayName, passwordHash string, now platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx,
		"INSERT INTO users (id, email, normalized_email, display_name, password_hash, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $6)",
		id.String(), email, normalized, displayName, passwordHash, now.Millis())
	return err
}

func revokeToken(ctx context.Context, db platform.Querier, tokenHash string, now platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx, "UPDATE sessions SET revoked_at = $1 WHERE token_hash = $2 AND revoked_at IS NULL",
		now.Millis(), tokenHash)
	return err
}

// setPassword also uses up every recovery link of the user, so a link mailed
// before the new password cannot replace it.
func setPassword(ctx context.Context, db *platform.Database, userID platform.ID, passwordHash string, now platform.TimestampMillis) error {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE users SET password_hash = $1, updated_at = $2 WHERE id = $3",
		passwordHash, now.Millis(), userID.String()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE email_tokens SET used_at = $1 WHERE user_id = $2 AND purpose = $3 AND used_at IS NULL",
		now.Millis(), userID.String(), string(purposeRecovery)); err != nil {
		return err
	}
	return tx.Commit()
}

type session struct {
	id             platform.ID
	tokenHash      string
	createdAt      platform.TimestampMillis
	lastActivityAt platform.TimestampMillis
}

// listSessions is the live sessions of one user, newest first.
func listSessions(ctx context.Context, db platform.Querier, userID platform.ID, now platform.TimestampMillis) ([]session, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT id, token_hash, created_at, last_activity_at FROM sessions "+
			"WHERE user_id = $1 AND revoked_at IS NULL AND idle_expires_at > $2 AND absolute_expires_at > $2 "+
			"ORDER BY created_at DESC, id DESC",
		userID.String(), now.Millis())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []session
	for rows.Next() {
		var row session
		if err := rows.Scan(&row.id, &row.tokenHash, &row.createdAt, &row.lastActivityAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// revokeUserSessions revokes every live session of the user except the one
// with keepTokenHash ("" keeps none).
func revokeUserSessions(ctx context.Context, db platform.Querier, userID platform.ID, keepTokenHash string, now platform.TimestampMillis) error {
	_, err := db.ExecContext(ctx,
		"UPDATE sessions SET revoked_at = $1 "+
			"WHERE user_id = $2 AND revoked_at IS NULL AND token_hash <> $3",
		now.Millis(), userID.String(), keepTokenHash)
	return err
}

type purpose string

const (
	purposeRegister purpose = "register"
	purposeRecovery purpose = "recovery"
)

type emailToken struct {
	email  string
	userID *platform.ID
}

func insertEmailToken(ctx context.Context, db platform.Querier, tokenHash string, p purpose, email string, userID *platform.ID, now, expiresAt platform.TimestampMillis) error {
	var user any
	if userID != nil {
		user = userID.String()
	}
	_, err := db.ExecContext(ctx,
		"INSERT INTO email_tokens (token_hash, purpose, email, user_id, expires_at, created_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6)",
		tokenHash, string(p), email, user, expiresAt.Millis(), now.Millis())
	return err
}

// emailTokenLive reports whether consumeEmailToken would accept the token now. It uses nothing up.
func emailTokenLive(ctx context.Context, db platform.Querier, tokenHash string, p purpose, now platform.TimestampMillis) (bool, error) {
	var one int64
	err := db.QueryRowContext(ctx,
		"SELECT 1 FROM email_tokens "+
			"WHERE token_hash = $1 AND purpose = $2 AND used_at IS NULL AND expires_at > $3",
		tokenHash, string(p), now.Millis()).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// consumeEmailToken marks a live token used and returns it. A second call for
// the same token, even a concurrent one, gets nil.
func consumeEmailToken(ctx context.Context, db platform.Querier, tokenHash string, p purpose, now platform.TimestampMillis) (*emailToken, error) {
	result, err := db.ExecContext(ctx,
		"UPDATE email_tokens SET used_at = $1 "+
			"WHERE token_hash = $2 AND purpose = $3 AND used_at IS NULL AND expires_at > $1",
		now.Millis(), tokenHash, string(p))
	if err != nil {
		return nil, err
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return nil, err
	}
	var token emailToken
	var userID platform.NullID
	if err := db.QueryRowContext(ctx, "SELECT email, user_id FROM email_tokens WHERE token_hash = $1", tokenHash).Scan(&token.email, &userID); err != nil {
		return nil, err
	}
	token.userID = userID.Ptr()
	return &token, nil
}

type auditEvent struct {
	ID platform.ID `json:"id"`
	// nil when the actor's account is gone.
	Actor        *auditActor              `json:"actor"`
	Action       string                   `json:"action"`
	ResourceType string                   `json:"resource_type"`
	ResourceID   *string                  `json:"resource_id"`
	OccurredAt   platform.TimestampMillis `json:"occurred_at"`
}

type auditActor struct {
	ID          platform.ID `json:"id"`
	Email       string      `json:"email"`
	DisplayName string      `json:"display_name"`
}

// auditPage is a workspace's audit events, newest first, after `(occurred_at,
// id)` of the previous page.
func auditPage(ctx context.Context, db platform.Querier, workspaceID platform.ID, beforeAt int64, beforeID string, fetch int64) ([]auditEvent, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT a.id, a.action, a.resource_type, a.resource_id, a.occurred_at, "+
			"u.id AS actor_id, u.email, u.display_name FROM audit_events a "+
			"LEFT JOIN users u ON u.id = a.actor_id "+
			"WHERE a.workspace_id = $1 "+
			"AND (a.occurred_at < $2 OR (a.occurred_at = $2 AND a.id < $3)) "+
			"ORDER BY a.occurred_at DESC, a.id DESC LIMIT $4",
		workspaceID.String(), beforeAt, beforeID, fetch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []auditEvent{}
	for rows.Next() {
		var event auditEvent
		var resourceID, email, displayName sql.NullString
		var actorID platform.NullID
		if err := rows.Scan(&event.ID, &event.Action, &event.ResourceType, &resourceID, &event.OccurredAt,
			&actorID, &email, &displayName); err != nil {
			return nil, err
		}
		if resourceID.Valid {
			event.ResourceID = &resourceID.String
		}
		if actorID.Valid {
			event.Actor = &auditActor{ID: actorID.ID, Email: email.String, DisplayName: displayName.String}
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

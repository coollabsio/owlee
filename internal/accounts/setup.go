package accounts

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// One-time installation setup. A fresh database gets one opaque token (hash
// stored, 30 minute lifetime). Completing setup creates the root user with a
// first workspace and project, marks installation_state initialized, and
// deletes every setup token. Setup cannot run again.

const setupTokenLifetimeMillis = 30 * 60 * 1000

var (
	errSetupComplete     = errors.New("setup is already complete and cannot run again")
	errInvalidSetupToken = errors.New("the setup token is invalid or expired")
	errSetupEmailTaken   = errors.New("an account with that email already exists")
)

type newOwner struct {
	token           string
	email           string
	normalizedEmail string
	displayName     string
	passwordHash    string
}

func isComplete(ctx context.Context, db platform.Querier) (bool, error) {
	var initialized int64
	err := db.QueryRowContext(ctx,
		"SELECT COALESCE((SELECT initialized FROM installation_state WHERE id = 1), 0) AS n").Scan(&initialized)
	return initialized != 0, err
}

func initializeSetupToken(ctx context.Context, db *platform.Database, now platform.TimestampMillis) (string, bool, error) {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	if err := ensureState(ctx, tx); err != nil {
		return "", false, err
	}
	initialized, err := readInitialized(ctx, tx)
	if err != nil || initialized != 0 {
		return "", false, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM setup_tokens WHERE expires_at <= $1", now.Millis()); err != nil {
		return "", false, err
	}
	var count int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) AS n FROM setup_tokens").Scan(&count); err != nil {
		return "", false, err
	}
	if count != 0 {
		return "", false, tx.Commit()
	}
	token, err := insertSetupToken(ctx, tx, now)
	if err != nil {
		return "", false, err
	}
	return token, true, tx.Commit()
}

func rotateSetupToken(ctx context.Context, db *platform.Database, now platform.TimestampMillis) (string, error) {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := ensureState(ctx, tx); err != nil {
		return "", err
	}
	initialized, err := readInitialized(ctx, tx)
	if err != nil {
		return "", err
	}
	if initialized != 0 {
		return "", errSetupComplete
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM setup_tokens"); err != nil {
		return "", err
	}
	token, err := insertSetupToken(ctx, tx, now)
	if err != nil {
		return "", err
	}
	return token, tx.Commit()
}

func setupTokenValid(ctx context.Context, db *platform.Database, token string, now platform.TimestampMillis) (bool, error) {
	complete, err := isComplete(ctx, db)
	if err != nil || complete {
		return false, err
	}
	return setupTokenMatches(ctx, db, platform.HashToken(token), now)
}

func setupTokenMatches(ctx context.Context, db platform.Querier, supplied string, now platform.TimestampMillis) (bool, error) {
	var hash string
	var expiresAt int64
	err := db.QueryRowContext(ctx, "SELECT token_hash, expires_at FROM setup_tokens WHERE token_hash = $1", supplied).Scan(&hash, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return expiresAt > now.Millis() && subtle.ConstantTimeCompare([]byte(hash), []byte(supplied)) == 1, nil
}

// completeSetup returns the root user and the token of its new session.
func completeSetup(ctx context.Context, db *platform.Database, owner newOwner, now platform.TimestampMillis) (*app.User, string, error) {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	if err := ensureState(ctx, tx); err != nil {
		return nil, "", err
	}
	if tx.Backend() == platform.Postgres {
		var initialized int64
		if err := tx.QueryRowContext(ctx, "SELECT initialized FROM installation_state WHERE id = 1 FOR UPDATE").Scan(&initialized); err != nil {
			return nil, "", err
		}
	}
	initialized, err := readInitialized(ctx, tx)
	if err != nil {
		return nil, "", err
	}
	if initialized != 0 {
		return nil, "", errSetupComplete
	}
	valid, err := setupTokenMatches(ctx, tx, platform.HashToken(owner.token), now)
	if err != nil {
		return nil, "", err
	}
	if !valid {
		return nil, "", errInvalidSetupToken
	}
	var taken int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) AS n FROM users WHERE normalized_email = $1", owner.normalizedEmail).Scan(&taken); err != nil {
		return nil, "", err
	}
	if taken != 0 {
		return nil, "", errSetupEmailTaken
	}
	userID := platform.NewID()
	sessionToken := platform.GenerateToken()
	timestamp := now.Millis()
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO users (id, email, normalized_email, display_name, password_hash, created_at, updated_at) "+
			"VALUES ($1, $2, $3, $4, $5, $6, $6)",
		userID.String(), owner.email, owner.normalizedEmail, owner.displayName, owner.passwordHash, timestamp); err != nil {
		return nil, "", err
	}
	if _, err := createWorkspace(ctx, tx, userID, "My workspace", "Default", now); err != nil {
		return nil, "", err
	}
	idle := platform.FromMillis(timestamp + 30*dayMillis)
	absolute := platform.FromMillis(timestamp + 90*dayMillis)
	// Inserted directly, not with app.InsertSession: setup leaves the root's
	// last_active_at unset, as the Rust server does.
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO sessions (id, token_hash, user_id, created_at, last_activity_at, idle_expires_at, absolute_expires_at) "+
			"VALUES ($1, $2, $3, $4, $4, $5, $6)",
		platform.NewID().String(), platform.HashToken(sessionToken), userID.String(), timestamp, idle.Millis(), absolute.Millis()); err != nil {
		return nil, "", err
	}
	updated, err := tx.ExecContext(ctx,
		"UPDATE installation_state SET initialized = 1, initialized_at = $1, root_user_id = $2 "+
			"WHERE id = 1 AND initialized = 0",
		timestamp, userID.String())
	if err != nil {
		return nil, "", err
	}
	if affected, err := updated.RowsAffected(); err != nil || affected != 1 {
		if err != nil {
			return nil, "", err
		}
		return nil, "", errSetupComplete
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM setup_tokens"); err != nil {
		return nil, "", err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO audit_events (id, actor_id, action, resource_type, resource_id, metadata_json, occurred_at) "+
			"VALUES ($1, $2, 'setup.complete', 'installation', $3, '{}', $4)",
		platform.NewID().String(), userID.String(), userID.String(), timestamp); err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	user, err := app.UserByEmail(ctx, db, owner.normalizedEmail)
	if err != nil {
		return nil, "", err
	}
	if user == nil {
		return nil, "", sql.ErrNoRows
	}
	return user, sessionToken, nil
}

func markInitialized(ctx context.Context, db *platform.Database, rootUserID platform.ID, now platform.TimestampMillis) error {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureState(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE installation_state SET initialized = 1, initialized_at = $1, root_user_id = $2 WHERE id = 1",
		now.Millis(), rootUserID.String()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM setup_tokens"); err != nil {
		return err
	}
	return tx.Commit()
}

func ensureState(ctx context.Context, tx platform.Querier) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO installation_state (id, initialized) VALUES (1, 0) ON CONFLICT DO NOTHING")
	return err
}

func readInitialized(ctx context.Context, tx platform.Querier) (int64, error) {
	var initialized int64
	err := tx.QueryRowContext(ctx, "SELECT initialized FROM installation_state WHERE id = 1").Scan(&initialized)
	return initialized, err
}

func insertSetupToken(ctx context.Context, tx platform.Querier, now platform.TimestampMillis) (string, error) {
	token := platform.GenerateToken()
	_, err := tx.ExecContext(ctx,
		"INSERT INTO setup_tokens (token_hash, expires_at, created_at) VALUES ($1, $2, $3)",
		platform.HashToken(token), now.Millis()+setupTokenLifetimeMillis, now.Millis())
	return token, err
}

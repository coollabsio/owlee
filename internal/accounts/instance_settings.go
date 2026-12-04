package accounts

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
)

// Registration stays closed after setup. Opening it requires a mail server,
// saved here or set with OWLEE_SMTP_*. Clearing the saved server closes
// registration. OWLEE_OPEN_SIGNUP is ignored.

var smtpPasswordAAD = []byte("instance_settings.smtp_password")

var errEmailNotConfigured = errors.New("registration needs a configured mail server")

type smtpSettings struct {
	Host     string
	Port     uint16
	Username *string
	Password *string
	From     string
}

func (s smtpSettings) config() platform.SMTPConfig {
	return platform.SMTPConfig{Host: s.Host, Port: s.Port, Username: s.Username, Password: s.Password, From: s.From}
}

// smtpInput is the mail server from Settings. sealedPassword nil keeps the stored one.
type smtpInput struct {
	host           string
	port           uint16
	username       *string
	sealedPassword *string
	from           string
}

type rootUser struct {
	id          platform.ID
	email       string
	displayName string
}

type instanceView struct {
	registrationOpen    bool
	smtp                *smtpSettings
	initialized         bool
	rootUser            *rootUser
	errorDailyQuota     int64
	analyticsDailyQuota int64
}

// signupOpen: public sign-up is on only after setup, when the root user
// opened it and a mail server is available.
func (v *instanceView) signupOpen(envSMTP, setupComplete bool) bool {
	return setupComplete && v.registrationOpen && v.smtpReady(envSMTP)
}

func (v *instanceView) smtpReady(envSMTP bool) bool { return v.smtp != nil || envSMTP }

func loadInstance(ctx context.Context, db *platform.Database, key platform.AppKey) (*instanceView, error) {
	if err := ensureSettingsRow(ctx, db); err != nil {
		return nil, err
	}
	var registrationOpen, errorQuota, analyticsQuota int64
	var host, username, password, from sql.NullString
	var port sql.NullInt64
	err := db.QueryRowContext(ctx,
		"SELECT registration_open, smtp_host, smtp_port, smtp_username, smtp_password, smtp_from, "+
			"error_daily_quota, analytics_daily_quota "+
			"FROM instance_settings WHERE id = 1").
		Scan(&registrationOpen, &host, &port, &username, &password, &from, &errorQuota, &analyticsQuota)
	if err != nil {
		return nil, err
	}
	var opened *string
	if stored := blankToNil(password); stored != nil {
		if plain, ok := secretbox.Open(key, smtpPasswordAAD, *stored); ok {
			opened = &plain
		} else {
			slog.Warn("the saved SMTP password does not open with OWLEE_APP_KEY; the root user must enter it again in Admin")
		}
	}
	view := &instanceView{
		registrationOpen:    registrationOpen != 0,
		smtp:                smtpFromRow(host, port, username, opened, from),
		errorDailyQuota:     errorQuota,
		analyticsDailyQuota: analyticsQuota,
	}
	var initialized int64
	var rootID platform.NullID
	var email, displayName sql.NullString
	err = db.QueryRowContext(ctx,
		"SELECT s.initialized, s.root_user_id, u.email, u.display_name "+
			"FROM installation_state s "+
			"LEFT JOIN users u ON u.id = s.root_user_id "+
			"WHERE s.id = 1").Scan(&initialized, &rootID, &email, &displayName)
	if errors.Is(err, sql.ErrNoRows) {
		return view, nil
	}
	if err != nil {
		return nil, err
	}
	view.initialized = initialized != 0
	if rootID.Valid && email.Valid && displayName.Valid {
		view.rootUser = &rootUser{id: rootID.ID, email: email.String, displayName: displayName.String}
	}
	return view, nil
}

// applyQuotaEnv copies OWLEE_*_DAILY_QUOTA into the row until the root user saves quotas.
func applyQuotaEnv(ctx context.Context, a *app.App) error {
	ingest := &a.Config.Ingest
	if ingest.ErrorDailyQuota == nil && ingest.AnalyticsDailyQuota == nil {
		return nil
	}
	current, err := loadInstance(ctx, a.DB, a.Config.AppKey)
	if err != nil {
		return err
	}
	var saved sql.NullInt64
	if err := a.DB.QueryRowContext(ctx, "SELECT quotas_updated_at FROM instance_settings WHERE id = 1").Scan(&saved); err != nil {
		return err
	}
	if saved.Valid {
		return nil
	}
	errorQuota, analyticsQuota := current.errorDailyQuota, current.analyticsDailyQuota
	if ingest.ErrorDailyQuota != nil {
		errorQuota = *ingest.ErrorDailyQuota
	}
	if ingest.AnalyticsDailyQuota != nil {
		analyticsQuota = *ingest.AnalyticsDailyQuota
	}
	_, err = a.DB.ExecContext(ctx,
		"UPDATE instance_settings SET error_daily_quota = $1, analytics_daily_quota = $2 WHERE id = 1 AND quotas_updated_at IS NULL",
		errorQuota, analyticsQuota)
	return err
}

func setQuotas(ctx context.Context, db *platform.Database, errorDaily, analyticsDaily int64, now platform.TimestampMillis) error {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureSettingsRow(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE instance_settings SET error_daily_quota = $1, analytics_daily_quota = $2, "+
			"quotas_updated_at = $3, updated_at = $3 WHERE id = 1",
		errorDaily, analyticsDaily, now.Millis()); err != nil {
		return err
	}
	return tx.Commit()
}

// setRegistrationOpen: opening registration needs a mail server. Closing does not.
func setRegistrationOpen(ctx context.Context, db *platform.Database, open, envSMTP bool, now platform.TimestampMillis) error {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureSettingsRow(ctx, tx); err != nil {
		return err
	}
	if open {
		var host, from sql.NullString
		if err := tx.QueryRowContext(ctx, "SELECT smtp_host, smtp_from FROM instance_settings WHERE id = 1").Scan(&host, &from); err != nil {
			return err
		}
		saved := host.Valid && host.String != "" && from.Valid && from.String != ""
		if !saved && !envSMTP {
			return errEmailNotConfigured
		}
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE instance_settings SET registration_open = $1, updated_at = $2 WHERE id = 1",
		platform.Bit(open), now.Millis()); err != nil {
		return err
	}
	return tx.Commit()
}

func saveSMTP(ctx context.Context, db *platform.Database, input smtpInput, now platform.TimestampMillis) error {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureSettingsRow(ctx, tx); err != nil {
		return err
	}
	password := input.sealedPassword
	if password == nil {
		var stored sql.NullString
		if err := tx.QueryRowContext(ctx, "SELECT smtp_password FROM instance_settings WHERE id = 1").Scan(&stored); err != nil {
			return err
		}
		password = blankToNil(stored)
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE instance_settings SET smtp_host = $1, smtp_port = $2, smtp_username = $3, "+
			"smtp_password = $4, smtp_from = $5, updated_at = $6 WHERE id = 1",
		input.host, int64(input.port), input.username, password, input.from, now.Millis()); err != nil {
		return err
	}
	return tx.Commit()
}

// clearSMTP removes the saved mail server and closes registration.
// OWLEE_SMTP_* is left as it was.
func clearSMTP(ctx context.Context, db *platform.Database, now platform.TimestampMillis) error {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ensureSettingsRow(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE instance_settings SET smtp_host = NULL, smtp_port = NULL, smtp_username = NULL, "+
			"smtp_password = NULL, smtp_from = NULL, registration_open = 0, updated_at = $1 WHERE id = 1",
		now.Millis()); err != nil {
		return err
	}
	return tx.Commit()
}

func permitSignup(ctx context.Context, db *platform.Database) error {
	now := platform.Now()
	if err := saveSMTP(ctx, db, smtpInput{host: "smtp.example.com", port: 587, from: "status@example.com"}, now); err != nil {
		return err
	}
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE instance_settings SET registration_open = 1, updated_at = $1 WHERE id = 1", now.Millis()); err != nil {
		return err
	}
	return tx.Commit()
}

func ensureSettingsRow(ctx context.Context, db platform.Querier) error {
	_, err := db.ExecContext(ctx, "INSERT INTO instance_settings (id, registration_open) VALUES (1, 0) ON CONFLICT DO NOTHING")
	return err
}

func smtpFromRow(host sql.NullString, port sql.NullInt64, username sql.NullString, password *string, from sql.NullString) *smtpSettings {
	if !host.Valid || host.String == "" || !from.Valid || from.String == "" || !port.Valid {
		return nil
	}
	if port.Int64 <= 0 || port.Int64 > 65535 {
		return nil
	}
	if password != nil && *password == "" {
		password = nil
	}
	return &smtpSettings{Host: host.String, Port: uint16(port.Int64), Username: blankToNil(username), Password: password, From: from.String}
}

func blankToNil(value sql.NullString) *string {
	if !value.Valid || value.String == "" {
		return nil
	}
	return &value.String
}

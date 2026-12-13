package accounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/platform/secretbox"
)

const (
	registerLinkMillis = dayMillis
	recoveryLinkMillis = 3_600_000
)

type userResponse struct {
	ID          platform.ID `json:"id"`
	Email       string      `json:"email"`
	DisplayName string      `json:"display_name"`
	// The account created at setup. It cannot be demoted.
	Root bool `json:"root"`
	// Root, or an account the root user promoted. Can view the user list.
	InstallationAdmin bool              `json:"installation_admin"`
	Workspaces        []workspaceAccess `json:"workspaces"`
}

func userResponseOf(ctx context.Context, a *app.App, user *app.User) (userResponse, error) {
	root, err := app.RootUserID(ctx, a.DB)
	if err != nil {
		return userResponse{}, err
	}
	workspaces, err := accessForUser(ctx, a.DB, user.ID)
	if err != nil {
		return userResponse{}, err
	}
	isRoot := root != nil && *root == user.ID
	return userResponse{
		ID: user.ID, Email: user.Email, DisplayName: user.DisplayName,
		Root: isRoot, InstallationAdmin: isRoot || user.InstallationAdmin, Workspaces: workspaces,
	}, nil
}

func writeUser(w http.ResponseWriter, r *http.Request, a *app.App, status int, user *app.User) error {
	response, err := userResponseOf(r.Context(), a, user)
	if err != nil {
		return err
	}
	app.WriteJSON(w, status, response)
	return nil
}

func registerAuth(r *app.Routes, a *app.App) {
	r.Cookie("GET /meta", meta(a))
	r.Cookie("POST /auth/register", register(a))
	r.Cookie("POST /auth/register/complete", registerComplete(a))
	r.Cookie("POST /auth/recovery", recovery(a))
	r.Cookie("POST /auth/recovery/complete", recoveryComplete(a))
	r.Cookie("POST /auth/login", login(a))
	r.Cookie("GET /setup/status", setupStatus(a))
	r.Cookie("POST /setup/complete", setupCompleteRoute(a))
	r.Cookie("POST /auth/logout", logout(a))
	r.Cookie("GET /auth/me", me(a))
	r.Cookie("POST /auth/password", changePassword(a))
	r.Cookie("GET /auth/sessions", listSessionsRoute(a))
	r.Cookie("DELETE /auth/sessions/{id}", revokeSession(a))
	r.Product(app.ProductAdmin, "GET /admin/settings", adminSettings(a))
	r.Product(app.ProductAdmin, "PUT /admin/settings/registration", setRegistration(a))
	r.Product(app.ProductAdmin, "PUT /admin/settings/quotas", setQuotasRoute(a))
	r.Product(app.ProductAdmin, "PUT /admin/settings/smtp", saveSMTPRoute(a))
	r.Product(app.ProductAdmin, "DELETE /admin/settings/smtp", deleteSMTP(a))
}

type demoCredentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func meta(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		setupComplete, err := isComplete(r.Context(), a.DB)
		if err != nil {
			return err
		}
		settings, err := loadInstance(r.Context(), a.DB, a.Config.AppKey)
		if err != nil {
			return err
		}
		var demo *demoCredentials
		if a.Config.Environment == platform.Development && setupComplete {
			demo = &demoCredentials{Email: app.DemoEmail, Password: app.DemoPassword}
		}
		// The fields are in key order, so the JSON keys are sorted.
		app.WriteJSON(w, http.StatusOK, struct {
			Database      string           `json:"database"`
			Demo          *demoCredentials `json:"demo"`
			PublicOrigin  string           `json:"public_origin"`
			SetupComplete bool             `json:"setup_complete"`
			SignupOpen    bool             `json:"signup_open"`
			Version       string           `json:"version"`
		}{
			Database:      a.Config.BackendName(),
			Demo:          demo,
			PublicOrigin:  a.Config.PublicOrigin,
			SetupComplete: setupComplete,
			SignupOpen:    settings.signupOpen(a.Config.SMTP != nil, setupComplete),
			Version:       platform.Version,
		})
		return nil
	}
}

type emailBody struct {
	Email string `json:"email"`
}

var emptyObject = struct{}{}

// register is 202 while registration is open, so the answer does not tell
// whether the address has an account. Both cases send one mail.
func register(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body emailBody
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		if err := limitAuthIP(a, r); err != nil {
			return err
		}
		normalized, err := requestEmail(body.Email)
		if err != nil {
			return err
		}
		if err := ensureSignupOpen(ctx, a); err != nil {
			return err
		}
		if mailAllowed(a, normalized) {
			origin := a.Config.PublicOrigin
			existing, err := app.UserByEmail(ctx, a.DB, normalized)
			if err != nil {
				return err
			}
			var subject, text string
			if existing != nil {
				subject = "You already have an Owlee account"
				text = "Someone asked to create an Owlee account with this email address, but you already have one.\n\n" +
					"Sign in: " + origin + "/login\n" +
					"Forgot your password? Reset it: " + origin + "/forgot-password\n\n" +
					"If this was not you, ignore this email."
			} else {
				token := platform.GenerateToken()
				now := platform.Now()
				if err := insertEmailToken(ctx, a.DB, platform.HashToken(token), purposeRegister, normalized, nil, now,
					platform.FromMillis(now.Millis()+registerLinkMillis)); err != nil {
					return err
				}
				subject = "Finish creating your Owlee account"
				text = "Open this link to finish creating your Owlee account:\n\n" +
					origin + "/register/complete?token=" + token + "\n\n" +
					"The link works once, for 24 hours. If you did not ask for it, ignore this email."
			}
			sendAccountMail(ctx, a, normalized, subject, text)
		}
		app.WriteJSON(w, http.StatusAccepted, emptyObject)
		return nil
	}
}

func registerComplete(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body struct {
			_           struct{} `body:"RegisterCompleteBody"`
			Token       string   `json:"token"`
			Password    string   `json:"password"`
			DisplayName *string  `json:"display_name"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		if err := limitAuthIP(a, r); err != nil {
			return err
		}
		if err := a.Passwords.Validate(body.Password); err != nil {
			return passwordField(err)
		}
		displayName, err := displayNameField(body.DisplayName)
		if err != nil {
			return err
		}
		if err := ensureSignupOpen(ctx, a); err != nil {
			return err
		}
		tokenHash := platform.HashToken(body.Token)
		now := platform.Now()
		// A wrong token must not buy a hash. The token is used up only after
		// the hash, so a hash that fails leaves the link working.
		live, err := emailTokenLive(ctx, a.DB, tokenHash, purposeRegister, now)
		if err != nil {
			return err
		}
		if !live {
			return invalidLink()
		}
		hash, err := a.HashPassword(ctx, body.Password)
		if err != nil {
			return passwordField(err)
		}
		token, err := consumeEmailToken(ctx, a.DB, tokenHash, purposeRegister, now)
		if err != nil {
			return err
		}
		if token == nil {
			return invalidLink()
		}
		fields, err := accountFields(token.email, displayName)
		if err != nil {
			return err
		}
		existing, err := app.UserByEmail(ctx, a.DB, fields.normalized)
		if err != nil {
			return err
		}
		if existing != nil {
			return invalidLink()
		}
		id := platform.NewID()
		if err := insertUser(ctx, a.DB, id, fields.email, fields.normalized, fields.displayName, hash, now); err != nil {
			return err
		}
		user, err := app.UserByID(ctx, a.DB, id)
		if err != nil {
			return err
		}
		if user == nil {
			return app.Internal()
		}
		if err := a.IssueSession(w, r, user, now); err != nil {
			return err
		}
		auditUser(ctx, a, user.ID, "auth.register", user.ID, now)
		return writeUser(w, r, a, http.StatusCreated, user)
	}
}

// recovery is 202 with or without an account for the address.
func recovery(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body emailBody
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		if err := limitAuthIP(a, r); err != nil {
			return err
		}
		normalized, err := requestEmail(body.Email)
		if err != nil {
			return err
		}
		if mailAllowed(a, normalized) {
			user, err := app.UserByEmail(ctx, a.DB, normalized)
			if err != nil {
				return err
			}
			if user != nil && !user.Disabled {
				token := platform.GenerateToken()
				now := platform.Now()
				if err := insertEmailToken(ctx, a.DB, platform.HashToken(token), purposeRecovery, normalized, &user.ID, now,
					platform.FromMillis(now.Millis()+recoveryLinkMillis)); err != nil {
					return err
				}
				text := "Open this link to choose a new Owlee password:\n\n" +
					a.Config.PublicOrigin + "/reset-password?token=" + token + "\n\n" +
					"The link works once, for 1 hour. If you did not ask for it, ignore this email; your password stays the same."
				sendAccountMail(ctx, a, normalized, "Reset your Owlee password", text)
			}
		}
		app.WriteJSON(w, http.StatusAccepted, emptyObject)
		return nil
	}
}

func recoveryComplete(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body struct {
			_        struct{} `body:"RecoveryCompleteBody"`
			Token    string   `json:"token"`
			Password string   `json:"password"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		client := app.ClientOf(a.Config, r)
		if err := limitAuthIP(a, r); err != nil {
			return err
		}
		if err := a.Passwords.Validate(body.Password); err != nil {
			return passwordField(err)
		}
		tokenHash := platform.HashToken(body.Token)
		now := platform.Now()
		// Same order as registerComplete: look, hash, then use the token up.
		live, err := emailTokenLive(ctx, a.DB, tokenHash, purposeRecovery, now)
		if err != nil {
			return err
		}
		if !live {
			return invalidLink()
		}
		hash, err := a.HashPassword(ctx, body.Password)
		if err != nil {
			return passwordField(err)
		}
		token, err := consumeEmailToken(ctx, a.DB, tokenHash, purposeRecovery, now)
		if err != nil {
			return err
		}
		if token == nil || token.userID == nil {
			return invalidLink()
		}
		user, err := app.UserByID(ctx, a.DB, *token.userID)
		if err != nil {
			return err
		}
		if user == nil || user.Disabled {
			return invalidLink()
		}
		if err := revokeUserSessions(ctx, a.DB, user.ID, "", now); err != nil {
			return err
		}
		if err := setPassword(ctx, a.DB, user.ID, hash, now); err != nil {
			return err
		}
		a.Limits.LoginAccount.Forget(loginAccountKey(platform.NormalizeEmail(user.Email), client.LimitKey))
		if err := a.IssueSession(w, r, user, now); err != nil {
			return err
		}
		auditUser(ctx, a, user.ID, "auth.password_reset", user.ID, now)
		return writeUser(w, r, a, http.StatusOK, user)
	}
}

func changePassword(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body struct {
			_               struct{} `body:"PasswordBody"`
			CurrentPassword string   `json:"current_password"`
			NewPassword     string   `json:"new_password"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		user, err := a.RequireUser(r)
		if err != nil {
			return err
		}
		accountKey := loginAccountKey(platform.NormalizeEmail(user.Email), app.ClientOf(a.Config, r).LimitKey)
		if decision := a.Limits.LoginAccount.Check(accountKey); !decision.Allowed {
			return app.Limited(decision.RetryAfterSecs)
		}
		if valid, err := a.VerifyPassword(ctx, body.CurrentPassword, user.PasswordHash); err != nil || !valid {
			return app.Field("current_password", "The current password is wrong.")
		}
		a.Limits.LoginAccount.Forget(accountKey)
		if err := a.Passwords.Validate(body.NewPassword); err != nil {
			return app.Field("new_password", err.Error())
		}
		hash, err := a.HashPassword(ctx, body.NewPassword)
		if err != nil {
			return app.Field("new_password", err.Error())
		}
		now := platform.Now()
		if err := setPassword(ctx, a.DB, user.ID, hash, now); err != nil {
			return err
		}
		if err := revokeUserSessions(ctx, a.DB, user.ID, a.SessionTokenHash(r), now); err != nil {
			return err
		}
		auditUser(ctx, a, user.ID, "auth.password_changed", user.ID, now)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func listSessionsRoute(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.RequireUser(r)
		if err != nil {
			return err
		}
		current := a.SessionTokenHash(r)
		sessions, err := listSessions(r.Context(), a.DB, user.ID, platform.Now())
		if err != nil {
			return err
		}
		type sessionView struct {
			CreatedAt      platform.TimestampMillis `json:"created_at"`
			Current        bool                     `json:"current"`
			ID             platform.ID              `json:"id"`
			LastActivityAt platform.TimestampMillis `json:"last_activity_at"`
		}
		views := make([]sessionView, 0, len(sessions))
		for _, s := range sessions {
			views = append(views, sessionView{
				CreatedAt: s.createdAt, Current: current != "" && current == s.tokenHash, ID: s.id, LastActivityAt: s.lastActivityAt,
			})
		}
		app.WriteJSON(w, http.StatusOK, views)
		return nil
	}
}

// revokeSession finds only the caller's own live sessions, so another user's id is 404.
func revokeSession(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := app.PathID(r, "id")
		if err != nil {
			return err
		}
		user, err := a.RequireUser(r)
		if err != nil {
			return err
		}
		now := platform.Now()
		sessions, err := listSessions(r.Context(), a.DB, user.ID, now)
		if err != nil {
			return err
		}
		var found *session
		for i := range sessions {
			if sessions[i].id == id {
				found = &sessions[i]
				break
			}
		}
		if found == nil {
			return app.NotFound()
		}
		if err := revokeToken(r.Context(), a.DB, found.tokenHash, now); err != nil {
			return err
		}
		auditUser(r.Context(), a, user.ID, "auth.session_revoked", user.ID, now)
		if a.SessionTokenHash(r) == found.tokenHash {
			a.ClearSessionCookie(w)
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func setupStatus(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		complete, err := isComplete(r.Context(), a.DB)
		if err != nil {
			return err
		}
		app.WriteJSON(w, http.StatusOK, struct {
			Complete bool `json:"complete"`
		}{complete})
		return nil
	}
}

func setupCompleteRoute(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body struct {
			_           struct{} `body:"SetupBody"`
			Token       string   `json:"token"`
			Email       string   `json:"email"`
			Password    string   `json:"password"`
			DisplayName *string  `json:"display_name"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		if err := limitAuthIP(a, r); err != nil {
			return err
		}
		now := platform.Now()
		// A finished install refuses setup even when the body still carries
		// the old token. A wrong or expired token, while setup is open, is 401.
		complete, err := isComplete(ctx, a.DB)
		if err != nil {
			return err
		}
		if complete {
			return app.SetupUnavailable()
		}
		valid, err := setupTokenValid(ctx, a.DB, body.Token, now)
		if err != nil {
			return err
		}
		if !valid {
			return app.InvalidSetupToken()
		}
		fields, err := accountFields(body.Email, body.DisplayName)
		if err != nil {
			return err
		}
		if err := a.Passwords.Validate(body.Password); err != nil {
			return passwordField(err)
		}
		hash, err := a.HashPassword(ctx, body.Password)
		if err != nil {
			return passwordField(err)
		}
		user, sessionToken, err := completeSetup(ctx, a.DB, newOwner{
			token: body.Token, email: fields.email, normalizedEmail: fields.normalized,
			displayName: fields.displayName, passwordHash: hash,
		}, platform.Now())
		switch {
		case errors.Is(err, errSetupComplete):
			return app.SetupUnavailable()
		case errors.Is(err, errInvalidSetupToken):
			return app.InvalidSetupToken()
		case errors.Is(err, errSetupEmailTaken):
			return app.Conflict("An account with that email already exists.")
		case err != nil:
			return err
		}
		auditUser(ctx, a, user.ID, "auth.setup_completed", user.ID, now)
		w.Header().Add("Set-Cookie", sessionCookie(a, sessionToken))
		return writeUser(w, r, a, http.StatusCreated, user)
	}
}

// sessionCookie is the cookie IssueSession sets, for a session row that
// setup inserted in its own transaction.
func sessionCookie(a *app.App, token string) string {
	cookie := a.CookieName() + "=" + token + "; HttpOnly; SameSite=Lax"
	if a.Config.SecureCookies() {
		cookie += "; Secure"
	}
	return cookie + fmt.Sprintf("; Path=/; Max-Age=%d", 90*86_400)
}

func login(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body struct {
			_        struct{} `body:"LoginBody"`
			Email    string   `json:"email"`
			Password string   `json:"password"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		ctx := r.Context()
		normalized := platform.NormalizeEmail(body.Email)
		if err := limitAuthIP(a, r); err != nil {
			return err
		}
		// Each attempt takes its tokens before the hash, so attempts that run
		// at the same time cannot all pass. A right password gives them back.
		accountKey := loginAccountKey(normalized, app.ClientOf(a.Config, r).LimitKey)
		wideKey := "login-account-wide:" + platform.HashToken(normalized)
		if decision := a.Limits.LoginAccount.Check(accountKey); !decision.Allowed {
			return app.Limited(decision.RetryAfterSecs)
		}
		if decision := a.Limits.LoginAccountWide.Check(wideKey); !decision.Allowed {
			a.Limits.LoginAccount.Refund(accountKey)
			return app.Limited(decision.RetryAfterSecs)
		}
		user, err := app.UserByEmail(ctx, a.DB, normalized)
		if err != nil {
			return err
		}
		// Unknown emails still pay for one hash, so the response time does
		// not tell which emails have an account.
		encoded := ""
		if user != nil {
			encoded = user.PasswordHash
		} else {
			encoded = dummyHash(ctx, a)
		}
		valid, err := a.VerifyPassword(ctx, body.Password, encoded)
		if err != nil || !valid || user == nil {
			return app.InvalidLogin()
		}
		if user.Disabled {
			return app.Forbidden("This account is disabled. Ask an admin to enable it.")
		}
		a.Limits.LoginAccount.Forget(accountKey)
		a.Limits.LoginAccountWide.Refund(wideKey)
		now := platform.Now()
		if err := a.IssueSession(w, r, user, now); err != nil {
			return err
		}
		auditUser(ctx, a, user.ID, "auth.login", user.ID, now)
		return writeUser(w, r, a, http.StatusOK, user)
	}
}

type dummy struct {
	once sync.Once
	hash string
}

// dummyHash is a real hash of a random password, made once, for logins with an unknown email.
func dummyHash(ctx context.Context, a *app.App) string {
	state := app.State(a, func(*app.App) *dummy { return &dummy{} })
	state.once.Do(func() {
		state.hash, _ = a.HashPassword(context.WithoutCancel(ctx), platform.GenerateToken())
	})
	return state.hash
}

func logout(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if tokenHash := a.SessionTokenHash(r); tokenHash != "" {
			if err := revokeToken(r.Context(), a.DB, tokenHash, platform.Now()); err != nil {
				return err
			}
		}
		if hasCookie(r, a.CookieName()) {
			a.ClearSessionCookie(w)
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// hasCookie reports whether the request sent a cookie with this name, with
// any value. Logout sends the removal cookie only then.
func hasCookie(r *http.Request, name string) bool {
	for _, header := range r.Header.Values("Cookie") {
		for _, pair := range strings.Split(header, ";") {
			if raw, _, ok := strings.Cut(pair, "="); ok && strings.TrimSpace(raw) == name {
				return true
			}
		}
	}
	return false
}

func me(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		user, err := a.RequireUser(r)
		if err != nil {
			return err
		}
		return writeUser(w, r, a, http.StatusOK, user)
	}
}

func adminSettings(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if _, err := a.RequireRoot(r); err != nil {
			return err
		}
		return writeSettings(w, r, a)
	}
}

func setRegistration(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		var body struct {
			_    struct{} `body:"RegistrationBody"`
			Open bool     `json:"open"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := a.EnsureRoot(r.Context(), actor); err != nil {
			return err
		}
		now := platform.Now()
		err = setRegistrationOpen(r.Context(), a.DB, body.Open, a.Config.SMTP != nil, now)
		if errors.Is(err, errEmailNotConfigured) {
			return app.EmailNotConfigured()
		}
		if err != nil {
			return err
		}
		action := "instance.registration_closed"
		if body.Open {
			action = "instance.registration_opened"
		}
		_ = app.InsertAudit(r.Context(), a.DB, &actor.ID, action, "installation", nil, now)
		return writeSettings(w, r, a)
	}
}

func saveSMTPRoute(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		var body smtpBody
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := a.EnsureRoot(r.Context(), actor); err != nil {
			return err
		}
		input, err := body.input(a.Config.AppKey)
		if err != nil {
			return err
		}
		now := platform.Now()
		if err := saveSMTP(r.Context(), a.DB, input, now); err != nil {
			return err
		}
		_ = app.InsertAudit(r.Context(), a.DB, &actor.ID, "instance.smtp_updated", "installation", nil, now)
		return writeSettings(w, r, a)
	}
}

func deleteSMTP(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireRoot(r)
		if err != nil {
			return err
		}
		now := platform.Now()
		if err := clearSMTP(r.Context(), a.DB, now); err != nil {
			return err
		}
		_ = app.InsertAudit(r.Context(), a.DB, &actor.ID, "instance.smtp_removed", "installation", nil, now)
		return writeSettings(w, r, a)
	}
}

func setQuotasRoute(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := a.RequireCaller(r)
		if err != nil {
			return err
		}
		var body struct {
			_              struct{} `body:"QuotaBody"`
			ErrorDaily     int64    `json:"error_daily"`
			AnalyticsDaily int64    `json:"analytics_daily"`
		}
		if err := app.DecodeJSON(r, &body); err != nil {
			return err
		}
		if err := a.EnsureRoot(r.Context(), actor); err != nil {
			return err
		}
		if body.ErrorDaily < 1 || body.ErrorDaily > 100_000_000 {
			return app.Field("error_daily", "Use a daily error cap from 1 to 100000000.")
		}
		if body.AnalyticsDaily < 1 || body.AnalyticsDaily > 100_000_000 {
			return app.Field("analytics_daily", "Use a daily analytics cap from 1 to 100000000.")
		}
		now := platform.Now()
		if err := setQuotas(r.Context(), a.DB, body.ErrorDaily, body.AnalyticsDaily, now); err != nil {
			return err
		}
		_ = app.InsertAudit(r.Context(), a.DB, &actor.ID, "instance.quotas_updated", "installation", nil, now)
		return writeSettings(w, r, a)
	}
}

type rootUserView struct {
	DisplayName string      `json:"display_name"`
	Email       string      `json:"email"`
	ID          platform.ID `json:"id"`
}

// smtpView lists its fields in key order, so its JSON keys are sorted.
type smtpView struct {
	From        string  `json:"from"`
	HasPassword bool    `json:"has_password"`
	Host        string  `json:"host"`
	Port        uint16  `json:"port"`
	Source      string  `json:"source"`
	Username    *string `json:"username"`
}

func writeSettings(w http.ResponseWriter, r *http.Request, a *app.App) error {
	settings, err := loadInstance(r.Context(), a.DB, a.Config.AppKey)
	if err != nil {
		return err
	}
	var smtp *smtpView
	if saved := settings.smtp; saved != nil {
		smtp = &smtpView{From: saved.From, HasPassword: saved.Password != nil, Host: saved.Host, Port: saved.Port, Source: "saved", Username: saved.Username}
	} else if env := a.Config.SMTP; env != nil {
		smtp = &smtpView{From: env.From, HasPassword: env.Password != nil, Host: env.Host, Port: env.Port, Source: "environment", Username: env.Username}
	}
	var root *rootUserView
	if settings.rootUser != nil {
		root = &rootUserView{DisplayName: settings.rootUser.displayName, Email: settings.rootUser.email, ID: settings.rootUser.id}
	}
	app.WriteJSON(w, http.StatusOK, struct {
		AnalyticsDailyQuota int64         `json:"analytics_daily_quota"`
		Database            string        `json:"database"`
		ErrorDailyQuota     int64         `json:"error_daily_quota"`
		Initialized         bool          `json:"initialized"`
		RegistrationOpen    bool          `json:"registration_open"`
		RootUser            *rootUserView `json:"root_user"`
		SMTP                *smtpView     `json:"smtp"`
		SMTPReady           bool          `json:"smtp_ready"`
		Version             string        `json:"version"`
	}{
		AnalyticsDailyQuota: settings.analyticsDailyQuota,
		Database:            a.Config.BackendName(),
		ErrorDailyQuota:     settings.errorDailyQuota,
		Initialized:         settings.initialized,
		RegistrationOpen:    settings.registrationOpen,
		RootUser:            root,
		SMTP:                smtp,
		SMTPReady:           settings.smtpReady(a.Config.SMTP != nil),
		Version:             platform.Version,
	})
	return nil
}

type smtpBody struct {
	Host     string  `json:"host"`
	Port     *int64  `json:"port"`
	Username *string `json:"username"`
	Password *string `json:"password"`
	From     string  `json:"from"`
}

func (b *smtpBody) input(key platform.AppKey) (smtpInput, error) {
	host := strings.TrimSpace(b.Host)
	if host == "" || len(host) > 253 || strings.IndexFunc(host, unicode.IsSpace) >= 0 || strings.Contains(host, "://") {
		return smtpInput{}, app.Field("host", "Enter the mail server hostname.")
	}
	port := uint16(587)
	if b.Port != nil {
		if *b.Port < 1 || *b.Port > 65535 {
			return smtpInput{}, app.Field("port", "Enter a port from 1 to 65535.")
		}
		port = uint16(*b.Port)
	}
	from := strings.TrimSpace(b.From)
	if !validEmail(from) {
		return smtpInput{}, app.Field("from", "Enter a valid From address.")
	}
	username := trimmedOrNil(b.Username)
	if username != nil && len(*username) > 200 {
		return smtpInput{}, app.Field("username", "Use at most 200 characters.")
	}
	password := trimmedOrNil(b.Password)
	if password != nil && len(*password) > 500 {
		return smtpInput{}, app.Field("password", "Use at most 500 characters.")
	}
	input := smtpInput{host: host, port: port, username: username, from: from}
	if password != nil {
		sealed := secretbox.Seal(key, smtpPasswordAAD, *password)
		input.sealedPassword = &sealed
	}
	return input, nil
}

func trimmedOrNil(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func requestEmail(email string) (string, error) {
	normalized := platform.NormalizeEmail(email)
	if !validEmail(normalized) {
		return "", app.Field("email", "Enter a valid email address.")
	}
	return normalized, nil
}

// ensureSignupOpen: the first account is created only with the setup token.
// Later accounts need the root user to open registration after a mail server is saved.
func ensureSignupOpen(ctx context.Context, a *app.App) error {
	settings, err := loadInstance(ctx, a.DB, a.Config.AppKey)
	if err != nil {
		return err
	}
	complete, err := isComplete(ctx, a.DB)
	if err != nil {
		return err
	}
	if !settings.signupOpen(a.Config.SMTP != nil, complete) {
		return app.RegistrationClosed()
	}
	return nil
}

// mailAllowed is a few account mails per address an hour. Over that, the
// route still answers 202 and sends nothing.
func mailAllowed(a *app.App, normalizedEmail string) bool {
	return a.Limits.MailAddress.Check(platform.HashToken(normalizedEmail)).Allowed
}

func invalidLink() error {
	return app.Field("token", "This link is invalid or has expired. Ask for a new one.")
}

// loginAccountKey is one client address guessing at one account. Another
// address has its own bucket, so a stranger's wrong guesses do not lock the owner out.
func loginAccountKey(normalizedEmail, clientKey string) string {
	return "login-account:" + platform.HashToken(normalizedEmail) + ":" + clientKey
}

// limitAuthIP: login, register, invite sign-up, recovery, and setup share one bucket per client IP.
func limitAuthIP(a *app.App, r *http.Request) error {
	decision := a.Limits.LoginIP.Check("auth-ip:" + app.ClientOf(a.Config, r).LimitKey)
	if !decision.Allowed {
		return app.Limited(decision.RetryAfterSecs)
	}
	return nil
}

func auditUser(ctx context.Context, a *app.App, actor platform.ID, action string, target platform.ID, now platform.TimestampMillis) {
	id := target.String()
	_ = app.InsertAudit(ctx, a.DB, &actor, action, "user", &id, now)
}

type fields struct {
	email       string
	normalized  string
	displayName string
}

func accountFields(email string, displayName *string) (fields, error) {
	email = strings.TrimSpace(email)
	normalized := platform.NormalizeEmail(email)
	if !validEmail(normalized) {
		return fields{}, app.Field("email", "Enter a valid email address.")
	}
	name, err := displayNameField(displayName)
	if err != nil {
		return fields{}, err
	}
	if name == nil {
		local, _, _ := strings.Cut(normalized, "@")
		name = &local
	}
	return fields{email: email, normalized: normalized, displayName: *name}, nil
}

// displayNameField is nil when blank, so the caller picks a default.
func displayNameField(displayName *string) (*string, error) {
	name := ""
	if displayName != nil {
		name = strings.TrimSpace(*displayName)
	}
	if utf8.RuneCountInString(name) > 80 {
		return nil, app.Field("display_name", "Use at most 80 characters.")
	}
	if name == "" {
		return nil, nil
	}
	return &name, nil
}

func validEmail(email string) bool {
	local, domain, ok := strings.Cut(email, "@")
	return ok && local != "" && domain != "" && strings.Contains(domain, ".") &&
		strings.IndexFunc(email, unicode.IsSpace) < 0 && len(email) <= 200
}

func passwordField(err error) error {
	return app.Field("password", err.Error())
}

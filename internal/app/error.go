package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/platform"
)

// Kind names an error a handler can return. Compare with Is.
type Kind int

const (
	KindUnauthorized Kind = iota
	KindInvalidLogin
	KindForbidden
	KindCrossOrigin
	KindNotFound
	KindTokenNotAllowed
	KindMissingScope
	KindResourceNotAllowed
	KindWorkspaceNotFound
	KindBusy
	KindOffline
	KindConflict
	KindInvalidSetupToken
	KindSetupUnavailable
	KindRegistrationClosed
	KindEmailNotConfigured
	KindBadRequest
	KindValidation
	KindTooManyRequests
	KindInternal
	// KindPlain is a plain-text response, for a request rejected before its
	// handler runs.
	KindPlain
)

// Error is what a handler returns for a response that is not a success. The
// router writes it as an RFC 9457 problem with Content-Type application/json.
type Error struct {
	Kind    Kind
	Problem platform.Problem
	// Seconds for Retry-After. Set only by Limited.
	RetryAfter uint64
	// The text printed by Error and by the CLI. Not sent to HTTP clients.
	text string
}

func (e *Error) Error() string { return e.text }

// Is reports whether err is an *Error of the kind.
func Is(err error, kind Kind) bool {
	var typed *Error
	return errors.As(err, &typed) && typed.Kind == kind
}

func problem(kind Kind, text, slug, title string, status int, code, detail string) *Error {
	return &Error{Kind: kind, text: text, Problem: platform.Problem{
		Type: "https://owlee.io/problems/" + slug, Title: title, Status: status, Code: code, Detail: detail,
	}}
}

func Unauthorized() *Error {
	return &Error{Kind: KindUnauthorized, text: "unauthorized", Problem: platform.ProblemUnauthorized()}
}

func InvalidLogin() *Error {
	return problem(KindInvalidLogin, "invalid login", "invalid-login", "Sign-in failed", 401, "invalid_login", "Invalid email or password.")
}

func Forbidden(detail string) *Error {
	return problem(KindForbidden, "forbidden: "+detail, "forbidden", "Forbidden", 403, "forbidden", detail)
}

// CrossOrigin is a cookie request whose Origin is not OWLEE_PUBLIC_ORIGIN. An
// empty received is a request without Origin that the browser marked
// Sec-Fetch-Site: cross-site.
func CrossOrigin(expected string, received *string) *Error {
	from := "another site (Sec-Fetch-Site: cross-site)"
	if received != nil {
		from = "the origin " + *received
	}
	detail := fmt.Sprintf("This request came from %s, but Owlee accepts changes only from %s. Open Owlee at %s, or set OWLEE_PUBLIC_ORIGIN to the address in the browser.", from, expected, expected)
	return problem(KindCrossOrigin, "forbidden: cross-origin request", "forbidden", "Forbidden", 403, "forbidden", detail)
}

func NotFound() *Error {
	return &Error{Kind: KindNotFound, text: "not found", Problem: platform.ProblemNotFound()}
}

// TokenNotAllowed is an API token on a route outside the product routes.
func TokenNotAllowed() *Error {
	return problem(KindTokenNotAllowed, "forbidden: token not allowed", "token-not-allowed", "Token not allowed", 403, "token_not_allowed", "API tokens cannot use this route. Sign in to Owlee to use it.")
}

func MissingScope(scope Scope) *Error {
	return problem(KindMissingScope, "forbidden: needs "+scope.String(), "missing-scope", "Missing scope", 403, "missing_scope", "This token needs the "+scope.String()+" scope.")
}

// ResourceNotAllowed is a token with a resource limit reaching outside it.
func ResourceNotAllowed() *Error {
	return problem(KindResourceNotAllowed, "forbidden: resource not allowed", "resource-not-allowed", "Resource not allowed", 403, "resource_not_allowed", "This token cannot use this project.")
}

// WorkspaceNotFound is no workspace header, or a user who is not a member of that workspace.
func WorkspaceNotFound() *Error {
	return problem(KindWorkspaceNotFound, "workspace not found", "workspace-not-found", "Workspace not found", 404, "workspace_not_found", "Workspace not found.")
}

func Busy() *Error {
	return &Error{Kind: KindBusy, text: "check already running", Problem: platform.ProblemConflict("A check is already running for this monitor.")}
}

// Offline means the Owlee host has no network, so a failed check proves nothing.
func Offline() *Error {
	return problem(KindOffline, "status host has no network", "host-offline", "Owlee host has no network", 503, "host_offline", "The check failed, but Owlee cannot reach any connectivity target either. The result was not recorded.")
}

func Conflict(detail string) *Error {
	return &Error{Kind: KindConflict, text: "conflict: " + detail, Problem: platform.ProblemConflict(detail)}
}

func InvalidSetupToken() *Error {
	return problem(KindInvalidSetupToken, "invalid setup token", "invalid-setup-token", "Invalid setup token", 401, "invalid_setup_token", "The setup token is invalid or expired.")
}

func SetupUnavailable() *Error {
	return problem(KindSetupUnavailable, "setup unavailable", "setup-unavailable", "Setup unavailable", 409, "setup_unavailable", "This installation has already been initialized.")
}

func RegistrationClosed() *Error {
	return problem(KindRegistrationClosed, "registration closed", "registration-closed", "Registration is closed", 403, "registration_closed", "This Owlee does not accept public sign-up.")
}

func EmailNotConfigured() *Error {
	return problem(KindEmailNotConfigured, "email not configured", "email-not-configured", "Email is not configured", 409, "email_not_configured", "Save a mail server before opening registration.")
}

func BadRequest(detail string) *Error {
	return problem(KindBadRequest, "bad request: "+detail, "bad-request", "Bad request", 400, "bad_request", detail)
}

func Validation(fields map[string]string) *Error {
	return &Error{Kind: KindValidation, text: "validation failed", Problem: platform.ProblemValidation(fields)}
}

// Field is a validation error for one field.
func Field(name, message string) *Error {
	return Validation(map[string]string{name: message})
}

// Limited is 429 with Retry-After of at least one second.
func Limited(retryAfterSecs uint64) *Error {
	e := problem(KindTooManyRequests, "too many requests", "too-many-requests", "Too many requests", 429, "too_many_requests", "Slow down and try again.")
	e.RetryAfter = max(retryAfterSecs, 1)
	return e
}

func Internal() *Error {
	return &Error{Kind: KindInternal, text: "internal error", Problem: platform.ProblemInternal()}
}

// Plain is a text/plain response with the given status, for a request
// rejected before its handler runs (a body that is not JSON, a path id that
// is not a UUID).
func Plain(status int, text string) *Error {
	return &Error{Kind: KindPlain, text: text, Problem: platform.Problem{Status: status}}
}

// logRoute is the route pattern, or the path when no route matched. Some paths
// hold a secret: an invitation token, and the invite link of the web app. Same
// as the access log of the server package.
func logRoute(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	path := r.URL.EscapedPath()
	if strings.HasPrefix(path, "/invite/") {
		return "/invite/{token}"
	}
	return path
}

// WriteError writes err as the response. An error that is not an *Error is a
// database or programming error: it is logged and the client gets 500.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	var typed *Error
	if !errors.As(err, &typed) {
		if errors.Is(r.Context().Err(), context.DeadlineExceeded) {
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		slog.Error("database error", "error", err, "method", r.Method, "route", logRoute(r))
		typed = Internal()
	}
	if typed.Kind == KindPlain {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(typed.Problem.Status)
		w.Write([]byte(typed.text))
		return
	}
	if typed.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.FormatUint(typed.RetryAfter, 10))
	}
	WriteJSON(w, typed.Problem.Status, typed.Problem)
}

package errortrack

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/insights"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
)

// Sentry SDK routes. They take a DSN key, not the session cookie, and answer
// in Sentry's own shape: `{"detail"}` with `X-Sentry-Error`, never a problem.

type handlers struct {
	a *app.App
}

// ingestResponse is built whole before it is written, because the replay
// intake adds a rate-limit entry to whatever the event item produced.
type ingestResponse struct {
	status  int
	headers http.Header
	body    string
}

func (response *ingestResponse) write(w http.ResponseWriter) error {
	for name, values := range response.headers {
		w.Header()[name] = values
	}
	w.WriteHeader(response.status)
	_, _ = io.WriteString(w, response.body)
	return nil
}

func (h *handlers) ingestOptions(w http.ResponseWriter, r *http.Request) error {
	return corsResponse(r, http.StatusOK, http.Header{}, "").write(w)
}

func (h *handlers) ingestSecurity(w http.ResponseWriter, r *http.Request) error {
	return jsonOK(r, "{}").write(w)
}

func (h *handlers) ingestEnvelope(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	appID := r.PathValue("app_id")
	queryKey, err := sentryQuery(r)
	if err != nil {
		return err
	}
	ingest := &h.a.Config.Ingest
	decoded, ipKey, refusal := h.readBody(r, appID, ingest.ReplayMaxBodyBytes)
	if refusal != nil {
		return refusal.write(w)
	}
	parsed, err := parseEnvelope(decoded)
	if err != nil {
		slog.Warn("rejected envelope", "error", err)
		return ingestError(r, http.StatusBadRequest, err.Error()).write(w)
	}
	hasEvent := false
	for _, item := range parsed.items {
		if item.itemType == "event" {
			hasEvent = true
			if len(item.payload) > ingest.ErrorMaxBodyBytes {
				return tooLarge(r).write(w)
			}
		}
	}
	dsnKey := ""
	if dsn, ok := getString(parsed.header, "dsn"); ok {
		dsnKey = publicKeyFromDSN(dsn)
	}
	key, err := resolveKey(authKey(r), queryKey, dsnKey)
	if err != nil {
		return ingestError(r, http.StatusUnauthorized, err.Error()).write(w)
	}
	target, err := appForIngest(ctx, h.a.DB, appID, key)
	if err != nil {
		return ingestErrorFrom(r, err).write(w)
	}
	if refusal := h.admitOrigin(r, target); refusal != nil {
		return refusal.write(w)
	}
	replay := replayItemsOf(parsed)
	hasCheckIn := target.AcceptCheckIns && slices.ContainsFunc(parsed.items, func(item envelopeItem) bool {
		return item.itemType == "check_in"
	})
	// A replay-only envelope takes from the replay buckets instead.
	takesErrorTokens := hasEvent || hasCheckIn || replay.empty()
	if takesErrorTokens {
		if refusal := h.admitApp(r, target); refusal != nil {
			return refusal.write(w)
		}
	}
	var response *ingestResponse
	seenEvent := false
	for _, item := range parsed.items {
		if item.itemType != "event" {
			continue
		}
		// An envelope carries at most one event. More would be stored for
		// a single rate-limit token.
		if seenEvent {
			h.a.ErrorIntake.Dropped(target.ID, app.DropMalformed)
			slog.Warn("dropped extra event item in envelope")
			continue
		}
		seenEvent = true
		payload, err := decodeValue(item.payload)
		if err != nil {
			h.a.ErrorIntake.Dropped(target.ID, app.DropMalformed)
			slog.Warn("skipped malformed event item", "error", err)
			continue
		}
		accepted, err := h.acceptEvent(r, target, normalizeEvent(payload))
		if err != nil {
			h.a.ErrorIntake.Dropped(target.ID, app.DropStorageFailed)
			slog.Error("failed to store sentry event", "error", err)
			return ingestError(r, http.StatusInternalServerError, "failed to store event").write(w)
		}
		response = accepted.response(r)
	}
	seenCheckIn := false
	for _, item := range parsed.items {
		if item.itemType != "check_in" || !target.AcceptCheckIns {
			continue
		}
		if seenCheckIn {
			slog.Warn("dropped extra check-in item in envelope")
			continue
		}
		seenCheckIn = true
		// A resend is safe: the event above is stored once per id, and the
		// replay below is not taken yet.
		if err := h.acceptCheckIn(r, target, item.payload); err != nil {
			slog.Error("failed to store sentry check-in", "error", err)
			return ingestError(r, http.StatusInternalServerError, "failed to store check-in").write(w)
		}
	}
	var replayRefusal *replayLimit
	if !replay.empty() {
		replayRefusal = h.replayIntake(ctx, target, replay, takesErrorTokens, ipKey)
	}
	if response == nil {
		response = jsonOK(r, "{}")
	}
	if replayRefusal != nil {
		addRateLimit(response, replayRefusal.headerEntry())
	}
	return response.write(w)
}

func (h *handlers) ingestStore(w http.ResponseWriter, r *http.Request) error {
	appID := r.PathValue("app_id")
	queryKey, err := sentryQuery(r)
	if err != nil {
		return err
	}
	decoded, _, refusal := h.readBody(r, appID, h.a.Config.Ingest.ErrorMaxBodyBytes)
	if refusal != nil {
		return refusal.write(w)
	}
	payload, err := decodeValue(decoded)
	if err != nil {
		return ingestError(r, http.StatusBadRequest, "store body is not JSON").write(w)
	}
	// The legacy store route has no envelope header, so no DSN to read a key from.
	key, err := resolveKey(authKey(r), queryKey, "")
	if err != nil {
		return ingestError(r, http.StatusUnauthorized, err.Error()).write(w)
	}
	target, err := appForIngest(r.Context(), h.a.DB, appID, key)
	if err != nil {
		return ingestErrorFrom(r, err).write(w)
	}
	if refusal := h.admitOrigin(r, target); refusal != nil {
		return refusal.write(w)
	}
	if refusal := h.admitApp(r, target); refusal != nil {
		return refusal.write(w)
	}
	accepted, err := h.acceptEvent(r, target, normalizeEvent(payload))
	if err != nil {
		h.a.ErrorIntake.Dropped(target.ID, app.DropStorageFailed)
		slog.Error("failed to store sentry event", "error", err)
		return ingestError(r, http.StatusInternalServerError, "failed to store event").write(w)
	}
	if response := accepted.response(r); response != nil {
		return response.write(w)
	}
	return jsonOK(r, "{}").write(w)
}

// accepted is what became of one event: stored under an id, refused by a
// limit, or neither when an inbound filter matched. A filtered event answers
// 200 so the SDK neither retries nor backs off.
type accepted struct {
	storedID string
	limited  *ingestResponse
}

func (a accepted) response(r *http.Request) *ingestResponse {
	switch {
	case a.limited != nil:
		return a.limited
	case a.storedID != "":
		return jsonOK(r, marshalValue(map[string]any{"id": a.storedID}))
	}
	return nil
}

// readBody takes the sender's rate-limit token before any of the body is
// read, then reads and decodes at most maxBody. A sender with a wrong key or
// a malformed body spends tokens too. It returns the client's rate-limit key,
// so a replay-only envelope can give its error token back.
func (h *handlers) readBody(r *http.Request, claimedAppID string, maxBody int) ([]byte, string, *ingestResponse) {
	client := app.ClientOf(h.a.Config, r)
	if limit := h.a.Limits.ErrorIP.Check("error-ip:" + client.LimitKey); !limit.Allowed {
		h.a.ErrorIntake.DroppedIfKnown(claimedAppID, app.DropClientRateLimit)
		// The category is not known before the body is read.
		return nil, "", rateLimited(r, limit.RetryAfterSecs, "error;replay", "ip", "")
	}
	if r.ContentLength > int64(maxBody) {
		return nil, "", tooLarge(r)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBody)+1))
	if err != nil || len(body) > maxBody {
		return nil, "", tooLarge(r)
	}
	encoding, _ := headerText(r, "Content-Encoding")
	decoded, err := app.DecodeBody(encoding, body, maxBody)
	if err != nil {
		slog.Warn("rejected error ingest body", "error", err)
		if errors.Is(err, app.ErrBodyTooLarge) {
			return nil, "", tooLarge(r)
		}
		return nil, "", ingestError(r, http.StatusBadRequest, err.Error())
	}
	return decoded, client.LimitKey, nil
}

// admitOrigin runs before the buckets, so other web pages cannot use up the
// app's bucket. A request without `Origin` and `Referer` passes, as server
// SDKs send neither. A script can still forge `Origin`.
func (h *handlers) admitOrigin(r *http.Request, target *errorApp) *ingestResponse {
	if len(target.AllowedDomains) == 0 || slices.Contains(target.AllowedDomains, "*") {
		return nil
	}
	host, ok := insights.RequestHost(insights.HeaderText(r.Header, "Origin"), insights.HeaderText(r.Header, "Referer"))
	if !ok || insights.HostAllowed(host, target.AllowedDomains, h.a.Config.Environment == platform.Development) {
		return nil
	}
	h.a.ErrorIntake.Dropped(target.ID, app.DropOriginNotAllowed)
	return ingestError(r, http.StatusForbidden, "origin is not allowed for this app")
}

func (h *handlers) admitApp(r *http.Request, target *errorApp) *ingestResponse {
	limit := h.a.Limits.ErrorProject.Check("error-app:" + target.ID)
	if limit.Allowed {
		return nil
	}
	h.a.ErrorIntake.Dropped(target.ID, app.DropSourceRateLimit)
	return rateLimited(r, limit.RetryAfterSecs, "error", "key", "")
}

func (h *handlers) acceptEvent(r *http.Request, target *errorApp, event *normalizedEvent) (accepted, error) {
	ctx := r.Context()
	for _, filter := range target.InboundFilters {
		if filter.matches(event) {
			h.a.ErrorIntake.Dropped(target.ID, app.DropFiltered)
			return accepted{}, nil
		}
	}
	// Before the quotas, which run inside the store transaction.
	event, err := h.resolveSourcemaps(ctx, target.ID, event)
	if err != nil {
		return accepted{}, err
	}
	if event, err = h.resolveProguard(ctx, target.ID, event); err != nil {
		return accepted{}, err
	}
	global, err := quota.ErrorQuota(ctx, h.a.DB)
	if err != nil {
		return accepted{}, err
	}
	ingest := &h.a.Config.Ingest
	stored, err := ingestEvent(ctx, h.a.DB, h.a.Config.AppKey, target, event,
		quota.Effective(global, target.DailyQuota), ingest.ErrorKeepFirst, ingest.ErrorSampleWindowSecs)
	if err != nil {
		return accepted{}, err
	}
	if stored.refused != "" {
		h.a.ErrorIntake.Dropped(target.ID, stored.refused)
		scope, code := "organization", "quota_exceeded"
		if stored.refused == app.DropSpikeProtection {
			scope, code = "project", "spike_protection"
		}
		return accepted{limited: rateLimited(r, stored.retryAfterSec, "error", scope, code)}, nil
	}
	h.a.ErrorIntake.Stored(target.ID)
	if stored.alert != nil {
		sendIssueAlert(ctx, h.a, target, *stored.alert)
	}
	return accepted{storedID: stored.id}, nil
}

func tooLarge(r *http.Request) *ingestResponse {
	return ingestError(r, http.StatusRequestEntityTooLarge, "payload too large")
}

func rateLimited(r *http.Request, retryAfter uint64, categories, scope, reason string) *ingestResponse {
	retry := strconv.FormatUint(max(retryAfter, 1), 10)
	response := ingestError(r, http.StatusTooManyRequests, "rate limit exceeded")
	response.headers.Set("Retry-After", retry)
	entry := retry + ":" + categories + ":" + scope
	if reason != "" {
		entry += ":" + reason
	}
	addRateLimit(response, entry)
	return response
}

// addRateLimit appends one entry to `X-Sentry-Rate-Limits`, which SDKs read
// on every response.
func addRateLimit(response *ingestResponse, entry string) {
	if existing := response.headers.Get("X-Sentry-Rate-Limits"); existing != "" {
		entry = existing + ", " + entry
	}
	response.headers.Set("X-Sentry-Rate-Limits", entry)
	response.headers.Set("Access-Control-Expose-Headers", "Retry-After, X-Sentry-Rate-Limits, X-Sentry-Error")
}

func authKey(r *http.Request) string {
	for _, name := range []string{"X-Sentry-Auth", "Authorization"} {
		if value, ok := headerText(r, name); ok {
			if key := sentryKeyFromHeader(value); key != "" {
				return key
			}
		}
	}
	return ""
}

func sentryKeyFromHeader(value string) string {
	rest := strings.TrimSpace(value)
	for strings.HasPrefix(rest, "Sentry") {
		rest = rest[len("Sentry"):]
	}
	for _, part := range strings.Split(strings.TrimSpace(rest), ",") {
		part = strings.TrimSpace(part)
		raw, found := strings.CutPrefix(part, "sentry_key=")
		if !found {
			if raw, found = strings.CutPrefix(part, "sentry_key:"); !found {
				continue
			}
		}
		if key := strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), `"`)); key != "" {
			return key
		}
	}
	return ""
}

func publicKeyFromDSN(dsn string) string {
	parts := strings.Split(dsn, "://")
	if len(parts) < 2 {
		return ""
	}
	userinfo, _, _ := strings.Cut(parts[1], "@")
	key, _, _ := strings.Cut(userinfo, ":")
	if key = strings.TrimSpace(key); key == "" {
		return ""
	}
	return percentDecode(key)
}

// percentDecode has two quirks: a `+` may stand in for
// the first hex digit, and a result that is not UTF-8 leaves the key as sent.
func percentDecode(value string) string {
	output := make([]byte, 0, len(value))
	for index := 0; index < len(value); {
		if value[index] == '%' && index+2 < len(value) {
			digits := strings.TrimPrefix(value[index+1:index+3], "+")
			if decoded, err := strconv.ParseUint(digits, 16, 8); err == nil {
				output = append(output, byte(decoded))
				index += 3
				continue
			}
		}
		output = append(output, value[index])
		index++
	}
	if !utf8.Valid(output) {
		return value
	}
	return string(output)
}

var (
	errMissingKey  = errors.New("missing sentry public key")
	errKeyMismatch = errors.New("sentry public key mismatch")
	errDSNMismatch = errors.New("dsn public key does not match sentry auth")
)

// sentryQuery decodes the query string before the body is read and returns
// `?sentry_key=`. A bad query string is a plain 400, without CORS headers.
func sentryQuery(r *http.Request) (string, error) {
	var key, version, client *string
	err := app.QueryOf(r).Decode(
		app.OptionalString("sentry_key", &key),
		app.OptionalString("sentry_version", &version),
		app.OptionalString("sentry_client", &client),
	)
	if err != nil || key == nil {
		return "", err
	}
	return *key, nil
}

// resolveKey picks the key the request presents. The header and the query
// must agree, and a DSN in the envelope must agree with them. The DSN alone
// counts only when neither is there. An empty argument is an absent key.
func resolveKey(headerKey, queryKey, dsnKey string) (string, error) {
	presented := headerKey
	if presented == "" {
		presented = queryKey
	} else if queryKey != "" && queryKey != headerKey {
		return "", errKeyMismatch
	}
	if presented == "" {
		if dsnKey == "" {
			return "", errMissingKey
		}
		return dsnKey, nil
	}
	if dsnKey != "" && dsnKey != presented {
		return "", errDSNMismatch
	}
	return presented, nil
}

// headerText is the first value of the header when it is visible ASCII or
// tab. A value with any other byte counts as absent.
func headerText(r *http.Request, name string) (string, bool) {
	values := r.Header.Values(name)
	if len(values) == 0 {
		return "", false
	}
	for i := 0; i < len(values[0]); i++ {
		if b := values[0][i]; (b < 0x20 && b != '\t') || b >= 0x7f {
			return "", false
		}
	}
	return values[0], true
}

func jsonOK(r *http.Request, body string) *ingestResponse {
	return corsResponse(r, http.StatusOK, http.Header{"Content-Type": {"application/json"}}, body)
}

func ingestError(r *http.Request, status int, message string) *ingestResponse {
	headers := http.Header{"Content-Type": {"application/json"}}
	if validHeaderValue(message) {
		headers.Set("X-Sentry-Error", message)
	}
	return corsResponse(r, status, headers, marshalValue(map[string]any{"detail": message}))
}

func validHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		if b := value[i]; (b < 0x20 && b != '\t') || b == 0x7f {
			return false
		}
	}
	return true
}

func ingestErrorFrom(r *http.Request, err error) *ingestResponse {
	switch {
	case app.Is(err, app.KindUnauthorized):
		return ingestError(r, http.StatusUnauthorized, "invalid sentry public key")
	case app.Is(err, app.KindNotFound):
		return ingestError(r, http.StatusNotFound, "unknown app")
	}
	slog.Error("database error", "error", err)
	return ingestError(r, http.StatusInternalServerError, "internal error")
}

func corsResponse(r *http.Request, status int, headers http.Header, body string) *ingestResponse {
	headers.Set("Access-Control-Allow-Origin", "*")
	headers.Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	allow, ok := headerText(r, "Access-Control-Request-Headers")
	if !ok {
		allow = "Content-Type, X-Sentry-Auth, Authorization, X-Requested-With, baggage, sentry-trace"
	}
	headers.Set("Access-Control-Allow-Headers", allow)
	headers.Set("Access-Control-Max-Age", "86400")
	return &ingestResponse{status: status, headers: headers, body: body}
}

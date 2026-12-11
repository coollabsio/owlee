package telemetry

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
)

// OTLP/HTTP intake: POST /otlp/v1/{logs,traces,metrics}. Logs and spans are
// stored. Metrics answer 200 with every item rejected in partial_success.

const (
	// Rows of one multi-row INSERT.
	insertRows        = 500
	logInsertColumns  = 13
	spanInsertColumns = 21
	// Operations of one service in the rollup. More go to (other).
	maxOperations  = 200
	otherOperation = "(other)"
)

func intakeHandler(a *app.App, signal Signal) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		intake(a, w, r, signal, func(ctx context.Context) (*source, error) {
			token, ok := app.BearerToken(r.Header)
			if !ok {
				return nil, nil
			}
			return sourceForToken(ctx, a.DB, token)
		})
		return nil
	}
}

// IntakeLogs answers an OTLP logs request as `POST /otlp/v1/logs` does, for
// the source that sourceOf names in place of the bearer token. sourceOf runs
// after the client bucket. An empty id, or a deleted source, is 401.
func IntakeLogs(a *app.App, w http.ResponseWriter, r *http.Request, sourceOf func(context.Context) (string, error)) {
	intake(a, w, r, Logs, func(ctx context.Context) (*source, error) {
		id, err := sourceOf(ctx)
		if err != nil || id == "" {
			return nil, err
		}
		return liveSource(ctx, a.DB, id)
	})
}

// intake runs the guards in order of cost: client bucket, token, source
// bucket, body size, body format, quota. find is the token step: the source
// of the request, or nil.
func intake(a *app.App, w http.ResponseWriter, r *http.Request, signal Signal, find func(context.Context) (*source, error)) {
	contentType, _ := app.HeaderText(r.Header, "Content-Type")
	encoding, ok := encodingOf(contentType)
	if !ok {
		otlpError(w, JSON, http.StatusUnsupportedMediaType, "use Content-Type application/x-protobuf or application/json")
		return
	}
	client := app.ClientOf(a.Config, r)
	if byIP := a.Limits.OTLPIP.Check("otlp-ip:" + client.LimitKey); !byIP.Allowed {
		otlpLimited(w, encoding, byIP.RetryAfterSecs, "rate limit exceeded")
		return
	}
	ctx := r.Context()
	s, err := find(ctx)
	if err != nil {
		slog.Error("failed to read telemetry source", "error", err)
		otlpError(w, encoding, http.StatusInternalServerError, "internal error")
		return
	}
	if s == nil {
		otlpError(w, encoding, http.StatusUnauthorized, "invalid or missing bearer token")
		return
	}
	key := intakeKey(s.id, signal)
	if bySource := a.Limits.OTLPSource.Check("otlp-source:" + s.id); !bySource.Allowed {
		// The items are not counted before the body is read, so the request counts as one.
		a.TelemetryIntake.Dropped(key, app.DropSourceRateLimit)
		otlpLimited(w, encoding, bySource.RetryAfterSecs, "rate limit exceeded")
		return
	}
	body, refusal := readOTLPBody(a, r)
	if refusal != 0 {
		a.TelemetryIntake.Dropped(key, app.DropMalformed)
		if refusal == http.StatusRequestEntityTooLarge {
			otlpError(w, encoding, refusal, "body is above the size limit")
		} else {
			otlpError(w, encoding, refusal, "body could not be read or decompressed")
		}
		return
	}
	received := platform.Now().Millis()
	var b batch
	var invalid uint64
	switch signal {
	case Logs:
		request, err := decodeLogs(body, encoding)
		if err != nil {
			refuseBody(a, w, key, encoding, err)
			return
		}
		b.logs = normalizeLogs(request, received)
	case Traces:
		request, err := decodeTraces(body, encoding)
		if err != nil {
			refuseBody(a, w, key, encoding, err)
			return
		}
		b.spans, invalid = normalizeSpans(request, received)
		b.traces = true
	case Metrics:
		count, err := countPoints(body, encoding)
		if err != nil {
			a.TelemetryIntake.Dropped(key, app.DropMalformed)
			otlpError(w, encoding, http.StatusBadRequest, err.Error())
			return
		}
		if count > 0 {
			a.TelemetryIntake.DroppedMany(key, count, app.DropUnsupported)
		}
		otlpRespond(w, encoding, http.StatusOK, exportResponse(Metrics, encoding, count, "metrics are not stored yet"))
		return
	}
	store(ctx, a, w, s, key, encoding, &b, invalid)
}

// batch is the normalized items of one request: logs, or spans when traces is set.
type batch struct {
	traces bool
	logs   []logRow
	spans  []spanRow
}

func (b *batch) len() int {
	if b.traces {
		return len(b.spans)
	}
	return len(b.logs)
}

func (b *batch) signal() Signal {
	if b.traces {
		return Traces
	}
	return Logs
}

// quotaKind is the ingest_usage kind.
func (b *batch) quotaKind() string {
	if b.traces {
		return "span"
	}
	return "log"
}

func (b *batch) quotaMessage() string {
	if b.traces {
		return "daily span quota reached"
	}
	return "daily log quota reached"
}

// quota is a source's own cap for logs. Spans have the instance cap.
func (b *batch) quota(a *app.App, s *source) int64 {
	if b.traces {
		return a.Config.Ingest.SpanDailyQuota
	}
	if s.dailyQuota != nil {
		return *s.dailyQuota
	}
	return a.Config.Ingest.LogDailyQuota
}

// store keeps what the quota allows. invalid items were dropped by normalization.
func store(ctx context.Context, a *app.App, w http.ResponseWriter, s *source, key string, encoding Encoding, b *batch, invalid uint64) {
	signal := b.signal()
	if invalid > 0 {
		a.TelemetryIntake.DroppedMany(key, invalid, app.DropMalformed)
	}
	const invalidMessage = "invalid trace or span id"
	total := b.len()
	if total == 0 {
		otlpRespond(w, encoding, http.StatusOK, exportResponse(signal, encoding, invalid, invalidMessage))
		return
	}
	stored, err := write(ctx, a, s, b)
	if err != nil {
		a.TelemetryIntake.DroppedMany(key, uint64(total), app.DropStorageFailed)
		slog.Error("failed to store telemetry", "error", err, "signal", signal.name())
		otlpError(w, encoding, http.StatusServiceUnavailable, "failed to store telemetry")
		return
	}
	over := uint64(total - stored)
	if stored > 0 {
		a.TelemetryIntake.StoredMany(key, uint64(stored))
	}
	if over > 0 {
		a.TelemetryIntake.DroppedMany(key, over, app.DropDailyQuota)
	}
	if stored == 0 {
		otlpLimited(w, encoding, quota.SecsUntilUTCMidnight(), b.quotaMessage())
		return
	}
	message := invalidMessage
	if over > 0 {
		message = b.quotaMessage()
	}
	otlpRespond(w, encoding, http.StatusOK, exportResponse(signal, encoding, over+invalid, message))
}

// write reserves quota, then stores the granted items, and returns how many
// were stored. The rest are over the quota. A failed write gives its reservation back.
func write(ctx context.Context, a *app.App, s *source, b *batch) (int, error) {
	day := quota.Today()
	kind := b.quotaKind()
	granted, err := reserve(ctx, a.DB, kind, s.id, day, b.len(), b.quota(a, s))
	if err != nil || granted == 0 {
		return 0, err
	}
	if b.traces {
		err = insertSpans(ctx, a.DB, s, b.spans[:granted])
	} else {
		err = insertLogs(ctx, a.DB, s, b.logs[:granted])
	}
	if err != nil {
		// The request may be cancelled; the reservation must still go back.
		detached, cancel := app.Detached(ctx, app.DetachedQueries)
		defer cancel()
		if _, released := a.DB.ExecContext(detached,
			"UPDATE ingest_usage SET count = count - $1 WHERE kind = $2 AND subject_id = $3 AND day = $4",
			int64(granted), kind, s.id, day); released != nil {
			slog.Warn("failed to release quota", "error", released, "kind", kind)
		}
		return 0, err
	}
	return granted, nil
}

// reserve adds up to wanted items to the day's count without passing quota,
// and returns how many were added. It is a short transaction of its own: the
// first statement locks the counter row, so parallel requests cannot pass the
// cap together, and the row writes do not hold that lock.
func reserve(ctx context.Context, db *platform.Database, kind, sourceID, day string, wanted int, limit int64) (int, error) {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var used int64
	if err := tx.QueryRowContext(ctx,
		"INSERT INTO ingest_usage (kind, subject_id, day, count) VALUES ($1, $2, $3, 0) "+
			"ON CONFLICT (kind, subject_id, day) DO UPDATE SET count = ingest_usage.count "+
			"RETURNING count", kind, sourceID, day).Scan(&used); err != nil {
		return 0, err
	}
	granted := min(int64(wanted), max(saturatingSub(limit, used), 0))
	if granted > 0 {
		if _, err := tx.ExecContext(ctx,
			"UPDATE ingest_usage SET count = count + $1 WHERE kind = $2 AND subject_id = $3 AND day = $4",
			granted, kind, sourceID, day); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(granted), nil
}

// insertLogs writes every row and the source's first log time in one transaction.
func insertLogs(ctx context.Context, db *platform.Database, s *source, rows []logRow) error {
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids := make([]string, len(rows))
	for index := range ids {
		ids[index] = platform.NewID().String()
	}
	for start := 0; start < len(rows); start += insertRows {
		chunk := rows[start:min(start+insertRows, len(rows))]
		binds := make([]any, 0, len(chunk)*logInsertColumns)
		for index, row := range chunk {
			binds = append(binds, ids[start+index], s.id, row.timeMs, row.level.String(), row.severityText,
				row.service, row.environment, row.host, row.body, row.traceID, row.spanID,
				row.attributesJSON, row.resourceJSON)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO logs (id, source_id, time_ms, level, severity_text, service, environment, host, "+
			"body, trace_id, span_id, attributes_json, resource_json) VALUES "+
			placeholders(db.Backend(), len(chunk), logInsertColumns), binds...); err != nil {
			return err
		}
	}
	var pairs []any
	for index, row := range rows {
		for _, pair := range row.attributes {
			pairs = append(pairs, ids[index], pair.key, pair.value)
		}
	}
	for start := 0; start < len(pairs); start += insertRows * 3 {
		chunk := pairs[start:min(start+insertRows*3, len(pairs))]
		if _, err := tx.ExecContext(ctx, "INSERT INTO log_attributes (log_id, key, value) VALUES "+
			placeholders(db.Backend(), len(chunk)/3, 3), chunk...); err != nil {
			return err
		}
	}
	if s.firstLogAt == nil {
		if _, err := tx.ExecContext(ctx,
			"UPDATE telemetry_sources SET first_log_at = $1 WHERE id = $2 AND first_log_at IS NULL",
			platform.Now().Millis(), s.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type spanKey struct{ traceID, spanID string }

// insertSpans writes the spans, their attributes, and the rollup in one
// transaction. A span that is already stored, from a retry, is skipped by the
// insert and is not counted again in the rollup.
func insertSpans(ctx context.Context, db *platform.Database, s *source, rows []spanRow) error {
	backend := db.Backend()
	tx, err := db.BeginImmediate(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var inserted []*spanRow
	for start := 0; start < len(rows); start += insertRows {
		chunk := rows[start:min(start+insertRows, len(rows))]
		binds := make([]any, 0, len(chunk)*spanInsertColumns)
		for _, row := range chunk {
			binds = append(binds, s.id, row.traceID, row.spanID, row.parentSpanID, row.service, row.environment,
				row.host, row.name, row.kind.String(), row.startUs, row.durationUs, row.status.String(),
				row.statusMessage, platform.Bit(row.isEntry), row.httpMethod, row.httpRoute, row.httpStatus,
				row.attributesJSON, row.eventsJSON, row.linksJSON, row.resourceJSON)
		}
		fresh := map[spanKey]bool{}
		if err := eachRow(ctx, tx, "INSERT INTO spans (source_id, trace_id, span_id, parent_span_id, service, environment, "+
			"host, name, kind, start_us, duration_us, status, status_message, is_entry, http_method, "+
			"http_route, http_status, attributes_json, events_json, links_json, resource_json) "+
			"VALUES "+placeholders(backend, len(chunk), spanInsertColumns)+" ON CONFLICT DO NOTHING RETURNING trace_id, span_id",
			binds, func(result *sql.Rows) error {
				var key spanKey
				err := result.Scan(&key.traceID, &key.spanID)
				fresh[key] = true
				return err
			}); err != nil {
			return err
		}
		// Deleting takes a span sent two times in one chunk only once.
		for index := range chunk {
			key := spanKey{chunk[index].traceID, chunk[index].spanID}
			if fresh[key] {
				delete(fresh, key)
				inserted = append(inserted, &chunk[index])
			}
		}
	}
	var pairs []any
	for _, row := range inserted {
		for _, pair := range row.attributes {
			pairs = append(pairs, s.id, row.traceID, row.spanID, pair.key, pair.value)
		}
	}
	for start := 0; start < len(pairs); start += insertRows * 5 {
		chunk := pairs[start:min(start+insertRows*5, len(pairs))]
		if _, err := tx.ExecContext(ctx, "INSERT INTO span_attributes (source_id, trace_id, span_id, key, value) VALUES "+
			placeholders(backend, len(chunk)/5, 5), chunk...); err != nil {
			return err
		}
	}
	var entries []*spanRow
	for _, row := range inserted {
		if row.isEntry {
			entries = append(entries, row)
		}
	}
	if len(entries) > 0 {
		if err := rollup(ctx, tx, s.id, entries); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// tally is one rollup row: entry spans of one service, operation, and minute.
type tally struct {
	count, errors, durationSumUs int64
	histogram                    [buckets]int64
}

type tallyKey struct {
	service, operation string
	minute             int64
}

type serviceOperation struct{ service, operation string }

// rollup adds the entry spans to their operation's row and to the service total (operation ”).
func rollup(ctx context.Context, tx *platform.Tx, sourceID string, entries []*spanRow) error {
	wantedSet := map[serviceOperation]bool{}
	for _, row := range entries {
		wantedSet[serviceOperation{row.service, row.operation()}] = true
	}
	// Sorted, so parallel requests take the row locks in the same order.
	wanted := make([]serviceOperation, 0, len(wantedSet))
	for pair := range wantedSet {
		wanted = append(wanted, pair)
	}
	sort.Slice(wanted, func(i, j int) bool {
		if wanted[i].service != wanted[j].service {
			return wanted[i].service < wanted[j].service
		}
		return wanted[i].operation < wanted[j].operation
	})
	known := map[string]map[string]bool{}
	stored := map[serviceOperation]string{}
	for _, pair := range wanted {
		names, loaded := known[pair.service]
		if !loaded {
			names = map[string]bool{}
			if err := eachRow(ctx, tx, "SELECT operation FROM span_operations WHERE source_id = $1 AND service = $2",
				[]any{sourceID, pair.service}, func(rows *sql.Rows) error {
					var name string
					err := rows.Scan(&name)
					names[name] = true
					return err
				}); err != nil {
				return err
			}
			known[pair.service] = names
		}
		switch {
		case names[pair.operation]:
			stored[pair] = pair.operation
		case len(names) < maxOperations:
			if _, err := tx.ExecContext(ctx, "INSERT INTO span_operations (source_id, service, operation) VALUES ($1, $2, $3) "+
				"ON CONFLICT DO NOTHING", sourceID, pair.service, pair.operation); err != nil {
				return err
			}
			names[pair.operation] = true
			stored[pair] = pair.operation
		default:
			stored[pair] = otherOperation
		}
	}
	tallies := map[tallyKey]*tally{}
	for _, row := range entries {
		operation := stored[serviceOperation{row.service, row.operation()}]
		minute := floorDiv(row.startUs, 60_000_000)
		for _, name := range []string{operation, ""} {
			key := tallyKey{row.service, name, minute}
			t := tallies[key]
			if t == nil {
				t = &tally{}
				tallies[key] = t
			}
			t.count++
			if row.status == statusError {
				t.errors++
			}
			t.durationSumUs = saturatingAdd(t.durationSumUs, row.durationUs)
			t.histogram[bucketIndex(row.durationUs)]++
		}
	}
	keys := make([]tallyKey, 0, len(tallies))
	for key := range tallies {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.service != b.service {
			return a.service < b.service
		}
		if a.operation != b.operation {
			return a.operation < b.operation
		}
		return a.minute < b.minute
	})
	bucketColumns := make([]string, buckets)
	for index := range bucketColumns {
		bucketColumns[index] = fmt.Sprintf("b%02d", index)
	}
	var updates []string
	for _, column := range append([]string{"count", "errors", "duration_sum_us"}, bucketColumns...) {
		updates = append(updates, column+" = span_rollups."+column+" + excluded."+column)
	}
	columns := 7 + buckets
	for start := 0; start < len(keys); start += insertRows {
		chunk := keys[start:min(start+insertRows, len(keys))]
		binds := make([]any, 0, len(chunk)*columns)
		for _, key := range chunk {
			t := tallies[key]
			binds = append(binds, sourceID, key.service, key.operation, key.minute, t.count, t.errors, t.durationSumUs)
			for _, count := range t.histogram {
				binds = append(binds, count)
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO span_rollups (source_id, service, operation, minute, count, errors, "+
			"duration_sum_us, "+strings.Join(bucketColumns, ", ")+") VALUES "+placeholders(tx.Backend(), len(chunk), columns)+
			" ON CONFLICT (source_id, service, operation, minute) DO UPDATE SET "+strings.Join(updates, ", "), binds...); err != nil {
			return err
		}
	}
	return nil
}

// placeholders is `($1, $2), ($3, $4)` for two rows of two columns on
// Postgres, `(?, ?), (?, ?)` on SQLite. Numbered parameters cost SQLite time
// that grows faster than the row count: 500-row statements stored 12,000 rows
// per second with them and 48,000 without.
func placeholders(backend platform.Backend, rows, columns int) string {
	var sql strings.Builder
	sql.Grow(rows * columns * 5)
	for row := range rows {
		if row > 0 {
			sql.WriteString(", ")
		}
		sql.WriteByte('(')
		for column := range columns {
			if column > 0 {
				sql.WriteString(", ")
			}
			if backend == platform.SQLite {
				sql.WriteByte('?')
			} else {
				sql.WriteByte('$')
				sql.WriteString(strconv.Itoa(row*columns + column + 1))
			}
		}
		sql.WriteByte(')')
	}
	return sql.String()
}

// readOTLPBody reads at most OWLEE_OTLP_MAX_BODY_BYTES, before and after
// gzip. A refusal is 413 or 400.
func readOTLPBody(a *app.App, r *http.Request) ([]byte, int) {
	body, err := app.ReadIngestBody(r, a.Config.Ingest.OTLPMaxBodyBytes)
	if err != nil {
		slog.Warn("rejected OTLP body", "error", err)
		if errors.Is(err, app.ErrBodyTooLarge) {
			return nil, http.StatusRequestEntityTooLarge
		}
		return nil, http.StatusBadRequest
	}
	return body, 0
}

// refuseBody answers a body that does not decode: 413 for too many items,
// else 400.
func refuseBody(a *app.App, w http.ResponseWriter, key string, encoding Encoding, err error) {
	a.TelemetryIntake.Dropped(key, app.DropMalformed)
	status := http.StatusBadRequest
	if errors.Is(err, errTooManyItems) {
		status = http.StatusRequestEntityTooLarge
	}
	otlpError(w, encoding, status, err.Error())
}

// otlpError writes a google.rpc.Status with the gRPC code the OTLP specification asks for.
func otlpError(w http.ResponseWriter, encoding Encoding, status int, message string) {
	code := int32(3)
	switch status {
	case http.StatusUnauthorized:
		code = 16
	case http.StatusTooManyRequests:
		code = 8
	case http.StatusServiceUnavailable, http.StatusInternalServerError:
		code = 14
	}
	otlpRespond(w, encoding, status, statusBody(encoding, code, message))
}

func otlpLimited(w http.ResponseWriter, encoding Encoding, retryAfterSecs uint64, message string) {
	w.Header().Set("Retry-After", strconv.FormatUint(max(retryAfterSecs, 1), 10))
	otlpError(w, encoding, http.StatusTooManyRequests, message)
}

func otlpRespond(w http.ResponseWriter, encoding Encoding, status int, body []byte) {
	w.Header().Set("Content-Type", encoding.contentType())
	w.WriteHeader(status)
	w.Write(body)
}

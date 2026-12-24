package status

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
)

// CheckType is what a check tests. Server monitors use only http and tcp.
// Agents also run database checks, stored as tcp jobs with this type beside them.
type CheckType string

const (
	CheckHTTP      CheckType = "http"
	CheckTCP       CheckType = "tcp"
	CheckPostgres  CheckType = "postgres"
	CheckMySQL     CheckType = "mysql"
	CheckRedis     CheckType = "redis"
	CheckHeartbeat CheckType = "heartbeat"
)

// checkTypes are the variants in the order an unknown variant error lists them.
var checkTypes = []CheckType{CheckHTTP, CheckTCP, CheckPostgres, CheckMySQL, CheckRedis, CheckHeartbeat}

func ParseCheckType(value string) (CheckType, bool) { return parseVariant(value, checkTypes) }

func (CheckType) BodyVariants() []string { return variantNames(checkTypes) }

func (c CheckType) JobType() JobType {
	if c == CheckHTTP {
		return JobHTTP
	}
	return JobTCP
}

func (c *CheckType) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, c, ParseCheckType, "check type")
}

type JobType string

const (
	JobHTTP      JobType = "http"
	JobTCP       JobType = "tcp"
	JobHeartbeat JobType = "heartbeat"
)

// jobTypes are the variants in the order an unknown variant error lists them.
var jobTypes = []JobType{JobHTTP, JobTCP, JobHeartbeat}

func ParseJobType(value string) (JobType, bool) { return parseVariant(value, jobTypes) }

func (JobType) BodyVariants() []string { return variantNames(jobTypes) }

func (j *JobType) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, j, ParseJobType, "job type")
}

type MonitorState string

const (
	StatePending  MonitorState = "pending"
	StateUp       MonitorState = "up"
	StateDegraded MonitorState = "degraded"
	StateDown     MonitorState = "down"
)

// monitorStates are the variants in the order an unknown variant error lists them.
var monitorStates = []MonitorState{StatePending, StateUp, StateDegraded, StateDown}

func ParseMonitorState(value string) (MonitorState, bool) { return parseVariant(value, monitorStates) }

func (MonitorState) BodyVariants() []string { return variantNames(monitorStates) }

func (s *MonitorState) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, s, ParseMonitorState, "monitor state")
}

type CheckStatus string

const (
	CheckSuccess     CheckStatus = "success"
	CheckDegraded    CheckStatus = "degraded"
	CheckFailure     CheckStatus = "failure"
	CheckMaintenance CheckStatus = "maintenance"
)

// checkStatuses are the variants in the order an unknown variant error lists them.
var checkStatuses = []CheckStatus{CheckSuccess, CheckDegraded, CheckFailure, CheckMaintenance}

func ParseCheckStatus(value string) (CheckStatus, bool) { return parseVariant(value, checkStatuses) }

func (CheckStatus) BodyVariants() []string { return variantNames(checkStatuses) }

func (s *CheckStatus) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, s, ParseCheckStatus, "check status")
}

// Repeat is how often a maintenance window comes back. A repeating window
// comes back a fixed number of milliseconds after its first start, so its
// local start time moves by one hour when daylight saving time changes.
type Repeat string

const (
	RepeatNone   Repeat = "none"
	RepeatDaily  Repeat = "daily"
	RepeatWeekly Repeat = "weekly"
)

// repeats are the variants in the order an unknown variant error lists them.
var repeats = []Repeat{RepeatNone, RepeatDaily, RepeatWeekly}

func ParseRepeat(value string) (Repeat, bool) { return parseVariant(value, repeats) }

func (Repeat) BodyVariants() []string { return variantNames(repeats) }

func (r *Repeat) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, r, ParseRepeat, "repeat")
}

// Millis is the time from one start to the next, or 0 for a window that does not repeat.
func (r Repeat) Millis() int64 {
	switch r {
	case RepeatDaily:
		return 86_400_000
	case RepeatWeekly:
		return 7 * 86_400_000
	}
	return 0
}

func repeatOfMillis(every int64) Repeat {
	for _, repeat := range repeats {
		if repeat.Millis() == every {
			return repeat
		}
	}
	return RepeatNone
}

type IncidentStatus string

const (
	IncidentInvestigating IncidentStatus = "investigating"
	IncidentIdentified    IncidentStatus = "identified"
	IncidentMonitoring    IncidentStatus = "monitoring"
	IncidentResolved      IncidentStatus = "resolved"
)

// incidentStatuses are the variants in the order an unknown variant error lists them.
var incidentStatuses = []IncidentStatus{IncidentInvestigating, IncidentIdentified, IncidentMonitoring, IncidentResolved}

func ParseIncidentStatus(value string) (IncidentStatus, bool) {
	return parseVariant(value, incidentStatuses)
}

func (IncidentStatus) BodyVariants() []string { return variantNames(incidentStatuses) }

func (s *IncidentStatus) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, s, ParseIncidentStatus, "incident status")
}

type IncidentImpact string

const (
	ImpactNone     IncidentImpact = "none"
	ImpactMinor    IncidentImpact = "minor"
	ImpactMajor    IncidentImpact = "major"
	ImpactCritical IncidentImpact = "critical"
)

// incidentImpacts are the variants in the order an unknown variant error lists them.
var incidentImpacts = []IncidentImpact{ImpactNone, ImpactMinor, ImpactMajor, ImpactCritical}

func ParseIncidentImpact(value string) (IncidentImpact, bool) {
	return parseVariant(value, incidentImpacts)
}

func (IncidentImpact) BodyVariants() []string { return variantNames(incidentImpacts) }

func (i *IncidentImpact) UnmarshalJSON(data []byte) error {
	return unmarshalEnum(data, i, ParseIncidentImpact, "incident impact")
}

func parseVariant[T ~string](value string, variants []T) (T, bool) {
	for _, variant := range variants {
		if string(variant) == value {
			return variant, true
		}
	}
	return "", false
}

func variantNames[T ~string](variants []T) []string {
	names := make([]string, len(variants))
	for i, variant := range variants {
		names[i] = string(variant)
	}
	return names
}

func unmarshalEnum[T ~string](data []byte, target *T, parse func(string) (T, bool), what string) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	parsed, ok := parse(text)
	if !ok {
		return fmt.Errorf("unknown %s %q", what, text)
	}
	*target = parsed
	return nil
}

// ResolvedAtAfterUpdate keeps the original resolution time of a resolved
// incident. Reopening clears it.
func ResolvedAtAfterUpdate(previous *int64, status IncidentStatus, now int64) *int64 {
	if status != IncidentResolved {
		return nil
	}
	if previous != nil {
		return previous
	}
	return &now
}

type NumCompare string

const (
	NumEq    NumCompare = "eq"
	NumNotEq NumCompare = "not_eq"
	NumGt    NumCompare = "gt"
	NumGte   NumCompare = "gte"
	NumLt    NumCompare = "lt"
	NumLte   NumCompare = "lte"
)

func (NumCompare) BodyVariants() []string {
	return variantNames([]NumCompare{NumEq, NumNotEq, NumGt, NumGte, NumLt, NumLte})
}

type StrCompare string

const (
	StrContains    StrCompare = "contains"
	StrNotContains StrCompare = "not_contains"
	StrEq          StrCompare = "eq"
	StrNotEq       StrCompare = "not_eq"
	StrEmpty       StrCompare = "empty"
	StrNotEmpty    StrCompare = "not_empty"
)

func (StrCompare) BodyVariants() []string {
	return variantNames([]StrCompare{StrContains, StrNotContains, StrEq, StrNotEq, StrEmpty, StrNotEmpty})
}

// compareNames are the names that check errors quote for each comparison.
var compareNames = map[string]string{
	"eq": "Eq", "not_eq": "NotEq", "gt": "Gt", "gte": "Gte", "lt": "Lt", "lte": "Lte",
	"contains": "Contains", "not_contains": "NotContains", "empty": "Empty", "not_empty": "NotEmpty",
}

type AssertionType string

const (
	AssertStatus  AssertionType = "status"
	AssertBody    AssertionType = "body"
	AssertHeader  AssertionType = "header"
	AssertLatency AssertionType = "latency"
	// AssertCertificate compares the whole days until the TLS certificate of
	// an https target expires.
	AssertCertificate AssertionType = "certificate"
)

// Assertion is a response assertion. Status, latency and certificate compare Number with
// a NumCompare. Body and header compare Text with a StrCompare.
type Assertion struct {
	Type    AssertionType
	Key     string
	Compare string
	Number  int64
	Text    string
}

// BodyTag describes Assertion to app.DecodeJSON: an object whose "type" field
// names the assertion type, with the fields of that type beside it.
func (Assertion) BodyTag() (string, []app.TaggedVariant) {
	type number struct {
		Compare NumCompare `json:"compare"`
		Target  int64      `json:"target"`
	}
	type text struct {
		Compare StrCompare `json:"compare"`
		Target  string     `json:"target"`
	}
	type header struct {
		Key     string     `json:"key"`
		Compare StrCompare `json:"compare"`
		Target  string     `json:"target"`
	}
	return "type", []app.TaggedVariant{
		{Name: "status", Fields: number{}},
		{Name: "body", Fields: text{}},
		{Name: "header", Fields: header{}},
		{Name: "latency", Fields: number{}},
		{Name: "certificate", Fields: number{}},
	}
}

func (a Assertion) isNumber() bool {
	return a.Type == AssertStatus || a.Type == AssertLatency || a.Type == AssertCertificate
}

func (a Assertion) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	text := func(value string) {
		encoded, _ := app.MarshalJSON(value)
		out.Write(encoded)
	}
	out.WriteString(`{"type":`)
	text(string(a.Type))
	if a.Type == AssertHeader {
		out.WriteString(`,"key":`)
		text(a.Key)
	}
	out.WriteString(`,"compare":`)
	text(a.Compare)
	out.WriteString(`,"target":`)
	if a.isNumber() {
		out.WriteString(strconv.FormatInt(a.Number, 10))
	} else {
		text(a.Text)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func (a *Assertion) UnmarshalJSON(data []byte) error {
	var raw struct {
		Type    *string          `json:"type"`
		Key     *string          `json:"key"`
		Compare *string          `json:"compare"`
		Target  *json.RawMessage `json:"target"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.Type == nil {
		return errors.New("missing field `type`")
	}
	if raw.Compare == nil {
		return errors.New("missing field `compare`")
	}
	if raw.Target == nil {
		return errors.New("missing field `target`")
	}
	out := Assertion{Type: AssertionType(*raw.Type), Compare: *raw.Compare}
	switch out.Type {
	case AssertStatus, AssertLatency, AssertCertificate:
		switch NumCompare(out.Compare) {
		case NumEq, NumNotEq, NumGt, NumGte, NumLt, NumLte:
		default:
			return fmt.Errorf("unknown variant `%s`", out.Compare)
		}
		number, err := strconv.ParseInt(string(*raw.Target), 10, 64)
		if err != nil {
			return errors.New("invalid type: expected i64")
		}
		out.Number = number
	case AssertBody, AssertHeader:
		switch StrCompare(out.Compare) {
		case StrContains, StrNotContains, StrEq, StrNotEq, StrEmpty, StrNotEmpty:
		default:
			return fmt.Errorf("unknown variant `%s`", out.Compare)
		}
		if err := json.Unmarshal(*raw.Target, &out.Text); err != nil || bytes.Equal(*raw.Target, []byte("null")) {
			return errors.New("invalid type: expected a string")
		}
		if out.Type == AssertHeader {
			if raw.Key == nil {
				return errors.New("missing field `key`")
			}
			out.Key = *raw.Key
		}
	default:
		return fmt.Errorf("unknown variant `%s`", *raw.Type)
	}
	*a = out
	return nil
}

type Header struct {
	Name  string
	Value string
}

// Probe is what the checker observed. A transport failure sets
// TransportError and leaves the status code empty.
type Probe struct {
	StatusCode     *int64
	Headers        []Header
	Body           string
	LatencyMs      int64
	TransportError *string
	// CertificateDays are the whole days until the TLS certificate of the
	// response expires, nil without TLS.
	CertificateDays *int64
}

// Rules are what a monitor contributes to a judgement.
type Rules struct {
	JobType         JobType
	ExpectedStatus  *int64
	DegradedAfterMs *int64
	Assertions      []Assertion
}

type Judgement struct {
	Status CheckStatus
	Error  *string
}

func Judge(rules *Rules, probe *Probe) Judgement {
	if probe.TransportError != nil {
		message := *probe.TransportError
		return Judgement{Status: CheckFailure, Error: &message}
	}
	var failures []string
	if rules.JobType == JobHTTP {
		expected, actual := rules.ExpectedStatus, probe.StatusCode
		switch {
		case expected != nil && actual != nil:
			if *actual != *expected {
				failures = append(failures, fmt.Sprintf("expected HTTP %d, got %d", *expected, *actual))
			}
		case expected != nil:
			failures = append(failures, fmt.Sprintf("expected HTTP %d, got no status", *expected))
		case actual != nil:
			if *actual < 200 || *actual >= 300 {
				failures = append(failures, fmt.Sprintf("HTTP %d is outside the 2xx range", *actual))
			}
		default:
			failures = append(failures, "HTTP check returned no status")
		}
	}
	for _, assertion := range rules.Assertions {
		if message, failed := evaluate(assertion, probe); failed {
			failures = append(failures, message)
		}
	}
	if len(failures) > 0 {
		message := strings.Join(failures, "; ")
		return Judgement{Status: CheckFailure, Error: &message}
	}
	if limit := rules.DegradedAfterMs; limit != nil && probe.LatencyMs > *limit {
		message := fmt.Sprintf("latency %dms is above the degraded threshold of %dms", probe.LatencyMs, *limit)
		return Judgement{Status: CheckDegraded, Error: &message}
	}
	return Judgement{Status: CheckSuccess}
}

func evaluate(assertion Assertion, probe *Probe) (string, bool) {
	switch assertion.Type {
	case AssertStatus:
		var actual int64
		if probe.StatusCode != nil {
			actual = *probe.StatusCode
		}
		reason, failed := compareNumber(actual, NumCompare(assertion.Compare), assertion.Number)
		return "status " + reason, failed
	case AssertBody:
		reason, failed := compareString(probe.Body, StrCompare(assertion.Compare), assertion.Text)
		return "body " + reason, failed
	case AssertHeader:
		var values []string
		for _, header := range probe.Headers {
			if strings.EqualFold(header.Name, assertion.Key) {
				values = append(values, header.Value)
			}
		}
		reason, failed := compareString(strings.Join(values, ", "), StrCompare(assertion.Compare), assertion.Text)
		return "header " + assertion.Key + " " + reason, failed
	case AssertCertificate:
		if probe.CertificateDays == nil {
			return "certificate missing, the response did not use TLS", true
		}
		reason, failed := compareNumber(*probe.CertificateDays, NumCompare(assertion.Compare), assertion.Number)
		return "certificate days left " + reason, failed
	default:
		reason, failed := compareNumber(probe.LatencyMs, NumCompare(assertion.Compare), assertion.Number)
		return "latency " + reason, failed
	}
}

func compareNumber(actual int64, compare NumCompare, target int64) (string, bool) {
	var ok bool
	switch compare {
	case NumEq:
		ok = actual == target
	case NumNotEq:
		ok = actual != target
	case NumGt:
		ok = actual > target
	case NumGte:
		ok = actual >= target
	case NumLt:
		ok = actual < target
	case NumLte:
		ok = actual <= target
	}
	if ok {
		return "", false
	}
	return fmt.Sprintf("expected %d %s %d", actual, compareNames[string(compare)], target), true
}

func compareString(actual string, compare StrCompare, target string) (string, bool) {
	var ok bool
	switch compare {
	case StrContains:
		ok = strings.Contains(actual, target)
	case StrNotContains:
		ok = !strings.Contains(actual, target)
	case StrEq:
		ok = actual == target
	case StrNotEq:
		ok = actual != target
	case StrEmpty:
		ok = actual == ""
	case StrNotEmpty:
		ok = actual != ""
	}
	if ok {
		return "", false
	}
	return fmt.Sprintf("failed %s comparison", compareNames[string(compare)]), true
}

type HeaderPair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type MonitorInput struct {
	Name             string
	Description      string
	JobType          JobType
	URL              string
	Method           string
	Headers          []HeaderPair
	Body             string
	TimeoutMs        int64
	IntervalSeconds  int64
	DegradedAfterMs  *int64
	ExpectedStatus   *int64
	Assertions       []Assertion
	FollowRedirects  bool
	FailureThreshold int32
	Active           bool
	// Heartbeat monitors only.
	Slug              string
	Environment       string
	GraceSeconds      int64
	MaxRuntimeSeconds int64
	Crontab           string
	Timezone          string
}

// ValidateMonitor returns the field errors, nil when the input is valid.
func ValidateMonitor(input *MonitorInput) map[string]string {
	fields := map[string]string{}
	name := strings.TrimSpace(input.Name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		fields["name"] = "Use 1 to 120 characters."
	}
	if utf8.RuneCountInString(input.Description) > 2_000 {
		fields["description"] = "Keep the description under 2000 characters."
	}
	if input.JobType != JobHeartbeat && (input.TimeoutMs < 1_000 || input.TimeoutMs > 120_000) {
		fields["timeout_ms"] = "Timeout must be between 1 and 120 seconds."
	}
	if input.JobType != JobHeartbeat && (input.IntervalSeconds < 15 || input.IntervalSeconds > 86_400) {
		fields["interval_seconds"] = "Interval must be between 15 seconds and 24 hours."
	}
	if input.FailureThreshold < 1 || input.FailureThreshold > 20 {
		fields["failure_threshold"] = "Failure threshold must be between 1 and 20."
	}
	switch input.JobType {
	case JobHeartbeat:
		validateSchedule(input, fields)
		if ValidateSlug(input.Slug) != nil {
			fields["slug"] = "Use 1 to 64 lowercase letters, numbers, and single hyphens."
		}
		if !validEnvironment(input.Environment) {
			fields["environment"] = "Use 1 to 64 characters without spaces or slashes."
		}
	case JobHTTP:
		if !(strings.HasPrefix(input.URL, "http://") || strings.HasPrefix(input.URL, "https://")) ||
			utf8.RuneCountInString(input.URL) > 2_048 {
			fields["url"] = "Enter an http or https URL, up to 2048 characters."
		}
		switch input.Method {
		case "GET", "POST", "HEAD", "PUT", "PATCH", "DELETE", "OPTIONS":
		default:
			fields["method"] = "Unsupported HTTP method."
		}
	case JobTCP:
		if _, _, ok := ParseTCPTarget(input.URL); !ok {
			fields["url"] = "Enter a TCP target as host:port, for example db.internal:5432."
		}
	}
	if status := input.ExpectedStatus; status != nil && (*status < 100 || *status > 599) {
		fields["expected_status"] = "Expected status must be an HTTP status code."
	}
	if limit := input.DegradedAfterMs; limit != nil && (*limit < 1 || *limit > 120_000) {
		fields["degraded_after_ms"] = "Degraded latency must be between 1ms and 120 seconds."
	}
	if len(input.Assertions) > 20 {
		fields["assertions"] = "A monitor can have at most 20 assertions."
	}
	for _, assertion := range input.Assertions {
		if assertion.Type == AssertCertificate && !(input.JobType == JobHTTP && strings.HasPrefix(input.URL, "https://")) {
			fields["assertions"] = "A certificate assertion needs an https URL."
		}
	}
	if len(input.Headers) > 40 {
		fields["headers"] = "A monitor can send at most 40 headers."
	}
	for _, header := range input.Headers {
		if strings.TrimSpace(header.Name) == "" || strings.ContainsAny(header.Name, "\r\n:") ||
			strings.ContainsAny(header.Value, "\r\n") {
			fields["headers"] = "Header names and values cannot contain new lines."
			break
		}
	}
	if len(input.Body) > 65_536 {
		fields["body"] = "Request body must be at most 64 KiB."
	}
	if len(fields) == 0 {
		return nil
	}
	return fields
}

// validateSchedule checks when a heartbeat monitor expects its pings.
func validateSchedule(input *MonitorInput, fields map[string]string) {
	if input.IntervalSeconds < 15 || input.IntervalSeconds > 31*86_400 {
		fields["interval_seconds"] = "Interval must be between 15 seconds and 31 days."
	}
	if input.GraceSeconds < 0 || input.GraceSeconds > 86_400 {
		fields["grace_seconds"] = "Grace period must be between 0 seconds and 24 hours."
	}
	if input.MaxRuntimeSeconds < 60 || input.MaxRuntimeSeconds > 604_800 {
		fields["max_runtime_seconds"] = "Maximum run time must be between 1 minute and 7 days."
	}
	if _, err := loadTimezone(input.Timezone); err != nil {
		fields["timezone"] = "Enter a time zone name, for example UTC or Europe/Berlin."
	} else if input.Crontab != "" {
		if _, err := nextCron(input.Crontab, input.Timezone, time.Now()); err != nil {
			fields["crontab"] = "Enter a crontab with 5 fields that matches at least one date, for example 0 3 * * *."
		}
	}
}

func validEnvironment(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 64 &&
		!strings.ContainsFunc(name, func(r rune) bool { return r == '/' || unicode.IsSpace(r) || unicode.IsControl(r) })
}

// ParseTCPTarget reads `host:port` with a numeric port. IPv6 targets use `[addr]:port`.
func ParseTCPTarget(value string) (host string, port uint16, ok bool) {
	value = strings.TrimSpace(value)
	for strings.HasPrefix(value, "tcp://") {
		value = strings.TrimPrefix(value, "tcp://")
	}
	var portText string
	if rest, bracketed := strings.CutPrefix(value, "["); bracketed {
		host, portText, ok = strings.Cut(rest, "]:")
		if !ok || host == "" {
			return "", 0, false
		}
	} else {
		split := strings.LastIndexByte(value, ':')
		if split < 0 {
			return "", 0, false
		}
		host, portText = value[:split], value[split+1:]
		if host == "" || strings.Contains(host, ":") {
			return "", 0, false
		}
	}
	parsed, ok := parseU16(portText)
	if !ok || parsed == 0 {
		return "", 0, false
	}
	return host, parsed, true
}

// parseU16 accepts digits with an optional leading `+`, up to 65535.
func parseU16(text string) (uint16, bool) {
	text = strings.TrimPrefix(text, "+")
	if text == "" {
		return 0, false
	}
	for _, c := range []byte(text) {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	parsed, err := strconv.ParseUint(text, 10, 16)
	return uint16(parsed), err == nil
}

type Transition struct {
	State               MonitorState
	ConsecutiveFailures int32
	OpenIncident        bool
	ResolveIncident     bool
}

// ApplyOutcome advances a monitor after one check.
//
// Failures do not move the monitor to down until `threshold` consecutive
// failures. A success or a degraded (slow but reachable) result clears the
// counter. Only an automatic incident opened for a down monitor is a candidate
// to resolve, and only the server decides whether one exists.
func ApplyOutcome(previous MonitorState, consecutiveFailures, threshold int32, outcome CheckStatus) Transition {
	threshold = max(threshold, 1)
	switch outcome {
	case CheckMaintenance:
		return Transition{State: previous, ConsecutiveFailures: consecutiveFailures}
	case CheckSuccess:
		return Transition{State: StateUp, ResolveIncident: previous == StateDown}
	case CheckDegraded:
		return Transition{State: StateDegraded, ResolveIncident: previous == StateDown}
	default:
		failures := consecutiveFailures
		if failures < 1<<31-1 {
			failures++
		}
		if failures >= threshold {
			return Transition{State: StateDown, ConsecutiveFailures: failures, OpenIncident: previous != StateDown}
		}
		return Transition{State: previous, ConsecutiveFailures: failures}
	}
}

type Banner string

const (
	BannerOperational   Banner = "operational"
	BannerDegraded      Banner = "degraded"
	BannerPartialOutage Banner = "partial_outage"
	BannerMajorOutage   Banner = "major_outage"
)

// BannerOf is the single banner on a public status page, from the worst signal.
func BannerOf(states []MonitorState, openImpacts []IncidentImpact) Banner {
	level := 0
	downs := 0
	for _, state := range states {
		if state == StateDown {
			downs++
		}
	}
	if downs > 0 && downs == len(states) {
		level = 3
	} else if downs > 0 {
		level = 2
	}
	for _, state := range states {
		if state == StateDegraded {
			level = max(level, 1)
		}
	}
	for _, impact := range openImpacts {
		switch impact {
		case ImpactCritical:
			level = max(level, 3)
		case ImpactMajor:
			level = max(level, 2)
		case ImpactMinor:
			level = max(level, 1)
		}
	}
	switch level {
	case 3:
		return BannerMajorOutage
	case 2:
		return BannerPartialOutage
	case 1:
		return BannerDegraded
	}
	return BannerOperational
}

var ErrSlug = errors.New("use 1 to 64 lowercase letters, numbers, and single hyphens")

func ValidateSlug(slug string) error {
	if slug == "" || len(slug) > 64 {
		return ErrSlug
	}
	previousHyphen := false
	for index := 0; index < len(slug); index++ {
		c := slug[index]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-'
		if !ok || (c == '-' && (index == 0 || index+1 == len(slug) || previousHyphen)) {
			return ErrSlug
		}
		previousHyphen = c == '-'
	}
	return nil
}

// DailyCount is one UTC day's counters for a monitor. Maintenance is excluded
// from the uptime ratio: a window with only maintenance samples has no ratio.
type DailyCount struct {
	Day          int64
	Success      int64
	Degraded     int64
	Failure      int64
	Maintenance  int64
	LatencySum   int64
	LatencyCount int64
}

type DayStatus string

const (
	DayUp          DayStatus = "up"
	DayDegraded    DayStatus = "degraded"
	DayPartial     DayStatus = "partial"
	DayDown        DayStatus = "down"
	DayMaintenance DayStatus = "maintenance"
	DayEmpty       DayStatus = "empty"
)

type DayBucket struct {
	Day          int64
	Status       DayStatus
	UptimeRatio  *float64
	Total        int64
	AvgLatencyMs *int64
}

type WindowStats struct {
	UptimeRatio  *float64
	AvgLatencyMs *int64
	Days         []DayBucket
}

// Summarize marks today down only while the monitor is down now: earlier
// failures today count as a partial outage once it recovers.
func Summarize(stats []DailyCount, today, windowDays int64, downNow bool) WindowStats {
	windowDays = max(windowDays, 1)
	start := today - (windowDays - 1)
	merged := map[int64]DailyCount{}
	for _, stat := range stats {
		if stat.Day < start || stat.Day > today {
			continue
		}
		sum := merged[stat.Day]
		sum.Day = stat.Day
		sum.Success += stat.Success
		sum.Degraded += stat.Degraded
		sum.Failure += stat.Failure
		sum.Maintenance += stat.Maintenance
		sum.LatencySum += stat.LatencySum
		sum.LatencyCount += stat.LatencyCount
		merged[stat.Day] = sum
	}
	var total DailyCount
	days := make([]DayBucket, 0, windowDays)
	for day := start; day <= today; day++ {
		count := merged[day]
		count.Day = day
		total.Success += count.Success
		total.Degraded += count.Degraded
		total.Failure += count.Failure
		total.LatencySum += count.LatencySum
		total.LatencyCount += count.LatencyCount
		fullyDown := count.Success+count.Degraded == 0
		if day == today {
			fullyDown = downNow
		}
		days = append(days, bucket(count, fullyDown))
	}
	return WindowStats{
		UptimeRatio:  ratio(total.Success, total.Degraded, total.Failure),
		AvgLatencyMs: average(total.LatencySum, total.LatencyCount),
		Days:         days,
	}
}

func bucket(count DailyCount, fullyDown bool) DayBucket {
	status := DayEmpty
	switch {
	case count.Failure > 0 && fullyDown:
		status = DayDown
	case count.Failure > 0:
		status = DayPartial
	case count.Degraded > 0:
		status = DayDegraded
	case count.Success > 0:
		status = DayUp
	case count.Maintenance > 0:
		status = DayMaintenance
	}
	return DayBucket{
		Day:          count.Day,
		Status:       status,
		UptimeRatio:  ratio(count.Success, count.Degraded, count.Failure),
		Total:        count.Success + count.Degraded + count.Failure + count.Maintenance,
		AvgLatencyMs: average(count.LatencySum, count.LatencyCount),
	}
}

func ratio(success, degraded, failure int64) *float64 {
	counted := success + degraded + failure
	if counted == 0 {
		return nil
	}
	value := float64(success+degraded) / float64(counted)
	return &value
}

func average(sum, count int64) *int64 {
	if count <= 0 {
		return nil
	}
	value := sum / count
	return &value
}

// SignBody is the lowercase hex HMAC-SHA256 of the raw body. Webhooks send it
// as `X-Owlee-Signature: sha256=<hex>`.
func SignBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

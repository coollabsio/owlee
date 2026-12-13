package insights

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// Feature flags of a site, evaluated as PostHog's flags service evaluates
// them, so an SDK gets the same answer from Owlee and from PostHog. See
// docs/specs/2026-12-05-posthog-flags-design.md.

// flagRules is what a flag decides with. The API body, the rules column, the
// evaluator and the definitions for local evaluation all read this one type.
type flagRules struct {
	Conditions []flagCondition `json:"conditions"`
	// None, or 2–20 whose percentages sum to 100.
	Variants []flagVariant `json:"variants,omitempty"`
	// Keyed by "true" for a flag without variants, else by variant key.
	// Each value is compact JSON.
	Payloads map[string]json.RawMessage `json:"payloads,omitempty"`
}

type flagCondition struct {
	Properties []flagProperty `json:"properties,omitempty"`
	// Nil is 100.
	RolloutPercentage *float64 `json:"rollout_percentage"`
	// A variant key that a match always gets.
	Variant *string `json:"variant"`
}

type flagProperty struct {
	Key      string       `json:"key"`
	Operator flagOperator `json:"operator"`
	// Absent for is_set and is_not_set.
	Value json.RawMessage `json:"value,omitempty"`
	// filter is Value parsed, set by validate and compile.
	filter filter
}

type flagVariant struct {
	Key               string  `json:"key"`
	RolloutPercentage float64 `json:"rollout_percentage"`
}

// flagOperator is a PostHog property operator.
type flagOperator string

// operand is what an operator compares a property with.
type operand int

const (
	operandNone    operand = iota // no value
	operandValues                 // a scalar or a list of scalars
	operandText                   // one scalar, as text
	operandPattern                // an RE2 regular expression
	operandNumber                 // a number or a numeric string
)

// filter is the parsed value of a property condition.
type filter struct {
	texts   []string
	number  float64
	pattern *regexp.Regexp
}

type operatorDef struct {
	operand operand
	// matches is for a present property, as text.
	matches func(f filter, property string) bool
}

func numberIs(compare func(property, value float64) bool) func(filter, string) bool {
	return func(f filter, property string) bool {
		number, ok := numeric(property)
		return ok && compare(number, f.number)
	}
}

func containsFold(property, value string) bool {
	return strings.Contains(strings.ToLower(property), strings.ToLower(value))
}

func anyFold(f filter, property string) bool {
	return slices.ContainsFunc(f.texts, func(text string) bool { return strings.EqualFold(text, property) })
}

// flagOperators is every operator a condition can use. A missing property
// matches only is_not_set (D5).
var flagOperators = map[flagOperator]operatorDef{
	"exact":         {operandValues, anyFold},
	"is_not":        {operandValues, func(f filter, p string) bool { return !anyFold(f, p) }},
	"icontains":     {operandText, func(f filter, p string) bool { return containsFold(p, f.texts[0]) }},
	"not_icontains": {operandText, func(f filter, p string) bool { return !containsFold(p, f.texts[0]) }},
	"regex":         {operandPattern, func(f filter, p string) bool { return f.pattern.MatchString(p) }},
	"not_regex":     {operandPattern, func(f filter, p string) bool { return !f.pattern.MatchString(p) }},
	"gt":            {operandNumber, numberIs(func(p, v float64) bool { return p > v })},
	"gte":           {operandNumber, numberIs(func(p, v float64) bool { return p >= v })},
	"lt":            {operandNumber, numberIs(func(p, v float64) bool { return p < v })},
	"lte":           {operandNumber, numberIs(func(p, v float64) bool { return p <= v })},
	"is_set":        {operandNone, func(filter, string) bool { return true }},
	"is_not_set":    {operandNone, func(filter, string) bool { return false }},
}

// flagOperatorNames is the order an unknown operator error lists them in.
var flagOperatorNames = []string{
	"exact", "is_not", "icontains", "not_icontains", "regex", "not_regex", "gt", "gte", "lt", "lte", "is_set", "is_not_set",
}

func (flagOperator) BodyVariants() []string { return flagOperatorNames }

// parseFilter reads the value of a condition for its operator, or says what
// is wrong with it.
func parseFilter(operator flagOperator, raw json.RawMessage) (filter, string) {
	def, ok := flagOperators[operator]
	if !ok {
		return filter{}, "Unknown operator."
	}
	var value any
	if len(raw) > 0 {
		decoded, err := decodeValue(raw)
		if err != nil {
			return filter{}, "Use a valid JSON value."
		}
		value = decoded
	}
	if def.operand == operandNone {
		if value != nil {
			return filter{}, "Leave out the value for is_set and is_not_set."
		}
		return filter{}, ""
	}
	var values []any
	switch value := value.(type) {
	case nil:
		return filter{}, "A value is required for this operator."
	case []any:
		if def.operand != operandValues {
			return filter{}, "Use one value, not a list, for this operator."
		}
		if len(value) == 0 || len(value) > 100 {
			return filter{}, "Use a list of 1 to 100 values."
		}
		values = value
	default:
		values = []any{value}
	}
	var f filter
	for _, item := range values {
		text, ok := scalarText(item)
		if !ok {
			return filter{}, "Use a string, number or boolean."
		}
		if utf8.RuneCountInString(text) > 1000 {
			return filter{}, "A value can have at most 1000 characters."
		}
		f.texts = append(f.texts, text)
	}
	switch def.operand {
	case operandPattern:
		pattern, err := regexp.Compile(f.texts[0])
		if err != nil {
			return filter{}, "Use an RE2 regular expression, without look-around or back-references."
		}
		f.pattern = pattern
	case operandNumber:
		number, ok := numeric(f.texts[0])
		if !ok {
			return filter{}, "Use a number."
		}
		f.number = number
	}
	return f, ""
}

// scalarText is a string, number or boolean as the text PostHog compares.
func scalarText(value any) (string, bool) {
	switch value := value.(type) {
	case string:
		return value, true
	case json.Number:
		return string(value), true
	case bool:
		return strconv.FormatBool(value), true
	}
	return "", false
}

// propertyText is a request's property value as text. Null is a missing value.
func propertyText(value any) (string, bool) {
	if value == nil {
		return "", false
	}
	if text, ok := scalarText(value); ok {
		return text, true
	}
	return jsonString(value), true
}

func numeric(text string) (float64, bool) {
	number, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	return number, err == nil && !math.IsNaN(number) && !math.IsInf(number, 0)
}

// flagHash is PostHog's bucket of a distinct id in [0, 1]: SHA-1 of
// `<key>.<distinct_id><salt>`, its first 15 hex digits over 0xfffffffffffffff (D4).
func flagHash(key, distinctID, salt string) float64 {
	sum := sha1.Sum([]byte(key + "." + distinctID + salt))
	value := binary.BigEndian.Uint64(sum[:8]) >> 4
	return float64(value) / float64(0xfffffffffffffff)
}

// flagReason is why a flag has its value, as PostHog names it.
type flagReason string

const (
	reasonConditionMatch flagReason = "condition_match"
	reasonOutOfRollout   flagReason = "out_of_rollout_bound"
	reasonNoCondition    flagReason = "no_condition_match"
)

// flagMatch is a flag's value for one distinct id.
type flagMatch struct {
	enabled bool
	// The variant of an enabled flag with variants.
	variant *string
	reason  flagReason
	// The index in Conditions of the condition the reason is about.
	condition *int
}

// evaluate is the flag's value for a distinct id and the request's person
// properties. Conditions with a variant go first, as in PostHog.
func (rules flagRules) evaluate(key, distinctID string, properties map[string]any) flagMatch {
	order := make([]int, len(rules.Conditions))
	for index := range order {
		order[index] = index
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return int(bit(rules.Conditions[a].Variant == nil) - bit(rules.Conditions[b].Variant == nil))
	})
	var outOfRollout *int
	for _, index := range order {
		condition := rules.Conditions[index]
		if !condition.matches(properties) {
			continue
		}
		if condition.RolloutPercentage != nil && flagHash(key, distinctID, "") > *condition.RolloutPercentage/100 {
			if outOfRollout == nil {
				outOfRollout = &index
			}
			continue
		}
		variant := condition.Variant
		if variant == nil {
			variant = rules.variantFor(key, distinctID)
		}
		return flagMatch{enabled: true, variant: variant, reason: reasonConditionMatch, condition: &index}
	}
	if outOfRollout != nil {
		return flagMatch{reason: reasonOutOfRollout, condition: outOfRollout}
	}
	return flagMatch{reason: reasonNoCondition}
}

func (condition flagCondition) matches(properties map[string]any) bool {
	for _, property := range condition.Properties {
		text, present := propertyText(properties[property.Key])
		if !present {
			if property.Operator != "is_not_set" {
				return false
			}
			continue
		}
		if !flagOperators[property.Operator].matches(property.filter, text) {
			return false
		}
	}
	return true
}

// variantFor is the variant whose cumulative range holds the variant hash,
// or nil for a flag without variants.
func (rules flagRules) variantFor(key, distinctID string) *string {
	hash := flagHash(key, distinctID, "variant")
	low := 0.0
	for _, variant := range rules.Variants {
		high := low + variant.RolloutPercentage/100
		if hash >= low && hash < high {
			return &variant.Key
		}
		low = high
	}
	return nil
}

// payloadFor is the payload of a match, as the JSON text SDKs parse.
func (rules flagRules) payloadFor(match flagMatch) *string {
	if !match.enabled {
		return nil
	}
	key := "true"
	if match.variant != nil {
		key = *match.variant
	}
	payload, ok := rules.Payloads[key]
	if !ok {
		return nil
	}
	text := string(payload)
	return &text
}

// Validation.

const (
	flagMaxConditions  = 20
	flagMaxProperties  = 20
	flagMaxVariants    = 20
	flagMaxPayload     = 10 * 1024
	flagMaxKey         = 200
	flagMaxDescription = 1000
)

type flagBody struct {
	_           struct{} `body:"FlagBody"`
	Key         string   `json:"key"`
	Description string   `json:"description,omitempty"`
	Active      bool     `json:"active"`
	flagRules
}

func validFlagKey(key string) bool {
	if key == "" || len(key) > flagMaxKey {
		return false
	}
	for _, c := range key {
		if !isASCIIAlphanumeric(c) && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// validate checks a body and returns its rules in the stored form: payloads
// compact, and no value on is_set and is_not_set.
func (body flagBody) validate() (flagRules, error) {
	if !validFlagKey(body.Key) {
		return flagRules{}, app.Field("key", "Use 1 to 200 characters of A-Z, a-z, 0-9, _ and -.")
	}
	if utf8.RuneCountInString(body.Description) > flagMaxDescription {
		return flagRules{}, app.Field("description", "Use at most 1000 characters.")
	}
	rules := flagRules{Variants: body.Variants, Payloads: map[string]json.RawMessage{}}
	if len(body.Variants) == 1 || len(body.Variants) > flagMaxVariants {
		return flagRules{}, app.Field("variants", "Use no variants, or 2 to 20.")
	}
	sum := 0.0
	for index, variant := range body.Variants {
		field := fmt.Sprintf("variants[%d]", index)
		if !validFlagKey(variant.Key) {
			return flagRules{}, app.Field(field+".key", "Use 1 to 200 characters of A-Z, a-z, 0-9, _ and -.")
		}
		if slices.ContainsFunc(body.Variants[:index], func(other flagVariant) bool { return other.Key == variant.Key }) {
			return flagRules{}, app.Field(field+".key", "Each variant needs its own key.")
		}
		if !percentage(variant.RolloutPercentage) {
			return flagRules{}, app.Field(field+".rollout_percentage", "Use a percentage from 0 to 100.")
		}
		sum += variant.RolloutPercentage
	}
	if len(body.Variants) > 0 && math.Abs(sum-100) > 1e-9 {
		return flagRules{}, app.Field("variants", "The variant percentages must sum to 100.")
	}
	if len(body.Conditions) == 0 || len(body.Conditions) > flagMaxConditions {
		return flagRules{}, app.Field("conditions", "Use 1 to 20 conditions.")
	}
	for index, condition := range body.Conditions {
		field := fmt.Sprintf("conditions[%d]", index)
		if condition.RolloutPercentage != nil && !percentage(*condition.RolloutPercentage) {
			return flagRules{}, app.Field(field+".rollout_percentage", "Use a percentage from 0 to 100, or null for 100.")
		}
		if condition.Variant != nil && !rules.hasVariant(*condition.Variant) {
			return flagRules{}, app.Field(field+".variant", "Name one of the flag's variants, or null.")
		}
		if len(condition.Properties) > flagMaxProperties {
			return flagRules{}, app.Field(field+".properties", "Use at most 20 properties.")
		}
		stored := flagCondition{RolloutPercentage: condition.RolloutPercentage, Variant: condition.Variant}
		for at, property := range condition.Properties {
			field := fmt.Sprintf("%s.properties[%d]", field, at)
			if property.Key == "" || utf8.RuneCountInString(property.Key) > 400 {
				return flagRules{}, app.Field(field+".key", "Use 1 to 400 characters.")
			}
			f, problem := parseFilter(property.Operator, property.Value)
			if problem != "" {
				return flagRules{}, app.Field(field+".value", problem)
			}
			property.filter = f
			if flagOperators[property.Operator].operand == operandNone {
				property.Value = nil
			}
			stored.Properties = append(stored.Properties, property)
		}
		rules.Conditions = append(rules.Conditions, stored)
	}
	for _, key := range slices.Sorted(maps.Keys(body.Payloads)) {
		field := "payloads." + key
		if (len(body.Variants) == 0 && key != "true") || (len(body.Variants) > 0 && !rules.hasVariant(key)) {
			return flagRules{}, app.Field(field, "Key a payload by true for a flag without variants, else by a variant key.")
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, body.Payloads[key]); err != nil || compact.String() == "null" {
			return flagRules{}, app.Field(field, "Use a JSON value other than null.")
		}
		if compact.Len() > flagMaxPayload {
			return flagRules{}, app.Field(field, "A payload can have at most 10 KiB of JSON.")
		}
		rules.Payloads[key] = compact.Bytes()
	}
	return rules, nil
}

// compile parses the value of every property, so evaluate compares without
// parsing. Rules read from the database are valid, so a problem is a bug.
func (rules *flagRules) compile() error {
	for _, condition := range rules.Conditions {
		for index := range condition.Properties {
			property := &condition.Properties[index]
			f, problem := parseFilter(property.Operator, property.Value)
			if problem != "" {
				return fmt.Errorf("property %s: %s", property.Key, problem)
			}
			property.filter = f
		}
	}
	return nil
}

// flagCacheSize bounds compiledFlags. Past it the cache starts again empty.
const flagCacheSize = 4096

// compiledFlags keeps the compiled rules of each flag version, so /flags does
// not compile a regular expression on each request. An update increases the
// version, so a cached entry never goes stale.
type compiledFlags struct {
	mu    sync.Mutex
	rules map[flagVersion]flagRules
}

type flagVersion struct {
	id      string
	version int64
}

func compiledFlagsOf(a *app.App) *compiledFlags {
	return app.State(a, func(*app.App) *compiledFlags { return &compiledFlags{rules: map[flagVersion]flagRules{}} })
}

func (c *compiledFlags) of(f flag) (flagRules, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := flagVersion{f.id, f.version}
	if rules, ok := c.rules[key]; ok {
		return rules, nil
	}
	rules := f.rules
	if err := rules.compile(); err != nil {
		return flagRules{}, fmt.Errorf("flag %s: %w", f.id, err)
	}
	if len(c.rules) >= flagCacheSize {
		clear(c.rules)
	}
	c.rules[key] = rules
	return rules, nil
}

func percentage(value float64) bool { return value >= 0 && value <= 100 }

func (rules flagRules) hasVariant(key string) bool {
	return slices.ContainsFunc(rules.Variants, func(variant flagVariant) bool { return variant.Key == key })
}

// Storage.

type flag struct {
	id, siteID, key, description string
	active                       bool
	rules                        flagRules
	version, createdAt           int64
	updatedAt                    int64
}

const flagColumns = "id, site_id, key, description, active, rules, version, created_at, updated_at"

// loadFlags is the flags of a site by key, only the active ones when activeOnly.
func loadFlags(ctx context.Context, db platform.Querier, siteID string, activeOnly bool) ([]flag, error) {
	query := "SELECT " + flagColumns + " FROM insight_flags WHERE site_id = $1"
	if activeOnly {
		query += " AND active = 1"
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY key", siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	flags := []flag{}
	for rows.Next() {
		var f flag
		var active int64
		var rules string
		if err := rows.Scan(&f.id, &f.siteID, &f.key, &f.description, &active, &rules, &f.version, &f.createdAt, &f.updatedAt); err != nil {
			return nil, err
		}
		f.active = platform.Flag(active)
		if err := json.Unmarshal([]byte(rules), &f.rules); err != nil {
			return nil, fmt.Errorf("flag %s: rules: %w", f.id, err)
		}
		flags = append(flags, f)
	}
	return flags, rows.Err()
}

// flagsByKey is all the flags of a site, by key.
func flagsByKey(ctx context.Context, db platform.Querier, siteID string) (map[string]flag, error) {
	list, err := loadFlags(ctx, db, siteID, false)
	if err != nil {
		return nil, err
	}
	flags := make(map[string]flag, len(list))
	for _, f := range list {
		flags[f.key] = f
	}
	return flags, nil
}

// flagUsage is the $feature_flag_called counts of a flag within analytics retention.
type flagUsage struct {
	lastCalledAt *int64
	calls        []flagCalls
}

type flagCalls struct {
	Value string `json:"value"`
	Count int64  `json:"count"`
}

func (s *service) loadUsage(ctx context.Context, siteID string) (map[string]*flagUsage, error) {
	since := day(nowSecs() - s.a.Config.Ingest.AnalyticsRetentionDays*86_400)
	rows, err := s.a.DB.QueryContext(ctx,
		"SELECT c.flag_id, c.value, CAST(SUM(c.calls) AS BIGINT), MAX(c.last_at) FROM insight_flag_calls c "+
			"JOIN insight_flags f ON f.id = c.flag_id WHERE f.site_id = $1 AND c.day >= $2 "+
			"GROUP BY c.flag_id, c.value ORDER BY 3 DESC, c.value", siteID, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	usage := map[string]*flagUsage{}
	for rows.Next() {
		var flagID string
		var calls flagCalls
		var last int64
		if err := rows.Scan(&flagID, &calls.Value, &calls.Count, &last); err != nil {
			return nil, err
		}
		entry := usage[flagID]
		if entry == nil {
			entry = &flagUsage{}
			usage[flagID] = entry
		}
		entry.calls = append(entry.calls, calls)
		if entry.lastCalledAt == nil || last > *entry.lastCalledAt {
			entry.lastCalledAt = &last
		}
	}
	return usage, rows.Err()
}

// flagView is a flag in the API, its fields in this order.
type flagView struct {
	ID           string                     `json:"id"`
	SiteID       string                     `json:"site_id"`
	Key          string                     `json:"key"`
	Description  string                     `json:"description"`
	Active       bool                       `json:"active"`
	Conditions   []flagConditionView        `json:"conditions"`
	Variants     []flagVariant              `json:"variants"`
	Payloads     map[string]json.RawMessage `json:"payloads"`
	Version      int64                      `json:"version"`
	CreatedAt    int64                      `json:"created_at"`
	UpdatedAt    int64                      `json:"updated_at"`
	LastCalledAt *int64                     `json:"last_called_at"`
	Calls        []flagCalls                `json:"calls"`
}

type flagConditionView struct {
	Properties        []flagProperty `json:"properties"`
	RolloutPercentage *float64       `json:"rollout_percentage"`
	Variant           *string        `json:"variant"`
}

func (f flag) view(usage *flagUsage) flagView {
	view := flagView{
		ID: f.id, SiteID: f.siteID, Key: f.key, Description: f.description, Active: f.active,
		Conditions: []flagConditionView{}, Variants: f.rules.Variants, Payloads: f.rules.Payloads,
		Version: f.version, CreatedAt: f.createdAt, UpdatedAt: f.updatedAt, Calls: []flagCalls{},
	}
	for _, condition := range f.rules.Conditions {
		properties := condition.Properties
		if properties == nil {
			properties = []flagProperty{}
		}
		view.Conditions = append(view.Conditions, flagConditionView{properties, condition.RolloutPercentage, condition.Variant})
	}
	if view.Variants == nil {
		view.Variants = []flagVariant{}
	}
	if view.Payloads == nil {
		view.Payloads = map[string]json.RawMessage{}
	}
	if usage != nil {
		view.LastCalledAt, view.Calls = usage.lastCalledAt, usage.calls
	}
	return view
}

// Management routes.

func (s *service) listFlags(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	siteID := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, siteID); err != nil {
		return err
	}
	flags, err := loadFlags(ctx, s.a.DB, siteID, false)
	if err != nil {
		return err
	}
	usage, err := s.loadUsage(ctx, siteID)
	if err != nil {
		return err
	}
	out := []flagView{}
	for _, f := range flags {
		out = append(out, f.view(usage[f.id]))
	}
	app.WriteJSON(w, http.StatusOK, out)
	return nil
}

func (s *service) createFlag(w http.ResponseWriter, r *http.Request) error {
	return s.saveFlag(w, r, false)
}

func (s *service) updateFlag(w http.ResponseWriter, r *http.Request) error {
	return s.saveFlag(w, r, true)
}

// saveFlag creates a flag, or replaces the flag of the path with version + 1.
func (s *service) saveFlag(w http.ResponseWriter, r *http.Request, update bool) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	var body flagBody
	if err := app.DecodeJSON(r, &body); err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	siteID := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, siteID); err != nil {
		return err
	}
	var id platform.ID
	if update {
		if id, err = platform.ParseID(r.PathValue("flag_id")); err != nil {
			return app.NotFound()
		}
	}
	rules, err := body.validate()
	if err != nil {
		return err
	}
	encoded, err := app.MarshalJSON(rules)
	if err != nil {
		return err
	}
	now := nowSecs()
	status, action := http.StatusOK, "flag.updated"
	if !update {
		id, status, action = platform.NewID(), http.StatusCreated, "flag.created"
		_, err = s.a.DB.ExecContext(ctx,
			"INSERT INTO insight_flags (id, site_id, key, description, active, rules, version, created_at, updated_at) "+
				"VALUES ($1, $2, $3, $4, $5, $6, 1, $7, $7)",
			id.String(), siteID, body.Key, body.Description, platform.Bit(body.Active), string(encoded), now)
		err = mapDB(err)
	} else {
		var result sql.Result
		result, err = s.a.DB.ExecContext(ctx,
			"UPDATE insight_flags SET key = $1, description = $2, active = $3, rules = $4, version = version + 1, updated_at = $5 "+
				"WHERE id = $6 AND site_id = $7",
			body.Key, body.Description, platform.Bit(body.Active), string(encoded), now, id.String(), siteID)
		err = changedOne(result, mapDB(err))
	}
	if err != nil {
		if app.Is(err, app.KindConflict) {
			return app.Conflict("The site has a flag with this key.")
		}
		return err
	}
	app.Audit(ctx, s.a.DB, member, action, "flag", &id, platform.Now())
	view, err := s.flagByID(ctx, siteID, id.String())
	if err != nil {
		return err
	}
	app.WriteJSON(w, status, view)
	return nil
}

func (s *service) flagByID(ctx context.Context, siteID, id string) (flagView, error) {
	flags, err := loadFlags(ctx, s.a.DB, siteID, false)
	if err != nil {
		return flagView{}, err
	}
	usage, err := s.loadUsage(ctx, siteID)
	if err != nil {
		return flagView{}, err
	}
	for _, f := range flags {
		if f.id == id {
			return f.view(usage[id]), nil
		}
	}
	return flagView{}, app.NotFound()
}

func (s *service) deleteFlag(w http.ResponseWriter, r *http.Request) error {
	member, err := s.a.RequireMember(r)
	if err != nil {
		return err
	}
	if err := member.RequireEditor(); err != nil {
		return err
	}
	ctx := r.Context()
	siteID := r.PathValue("id")
	if err := requireSite(ctx, s.a.DB, member, siteID); err != nil {
		return err
	}
	id, err := platform.ParseID(r.PathValue("flag_id"))
	if err != nil {
		return app.NotFound()
	}
	result, err := s.a.DB.ExecContext(ctx, "DELETE FROM insight_flags WHERE id = $1 AND site_id = $2", id.String(), siteID)
	if err := changedOne(result, err); err != nil {
		return err
	}
	app.Audit(ctx, s.a.DB, member, "flag.deleted", "flag", &id, platform.Now())
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// The /flags answer.

// flagNumericID is the integer id SDKs read (D9). posthog-android decodes it
// as a 32-bit Int, so it stays below 2^31.
func flagNumericID(id string) int64 {
	sum := sha256.Sum256([]byte(id))
	return int64(binary.BigEndian.Uint32(sum[:4]) & 0x7fffffff)
}

type flagDetail struct {
	Key      string             `json:"key"`
	Enabled  bool               `json:"enabled"`
	Variant  *string            `json:"variant"`
	Reason   flagDetailReason   `json:"reason"`
	Metadata flagDetailMetadata `json:"metadata"`
}

type flagDetailReason struct {
	Code           flagReason `json:"code"`
	ConditionIndex *int       `json:"condition_index"`
	Description    string     `json:"description"`
}

type flagDetailMetadata struct {
	ID          int64   `json:"id"`
	Version     int64   `json:"version"`
	Payload     *string `json:"payload"`
	Description *string `json:"description"`
}

// flagsAnswer evaluates flags for one distinct id. It has the v2 `flags` and
// the v1 `featureFlags` and `featureFlagPayloads` (D8). A non-empty only
// limits it to those keys.
func flagsAnswer(flags []flag, distinctID string, properties map[string]any, only []string) obj {
	details, values, payloads := obj{}, obj{}, obj{}
	for _, f := range flags {
		if len(only) > 0 && !slices.Contains(only, f.key) {
			continue
		}
		match := f.rules.evaluate(f.key, distinctID, properties)
		reason := flagDetailReason{Code: match.reason, ConditionIndex: match.condition}
		switch match.reason {
		case reasonConditionMatch:
			reason.Description = fmt.Sprintf("Matched condition set %d", *match.condition+1)
		case reasonOutOfRollout:
			reason.Description = "Out of rollout bound"
		default:
			reason.Description = "No matching condition set"
		}
		payload := f.rules.payloadFor(match)
		var description *string
		if f.description != "" {
			description = &f.description
		}
		details[f.key] = flagDetail{
			Key: f.key, Enabled: match.enabled, Variant: match.variant, Reason: reason,
			Metadata: flagDetailMetadata{ID: flagNumericID(f.id), Version: f.version, Payload: payload, Description: description},
		}
		values[f.key] = match.enabled
		if match.variant != nil {
			values[f.key] = *match.variant
		}
		if payload != nil {
			payloads[f.key] = *payload
		}
	}
	return obj{"flags": details, "featureFlags": values, "featureFlagPayloads": payloads, "errorsWhileComputingFlags": false}
}

// cookieless is the distinct id posthog-js sends with `cookieless_mode`.
const cookieless = "$posthog_cookieless"

// flags evaluates the site's active flags for one distinct id, at
// `/api/posthog/flags`. It stores nothing, so it has the analytics address
// bucket but no origin or domain check (D12).
func (s *service) flags(w http.ResponseWriter, r *http.Request) error {
	withCORS(w)
	client := app.ClientOf(s.a.Config, r)
	if decision := s.a.Limits.AnalyticsIP.Check("analytics-ip:" + client.LimitKey); !decision.Allowed {
		return app.Limited(decision.RetryAfterSecs)
	}
	raw, refused, err := readIngestBody(w, r, posthogMaxBody)
	if refused {
		return err
	}
	var body map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		value, ok := parsePosthogBody(raw)
		if body, _ = value.(map[string]any); !ok || body == nil {
			return invalidBody()
		}
	}
	token := tokenIn(body)
	if token == nil {
		return app.Field("api_key", "Project token is missing.")
	}
	ctx := r.Context()
	site, err := s.findIntakeSite(ctx, *token)
	if err != nil {
		return err
	}
	if site == nil {
		return app.Field("api_key", "Unknown project token.")
	}
	distinctID, ok := scalarText(body["distinct_id"])
	if !ok || distinctID == "" {
		return app.Field("distinct_id", "distinct_id is missing.")
	}
	// The visitor hash of analytics, read only to hash (D6, D7).
	if distinctID == cookieless {
		now := nowSecs()
		salt, err := saltOf(s.a).forTime(ctx, s.a.DB, now)
		if err != nil {
			return err
		}
		distinctID = sessionID(salt, site.id, client.IP, userAgentOf(r.Header), now)
	}
	properties, _ := body["person_properties"].(map[string]any)
	var only []string
	if keys, ok := body["flag_keys_to_evaluate"].([]any); ok {
		for _, key := range keys {
			if key, ok := key.(string); ok {
				only = append(only, key)
			}
		}
	}
	flags, err := loadFlags(ctx, s.a.DB, site.id, true)
	if err != nil {
		return err
	}
	compiled := compiledFlagsOf(s.a)
	for index := range flags {
		if flags[index].rules, err = compiled.of(flags[index]); err != nil {
			return err
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	app.WriteJSON(w, http.StatusOK, flagsAnswer(flags, distinctID, properties, only))
	return nil
}

// hasActiveFlag is true when the site has a flag to evaluate.
func hasActiveFlag(ctx context.Context, db platform.Querier, siteID string) (bool, error) {
	var found int64
	err := db.QueryRowContext(ctx,
		"SELECT CASE WHEN EXISTS (SELECT 1 FROM insight_flags WHERE site_id = $1 AND active = 1) THEN 1 ELSE 0 END",
		siteID).Scan(&found)
	return platform.Flag(found), err
}

// flagCall is a `$feature_flag_called` event: one value of a flag of the site.
type flagCall struct {
	siteID, key, value string
	uuid               *string
	at                 int64
}

// parseFlagCall reads a `$feature_flag_called` event of a flag in flags, by
// key. A value counts only when the flag can have it: true or false for a
// flag without variants, else false or one of its variant keys. The SDKs send
// true and false as JSON booleans; the strings "true" and "false" count the same.
func parseFlagCall(flags map[string]flag, event map[string]any, at int64) (flagCall, bool) {
	props, _ := event["properties"].(map[string]any)
	key, _ := props["$feature_flag"].(string)
	f, ok := flags[key]
	if !ok {
		return flagCall{}, false
	}
	var value string
	switch response := props["$feature_flag_response"].(type) {
	case bool:
		value = strconv.FormatBool(response)
	case string:
		value = response
	}
	variants := f.rules.Variants
	switch {
	case value == "false":
	case value == "true":
		ok = len(variants) == 0
	default:
		ok = slices.ContainsFunc(variants, func(variant flagVariant) bool { return variant.Key == value })
	}
	return flagCall{siteID: f.siteID, key: key, value: value, uuid: eventUUID(event), at: at}, ok
}

// recordFlagCalls adds the flag calls of one request to their flags' counters
// in one transaction, each counted against the site's daily quota.
func recordFlagCalls(ctx context.Context, db *platform.Database, site *intakeSite, calls []flagCall) ([]recorded, error) {
	return recordTogether(ctx, db, site, calls, countFlagCall)
}

// countFlagCall adds a flag call to its flag's counter for its value and day
// (D10). It adds nothing for an event whose uuid the flag already counted, as
// when an SDK sends a batch again.
func countFlagCall(ctx context.Context, tx *platform.Tx, call flagCall) (bool, error) {
	if call.uuid != nil {
		result, err := tx.ExecContext(ctx,
			"INSERT INTO insight_flag_call_events (flag_id, uuid, day) "+
				"SELECT id, $3, $4 FROM insight_flags WHERE site_id = $1 AND key = $2 ON CONFLICT (flag_id, uuid) DO NOTHING",
			call.siteID, call.key, *call.uuid, day(call.at))
		if err != nil {
			return false, err
		}
		if added, err := result.RowsAffected(); err != nil || added == 0 {
			return false, err
		}
	}
	_, err := tx.ExecContext(ctx,
		"INSERT INTO insight_flag_calls (flag_id, value, day, calls, last_at) "+
			"SELECT id, $3, $4, 1, $5 FROM insight_flags WHERE site_id = $1 AND key = $2 "+
			"ON CONFLICT (flag_id, value, day) DO UPDATE SET calls = insight_flag_calls.calls + 1, "+
			"last_at = CASE WHEN excluded.last_at > insight_flag_calls.last_at THEN excluded.last_at ELSE insight_flag_calls.last_at END",
		call.siteID, call.key, call.value, day(call.at), call.at)
	return err == nil, err
}

// Local evaluation.

// definition is a flag in PostHog's local evaluation body, with its rules as `filters` (D2).
type definition struct {
	ID                         int64             `json:"id"`
	Key                        string            `json:"key"`
	Name                       string            `json:"name"`
	Active                     bool              `json:"active"`
	Deleted                    bool              `json:"deleted"`
	EnsureExperienceContinuity bool              `json:"ensure_experience_continuity"`
	Version                    int64             `json:"version"`
	Filters                    definitionFilters `json:"filters"`
}

type definitionFilters struct {
	Groups                    []definitionGroup  `json:"groups"`
	Multivariate              *definitionVariant `json:"multivariate"`
	Payloads                  map[string]string  `json:"payloads"`
	AggregationGroupTypeIndex *int               `json:"aggregation_group_type_index"`
}

type definitionVariant struct {
	Variants []flagVariant `json:"variants"`
}

type definitionGroup struct {
	Properties        []definitionProperty `json:"properties"`
	RolloutPercentage *float64             `json:"rollout_percentage"`
	Variant           *string              `json:"variant"`
}

type definitionProperty struct {
	Key      string          `json:"key"`
	Operator flagOperator    `json:"operator"`
	Value    json.RawMessage `json:"value,omitempty"`
	Type     string          `json:"type"`
}

func (f flag) definition() definition {
	filters := definitionFilters{Groups: []definitionGroup{}, Payloads: map[string]string{}}
	for _, condition := range f.rules.Conditions {
		group := definitionGroup{Properties: []definitionProperty{}, RolloutPercentage: condition.RolloutPercentage, Variant: condition.Variant}
		for _, property := range condition.Properties {
			group.Properties = append(group.Properties, definitionProperty{property.Key, property.Operator, property.Value, "person"})
		}
		filters.Groups = append(filters.Groups, group)
	}
	if len(f.rules.Variants) > 0 {
		filters.Multivariate = &definitionVariant{Variants: f.rules.Variants}
	}
	for key, payload := range f.rules.Payloads {
		filters.Payloads[key] = string(payload)
	}
	return definition{
		ID: flagNumericID(f.id), Key: f.key, Name: f.description, Active: f.active,
		Version: f.version, Filters: filters,
	}
}

// flagDefinitions is every flag of the site `?token=` names, for the local
// evaluation of PostHog server SDKs. The key is an API token with
// `flags:read`; a token limited to projects sees only their sites. The ETag
// is a hash of the body.
func (s *service) flagDefinitions(w http.ResponseWriter, r *http.Request) error {
	secret, ok := app.Bearer(r.Header)
	if !ok {
		return app.Unauthorized()
	}
	ctx := r.Context()
	member, scopes, err := s.a.AuthenticateToken(ctx, secret, platform.Now())
	if err != nil {
		return err
	}
	needed := app.Scope{Product: app.ProductFlags, Access: app.AccessRead}
	if !slices.Contains(scopes, needed) {
		return app.MissingScope(needed)
	}
	var siteID string
	var projectID platform.ID
	err = s.a.DB.QueryRowContext(ctx, "SELECT s.id, s.project_id FROM insight_sites s JOIN projects p ON p.id = s.project_id "+
		"WHERE s.public_id = $1 AND p.workspace_id = $2", r.URL.Query().Get("token"), member.WorkspaceID.String()).Scan(&siteID, &projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return app.NotFound()
	}
	if err != nil {
		return err
	}
	if err := member.RequireVisible(projectID); err != nil {
		return err
	}
	flags, err := loadFlags(ctx, s.a.DB, siteID, false)
	if err != nil {
		return err
	}
	definitions := []definition{}
	for _, f := range flags {
		definitions = append(definitions, f.definition())
	}
	encoded, err := app.MarshalJSON(obj{"flags": definitions, "group_type_mapping": obj{}, "cohorts": obj{}})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(encoded)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	header := w.Header()
	header.Set("ETag", etag)
	header.Set("Cache-Control", "private, no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	header.Set("Content-Type", "application/json")
	header.Set("Content-Length", strconv.Itoa(len(encoded)))
	w.WriteHeader(http.StatusOK)
	w.Write(encoded)
	return nil
}

// etagMatches reads an If-None-Match list, with weak tags compared as strong.
func etagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == etag || candidate == "*" {
			return true
		}
	}
	return false
}

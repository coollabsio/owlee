package insights

import (
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/app"
)

func percent(value float64) *float64 { return &value }

func name(value string) *string { return &value }

func prop(key string, operator flagOperator, value json.RawMessage) flagProperty {
	return flagProperty{Key: key, Operator: operator, Value: value}
}

// compiled is rules as /flags evaluates them.
func compiled(t *testing.T, rules flagRules) flagRules {
	t.Helper()
	if err := rules.compile(); err != nil {
		t.Fatal(err)
	}
	return rules
}

// value is the flag's value as the v1 answer prints it: false, true or the variant.
func (m flagMatch) value() any {
	if m.variant != nil {
		return *m.variant
	}
	return m.enabled
}

// The hash of PostHog's `_hash("simple-flag", "some_distinct_id")`, computed
// with Python's hashlib from the formula of posthog-python's feature_flags.py.
func TestFlagHashIsPostHogsBucket(t *testing.T) {
	if got := flagHash("simple-flag", "some_distinct_id", ""); got != 0.4641306410277104 {
		t.Fatalf("hash = %v", got)
	}
	if got := flagHash("multivariate-flag", "distinct_id_0", "variant"); got != 0.6186454537930379 {
		t.Fatalf("variant hash = %v", got)
	}
}

// testdata/posthog_flag_consistency.json holds the expected values of
// posthog-python's test_simple_flag_consistency and
// test_multivariate_flag_consistency (MIT) for distinct_id_0 to
// distinct_id_999, the vectors every PostHog SDK checks itself against.
func TestFlagsAgreeWithPostHogsConsistencyVectors(t *testing.T) {
	data, err := os.ReadFile("testdata/posthog_flag_consistency.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors map[string][]any
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	rules := map[string]flagRules{
		"simple-flag": {Conditions: []flagCondition{{RolloutPercentage: percent(45)}}},
		"multivariate-flag": {
			Conditions: []flagCondition{{RolloutPercentage: percent(55)}},
			Variants: []flagVariant{
				{"first-variant", 50}, {"second-variant", 20}, {"third-variant", 20}, {"fourth-variant", 5}, {"fifth-variant", 5},
			},
		},
	}
	for key, want := range vectors {
		if len(want) != 1000 {
			t.Fatalf("%s: %d vectors", key, len(want))
		}
		for i, expected := range want {
			id := "distinct_id_" + strconv.Itoa(i)
			if got := rules[key].evaluate(key, id, nil).value(); got != expected {
				t.Fatalf("%s %s: %v, want %v", key, id, got, expected)
			}
		}
	}
}

func TestOperatorsCompareAsPostHogDoes(t *testing.T) {
	props := map[string]any{
		"plan": "Pro", "email": "ada@example.com", "seats": json.Number("12"), "beta": true, "age": "41", "none": nil,
	}
	for _, test := range []struct {
		key, operator, value string
		want                 bool
	}{
		{"plan", "exact", `"pro"`, true},
		{"plan", "exact", `["free","PRO"]`, true},
		{"plan", "exact", `["free"]`, false},
		{"plan", "is_not", `"free"`, true},
		{"plan", "is_not", `["free","pro"]`, false},
		{"seats", "exact", `12`, true},
		{"beta", "exact", `true`, true},
		{"beta", "exact", `"TRUE"`, true},
		{"email", "icontains", `"EXAMPLE.com"`, true},
		{"email", "not_icontains", `"example"`, false},
		{"email", "regex", `"^ada@"`, true},
		{"email", "regex", `"^ADA@"`, false},
		{"email", "not_regex", `"@test\\."`, true},
		{"seats", "gt", `10`, true},
		{"seats", "gt", `"12"`, false},
		{"seats", "gte", `"12"`, true},
		{"age", "lt", `50`, true},
		{"age", "lte", `40`, false},
		{"plan", "gt", `1`, false},
		{"plan", "is_set", ``, true},
		{"plan", "is_not_set", ``, false},
		// A missing or null property matches only is_not_set.
		{"missing", "is_not_set", ``, true},
		{"missing", "is_set", ``, false},
		{"missing", "is_not", `"pro"`, false},
		{"missing", "not_icontains", `"x"`, false},
		{"none", "is_not_set", ``, true},
	} {
		condition := compiled(t, flagRules{Conditions: []flagCondition{
			{Properties: []flagProperty{prop(test.key, flagOperator(test.operator), json.RawMessage(test.value))}},
		}}).Conditions[0]
		if got := condition.matches(props); got != test.want {
			t.Errorf("%s %s %s: %v", test.key, test.operator, test.value, got)
		}
	}
}

func TestAVariantConditionGoesFirstAndOverridesTheHash(t *testing.T) {
	rules := compiled(t, flagRules{
		Conditions: []flagCondition{
			{},
			{Properties: []flagProperty{prop("email", "icontains", json.RawMessage(`"@owlee.io"`))}, Variant: name("test")},
		},
		Variants: []flagVariant{{"control", 100}, {"test", 0}},
	})
	staff := rules.evaluate("checkout", "u1", map[string]any{"email": "ada@owlee.io"})
	if staff.value() != "test" || staff.reason != reasonConditionMatch || *staff.condition != 1 {
		t.Fatalf("staff: %+v", staff)
	}
	if other := rules.evaluate("checkout", "u1", map[string]any{"email": "ada@example.com"}); other.value() != "control" || *other.condition != 0 {
		t.Fatalf("other: %+v", other)
	}
}

func TestAMissReportsWhetherThePropertiesMatched(t *testing.T) {
	rules := compiled(t, flagRules{Conditions: []flagCondition{
		{Properties: []flagProperty{prop("plan", "exact", json.RawMessage(`"pro"`))}, RolloutPercentage: percent(0)},
	}})
	if got := rules.evaluate("k", "u1", map[string]any{"plan": "pro"}); got.enabled || got.reason != reasonOutOfRollout || *got.condition != 0 {
		t.Fatalf("pro: %+v", got)
	}
	if got := rules.evaluate("k", "u1", map[string]any{"plan": "free"}); got.enabled || got.reason != reasonNoCondition || got.condition != nil {
		t.Fatalf("free: %+v", got)
	}
}

func TestThePayloadFollowsTheValue(t *testing.T) {
	rules := flagRules{
		Conditions: []flagCondition{{Variant: name("test")}},
		Variants:   []flagVariant{{"control", 50}, {"test", 50}},
		Payloads:   map[string]json.RawMessage{"test": json.RawMessage(`{"color":"green"}`)},
	}
	match := rules.evaluate("k", "u1", nil)
	if payload := rules.payloadFor(match); payload == nil || *payload != `{"color":"green"}` {
		t.Fatalf("payload = %v", payload)
	}
	if payload := rules.payloadFor(flagMatch{}); payload != nil {
		t.Fatalf("a disabled flag has payload %s", *payload)
	}
}

func TestFlagBodiesAreValidated(t *testing.T) {
	valid := func() flagBody {
		return flagBody{Key: "new-checkout", Active: true, flagRules: flagRules{
			Conditions: []flagCondition{{Properties: []flagProperty{prop("plan", "exact", json.RawMessage(`["pro"]`))}, RolloutPercentage: percent(50)}},
			Variants:   []flagVariant{{"control", 50}, {"test", 50}},
			Payloads:   map[string]json.RawMessage{"test": json.RawMessage(`{ "color": "green" }`)},
		}}
	}
	rules, err := valid().validate()
	if err != nil {
		t.Fatal(err)
	}
	if string(rules.Payloads["test"]) != `{"color":"green"}` {
		t.Fatalf("payload stored as %s", rules.Payloads["test"])
	}
	setNoValue := valid()
	setNoValue.Conditions[0].Properties[0] = prop("plan", "is_set", json.RawMessage(`null`))
	if rules, err := setNoValue.validate(); err != nil || rules.Conditions[0].Properties[0].Value != nil {
		t.Fatalf("is_set with null: %v %v", err, rules)
	}

	for _, test := range []struct {
		field string
		edit  func(*flagBody)
	}{
		{"key", func(b *flagBody) { b.Key = "new checkout" }},
		{"key", func(b *flagBody) { b.Key = "" }},
		{"conditions", func(b *flagBody) { b.Conditions = nil }},
		{"conditions[0].rollout_percentage", func(b *flagBody) { b.Conditions[0].RolloutPercentage = percent(101) }},
		{"conditions[0].variant", func(b *flagBody) { b.Conditions[0].Variant = name("other") }},
		{"conditions[0].properties[0].value", func(b *flagBody) { b.Conditions[0].Properties[0].Value = nil }},
		{"conditions[0].properties[0].value", func(b *flagBody) { b.Conditions[0].Properties[0].Value = json.RawMessage(`[]`) }},
		{"conditions[0].properties[0].value", func(b *flagBody) {
			b.Conditions[0].Properties[0] = prop("email", "regex", json.RawMessage(`"^(?=a)"`))
		}},
		{"conditions[0].properties[0].value", func(b *flagBody) {
			b.Conditions[0].Properties[0] = prop("seats", "gt", json.RawMessage(`"many"`))
		}},
		{"conditions[0].properties[0].value", func(b *flagBody) {
			b.Conditions[0].Properties[0] = prop("plan", "is_set", json.RawMessage(`"is_set"`))
		}},
		{"conditions[0].properties[0].value", func(b *flagBody) {
			b.Conditions[0].Properties[0] = prop("plan", "icontains", json.RawMessage(`["a","b"]`))
		}},
		{"variants", func(b *flagBody) { b.Variants = b.Variants[:1]; b.Payloads = nil }},
		{"variants", func(b *flagBody) { b.Variants[1].RolloutPercentage = 40 }},
		{"variants[1].key", func(b *flagBody) { b.Variants[1].Key = "control" }},
		{"payloads.true", func(b *flagBody) { b.Payloads = map[string]json.RawMessage{"true": json.RawMessage(`1`)} }},
		{"payloads.test", func(b *flagBody) { b.Payloads["test"] = json.RawMessage(`null`) }},
		{"payloads.test", func(b *flagBody) {
			b.Payloads["test"] = json.RawMessage(`"` + strings.Repeat("x", 10*1024) + `"`)
		}},
	} {
		body := valid()
		test.edit(&body)
		_, err := body.validate()
		var problem *app.Error
		if !errors.As(err, &problem) || problem.Problem.Fields[test.field] == "" {
			t.Errorf("%s: %v", test.field, err)
		}
	}
}

// /flags reads compiled rules from a cache by flag version, so an update
// must never answer with the rules of the version before it.
func TestCompiledFlagsFollowTheVersion(t *testing.T) {
	cache := &compiledFlags{rules: map[flagVersion]flagRules{}}
	rulesFor := func(plan string) flagRules {
		return flagRules{Conditions: []flagCondition{{Properties: []flagProperty{prop("plan", "regex", json.RawMessage(strconv.Quote("^"+plan+"$")))}}}}
	}
	free := map[string]any{"plan": "free"}
	for _, test := range []struct {
		version int64
		plan    string
		want    bool
	}{{1, "pro", false}, {1, "free", false}, {2, "free", true}} {
		rules, err := cache.of(flag{id: "f1", version: test.version, rules: rulesFor(test.plan)})
		if err != nil {
			t.Fatal(err)
		}
		if got := rules.evaluate("k", "u1", free).enabled; got != test.want {
			t.Fatalf("version %d: enabled = %v", test.version, got)
		}
	}
}

// validate keeps the parsed filters, so a validated body evaluates as stored rules do.
func TestValidatedRulesEvaluate(t *testing.T) {
	body := flagBody{Key: "k", Active: true, flagRules: flagRules{Conditions: []flagCondition{
		{Properties: []flagProperty{prop("email", "regex", json.RawMessage(`"@owlee\\.io$"`))}},
	}}}
	rules, err := body.validate()
	if err != nil {
		t.Fatal(err)
	}
	if !rules.evaluate("k", "u1", map[string]any{"email": "ada@owlee.io"}).enabled {
		t.Fatal("a validated regex did not match")
	}
}

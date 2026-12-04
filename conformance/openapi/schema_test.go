package openapi

import (
	"encoding/json"
	"fmt"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// contract validates JSON against the document's schemas with the JSON
// Schema 2020-12 keywords the document uses. Every object schema is closed:
// a field the server sends but the document lacks fails like a missing one.
// A member of allOf stays open at its top, because its parent sees the
// merged properties.
type contract struct {
	schemas map[string]any
}

func newContract(document map[string]any) *contract {
	components, _ := document["components"].(map[string]any)
	schemas, _ := components["schemas"].(map[string]any)
	return &contract{schemas: schemas}
}

// violations lists every way instance breaks schema, one line each.
func (c *contract) violations(schema, instance any) []string {
	var out []string
	c.check(schema, instance, "", false, &out)
	return out
}

var (
	uuidPattern     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	dateTimePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[Tt]\d{2}:\d{2}:\d{2}(\.\d+)?([Zz]|[+-]\d{2}:\d{2})$`)
)

// check validates instance and returns the object keys it evaluated.
func (c *contract) check(schemaAny, instance any, at string, open bool, out *[]string) map[string]bool {
	schema, ok := schemaAny.(map[string]any)
	if !ok {
		if b, isBool := schemaAny.(bool); isBool && !b {
			*out = append(*out, at+": false schema")
		}
		return nil
	}
	fail := func(format string, args ...any) {
		*out = append(*out, at+": "+fmt.Sprintf(format, args...))
	}
	evaluated := map[string]bool{}
	if ref, ok := schema["$ref"].(string); ok {
		name, found := strings.CutPrefix(ref, "#/components/schemas/")
		target, exists := c.schemas[name]
		if !found || !exists {
			fail("unresolvable $ref %s", ref)
			return nil
		}
		for k := range c.check(target, instance, at, open, out) {
			evaluated[k] = true
		}
	}
	if types, ok := schema["type"]; ok && !matchesType(types, instance) {
		fail("%s is not of type %v", show(instance), types)
		return evaluated
	}
	if enum, ok := schema["enum"].([]any); ok {
		found := false
		for _, v := range enum {
			if equal(v, instance) {
				found = true
			}
		}
		if !found {
			fail("%s is not one of %s", show(instance), show(enum))
		}
	}
	if want, ok := schema["const"]; ok && !equal(want, instance) {
		fail("%s is not %s", show(instance), show(want))
	}
	if n, ok := number(instance); ok {
		if min, ok := number(schema["minimum"]); ok && n < min {
			fail("%v is less than %v", n, min)
		}
		if max, ok := number(schema["maximum"]); ok && n > max {
			fail("%v is more than %v", n, max)
		}
	}
	if s, ok := instance.(string); ok {
		if min, ok := number(schema["minLength"]); ok && float64(len([]rune(s))) < min {
			fail("%q is shorter than %v", s, min)
		}
		if max, ok := number(schema["maxLength"]); ok && float64(len([]rune(s))) > max {
			fail("%q is longer than %v", s, max)
		}
		if pattern, ok := schema["pattern"].(string); ok && !regexp.MustCompile(pattern).MatchString(s) {
			fail("%q does not match %s", s, pattern)
		}
		switch schema["format"] {
		case "uuid":
			if !uuidPattern.MatchString(s) {
				fail("%q is not a uuid", s)
			}
		case "date-time":
			if !dateTimePattern.MatchString(s) {
				fail("%q is not a date-time", s)
			}
		case "date":
			if _, err := time.Parse(time.DateOnly, s); err != nil {
				fail("%q is not a date", s)
			}
		case "email":
			if a, err := mail.ParseAddress(s); err != nil || a.Address != s {
				fail("%q is not an email", s)
			}
		case "uri":
			if u, err := url.Parse(s); err != nil || !u.IsAbs() {
				fail("%q is not a uri", s)
			}
		}
	}
	if items, ok := instance.([]any); ok {
		if max, ok := number(schema["maxItems"]); ok && float64(len(items)) > max {
			fail("%d items, more than %v", len(items), max)
		}
		if itemSchema, ok := schema["items"]; ok {
			for i, item := range items {
				c.check(itemSchema, item, fmt.Sprintf("%s/%d", at, i), false, out)
			}
		}
	}
	object, isObject := instance.(map[string]any)
	if isObject {
		if required, ok := schema["required"].([]any); ok {
			for _, name := range required {
				if _, present := object[name.(string)]; !present {
					fail("%q is a required property", name)
				}
			}
		}
		properties, _ := schema["properties"].(map[string]any)
		for _, key := range sortedKeys(object) {
			if prop, ok := properties[key]; ok {
				c.check(prop, object[key], at+"/"+key, false, out)
				evaluated[key] = true
			} else if extra, ok := schema["additionalProperties"]; ok {
				c.check(extra, object[key], at+"/"+key, false, out)
				evaluated[key] = true
			}
		}
	}
	if members, ok := schema["allOf"].([]any); ok {
		for _, member := range members {
			for k := range c.check(member, instance, at, true, out) {
				evaluated[k] = true
			}
		}
	}
	if branches, ok := schema["oneOf"].([]any); ok {
		passed := 0
		var keys map[string]bool
		var branchErrors []string
		for _, branch := range branches {
			var errs []string
			k := c.check(branch, instance, at, false, &errs)
			if len(errs) == 0 {
				passed++
				keys = k
			}
			branchErrors = append(branchErrors, errs...)
		}
		if passed != 1 {
			fail("matches %d oneOf branches, want 1: %s", passed, strings.Join(branchErrors, "; "))
		}
		for k := range keys {
			evaluated[k] = true
		}
	}
	_, hasProperties := schema["properties"]
	_, hasAllOf := schema["allOf"]
	if isObject && (hasProperties || hasAllOf) && !open {
		for _, key := range sortedKeys(object) {
			if !evaluated[key] {
				fail("unevaluated property %q", key)
			}
		}
	}
	return evaluated
}

func matchesType(types, instance any) bool {
	list, ok := types.([]any)
	if !ok {
		list = []any{types}
	}
	for _, t := range list {
		switch t {
		case "null":
			if instance == nil {
				return true
			}
		case "string":
			if _, ok := instance.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := instance.(bool); ok {
				return true
			}
		case "object":
			if _, ok := instance.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := instance.([]any); ok {
				return true
			}
		case "number":
			if _, ok := number(instance); ok {
				return true
			}
		case "integer":
			if n, ok := number(instance); ok && n == math.Trunc(n) {
				return true
			}
		}
	}
	return false
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	case int:
		return float64(n), true
	}
	return 0, false
}

func equal(a, b any) bool { return show(normalize(a)) == show(normalize(b)) }

func normalize(v any) any {
	data, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(data, &out)
	return out
}

func show(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

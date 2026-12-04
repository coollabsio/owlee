package ops_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/apps/server/openapi"
	"github.com/coollabsio/owlee/internal/apptest"
)

func TestOpenAPIDocumentIsPublicAndNamesThisInstance(t *testing.T) {
	env := apptest.New(t)
	editor := env.EditorSession(t)
	token := createToken(t, env, editor, "errors:read")

	var embedded map[string]any
	if err := json.Unmarshal(openapi.V1, &embedded); err != nil {
		t.Fatal(err)
	}
	embedded["servers"] = []any{map[string]any{"url": "http://127.0.0.1/api"}}
	var want bytes.Buffer
	encoder := json.NewEncoder(&want)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(embedded); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/api/v1/openapi.json", "/api/openapi.json"} {
		for _, headers := range [][]string{nil, {"Authorization", "Bearer " + token}} {
			got := send(t, env, "GET", path, "", headers...)
			if got.status != 200 {
				t.Fatalf("%s: %d %s", path, got.status, got.body)
			}
			if got.body != string(bytes.TrimSuffix(want.Bytes(), []byte("\n"))) {
				t.Fatalf("%s: the document is not v1.json with this instance's server, compact with sorted keys", path)
			}
			document := decode(t, got.body)
			if document["openapi"] != "3.1.0" || document["info"].(map[string]any)["version"] != "1.4.0" {
				t.Fatalf("%s: wrong document", path)
			}
			for name, value := range map[string]string{
				"Access-Control-Allow-Origin": "*",
				"Cache-Control":               "public, max-age=300",
				"Content-Type":                "application/json",
			} {
				if got.header.Get(name) != value {
					t.Errorf("%s: %s is %q", path, name, got.header.Get(name))
				}
			}
		}
	}
}

// lastDeletes run after the other deletes, in this order, as in
// tests/it/openapi.rs: deleting the workspace ends every token.
var lastDeletes = []string{"delete_link_host", "delete_site", "delete_privacy_errors", "delete_error_app", "delete_workspace"}

var pathParameter = regexp.MustCompile(`\{([a-z_]+)\}`)

// scopeRequest is the URI and body that call operation. The ids exist
// nowhere, which is enough: the scope check runs before the handler.
func scopeRequest(t *testing.T, operation documentedOperation) (uri, body string) {
	t.Helper()
	uri = "/api" + pathParameter.ReplaceAllStringFunc(operation.path, func(segment string) string {
		if segment == "{segment_id}" {
			return "0"
		}
		return "00000000-0000-4000-8000-000000000000"
	})
	var query []string
	for _, name := range operation.requiredQuery {
		if name != "user" {
			t.Fatalf("%s needs ?%s", operation.id, name)
		}
		query = append(query, "user=ada%40example.com")
	}
	if len(query) > 0 {
		uri += "?" + strings.Join(query, "&")
	}
	if operation.hasBody {
		body = "{}"
	}
	return uri, body
}

// TestEachOperationNeedsItsDocumentedScope ports tests/it/openapi.rs
// each_operation_needs_its_documented_scope: a token without the
// x-required-scope gets 403 missing_scope, and a token with only that scope
// gets past the scope check.
func TestEachOperationNeedsItsDocumentedScope(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		editor := env.EditorSession(t)
		exec(t, env, "UPDATE installation_state SET root_user_id = $1 WHERE id = 1", editor.UserID)
		operations := documented(t)
		sort.Slice(operations, func(i, j int) bool {
			a, b := operations[i], operations[j]
			return a.path < b.path || (a.path == b.path && strings.ToLower(a.method) < strings.ToLower(b.method))
		})
		rank := func(operation documentedOperation) [3]int {
			method := 1
			switch operation.method {
			case "GET", "HEAD":
				method = 0
			case "DELETE":
				method = 2
			}
			return [3]int{method, slices.Index(lastDeletes, operation.id) + 1, -strings.Count(operation.path, "/")}
		}
		sort.SliceStable(operations, func(i, j int) bool {
			a, b := rank(operations[i]), rank(operations[j])
			return slices.Compare(a[:], b[:]) < 0
		})

		var scopes []string
		for _, operation := range operations {
			if !slices.Contains(scopes, operation.scope) {
				scopes = append(scopes, operation.scope)
			}
		}
		expected := slices.DeleteFunc(slices.Clone(grantable), func(scope string) bool { return scope == "sourcemaps:write" })
		if slices.Sort(scopes); !slices.Equal(scopes, slices.Sorted(slices.Values(expected))) {
			t.Fatalf("documented scopes %v, want every grantable scope but sourcemaps:write", scopes)
		}
		only, without := map[string]string{}, map[string]string{}
		for _, scope := range scopes {
			only[scope] = createToken(t, env, editor, scope)
			without[scope] = createToken(t, env, editor, slices.DeleteFunc(slices.Clone(grantable), func(s string) bool { return s == scope })...)
		}

		var failures []string
		for _, operation := range operations {
			uri, body := scopeRequest(t, operation)
			var problems []string
			got := send(t, env, operation.method, uri, body, "Authorization", "Bearer "+without[operation.scope])
			if code, _ := decodeAny(got.body)["code"].(string); got.status != 403 || code != "missing_scope" {
				problems = append(problems, fmt.Sprintf("without %s: %d %s", operation.scope, got.status, got.body))
			}
			got = send(t, env, operation.method, uri, body, "Authorization", "Bearer "+only[operation.scope])
			if got.status == 401 || got.status == 403 {
				problems = append(problems, fmt.Sprintf("with only %s: %d %s", operation.scope, got.status, got.body))
			}
			if len(problems) > 0 {
				failures = append(failures, fmt.Sprintf("%s %s (%s): %s", operation.method, operation.path, operation.id, strings.Join(problems, "; ")))
			}
		}
		if len(failures) > 0 {
			t.Fatalf("x-required-scope is wrong:\n%s", strings.Join(failures, "\n"))
		}
	})
}

// decodeAny is the JSON object of text, or an empty one.
func decodeAny(text string) map[string]any {
	var value map[string]any
	json.Unmarshal([]byte(text), &value)
	if value == nil {
		value = map[string]any{}
	}
	return value
}

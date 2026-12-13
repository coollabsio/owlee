package server_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
)

// auditFree lists the write routes that need no audit row, each with the reason.
var auditFree = map[string]string{
	"POST /api/auth/register": "sends a confirmation mail; the account is made, and audited, on register/complete",
	"POST /api/auth/recovery": "sends a recovery mail; the reset is audited on recovery/complete",
	"POST /api/auth/logout":   "ends the user's own session",
	// Writes that change no stored state.
	"POST /api/monitors/test":           "runs a check of a monitor that is not stored",
	"POST /api/monitors/{id}/checks":    "runs a check now, as the scheduler does",
	"POST /api/notifications/{id}/test": "sends a test notification",
}

// TestEveryWriteRouteWritesAnAuditRow reads the source of each package that
// registers routes. For each non-GET Cookie or Product route, the handler, or
// a function of the same package that it names, must call app.Audit,
// app.AuditText or app.InsertAudit. Functions match by name, so the check can
// miss a gap, never invent one.
func TestEveryWriteRouteWritesAnAuditRow(t *testing.T) {
	root := filepath.Join("..", "..", "internal")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "app" {
			continue
		}
		for route, audited := range writeRoutesOf(t, filepath.Join(root, entry.Name())) {
			seen[route] = true
			_, free := auditFree[route]
			switch {
			case !audited && !free:
				t.Errorf("%s (internal/%s) writes no audit row. Call app.Audit, or add it to auditFree with the reason.", route, entry.Name())
			case audited && free:
				t.Errorf("%s writes an audit row: remove it from auditFree.", route)
			}
		}
	}
	for route := range auditFree {
		if !seen[route] {
			t.Errorf("auditFree names %s, which is not a registered write route", route)
		}
	}
}

// writeRoutesOf maps each non-GET Cookie and Product route of the package in
// dir to whether its handler reaches an audit call.
func writeRoutesOf(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files := token.NewFileSet()
	var parsed []*ast.File
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(files, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, file)
	}

	functions := map[string][]*ast.FuncDecl{}
	for _, file := range parsed {
		for _, decl := range file.Decls {
			if function, ok := decl.(*ast.FuncDecl); ok && function.Body != nil {
				functions[function.Name.Name] = append(functions[function.Name.Name], function)
			}
		}
	}
	audits := map[string]bool{}
	var reaches func(node ast.Node, visiting map[string]bool) bool
	reaches = func(node ast.Node, visiting map[string]bool) bool {
		found := false
		ast.Inspect(node, func(node ast.Node) bool {
			if found {
				return false
			}
			switch node := node.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := node.X.(*ast.Ident); ok && pkg.Name == "app" &&
					slices.Contains([]string{"Audit", "AuditText", "InsertAudit"}, node.Sel.Name) {
					found = true
				}
			case *ast.Ident:
				if audits[node.Name] {
					found = true
					break
				}
				if visiting[node.Name] || functions[node.Name] == nil {
					break
				}
				visiting[node.Name] = true
				for _, function := range functions[node.Name] {
					if reaches(function.Body, visiting) {
						found = true
						audits[node.Name] = true
					}
				}
			}
			return !found
		})
		return found
	}

	// A wrapper is a local `name := func(pattern string, handler app.Handler) { r.Product(…, pattern, handler) }`.
	wrappers := map[string]bool{}
	for _, file := range parsed {
		ast.Inspect(file, func(node ast.Node) bool {
			assign, ok := node.(*ast.AssignStmt)
			if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
				return true
			}
			literal, ok := assign.Rhs[0].(*ast.FuncLit)
			name, named := assign.Lhs[0].(*ast.Ident)
			if ok && named && len(literal.Body.List) == 1 {
				if statement, ok := literal.Body.List[0].(*ast.ExprStmt); ok && isRegistration(statement.X) {
					wrappers[name.Name] = true
				}
			}
			return true
		})
	}

	routes := map[string]bool{}
	for _, file := range parsed {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			var pattern, handler ast.Expr
			if ident, ok := call.Fun.(*ast.Ident); ok && wrappers[ident.Name] && len(call.Args) == 2 {
				pattern, handler = call.Args[0], call.Args[1]
			} else if isRegistration(call) {
				pattern, handler = call.Args[len(call.Args)-2], call.Args[len(call.Args)-1]
			} else {
				return true
			}
			literal, ok := pattern.(*ast.BasicLit)
			if !ok {
				if ident, ok := pattern.(*ast.Ident); ok && ident.Name == "pattern" {
					return true // the body of a wrapper
				}
				t.Errorf("%s: a route pattern that is not a string literal; this test cannot read it", files.Position(call.Pos()))
				return true
			}
			text, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			method, path, _ := strings.Cut(text, " ")
			if method == "GET" {
				return true
			}
			routes[method+" /api"+path] = reaches(handler, map[string]bool{})
			return true
		})
	}
	return routes
}

// isRegistration reports whether the expression is a call of Routes.Cookie,
// Routes.Product or Routes.ProductAdminAccess.
func isRegistration(expression ast.Expr) bool {
	call, ok := expression.(*ast.CallExpr)
	if !ok {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch selector.Sel.Name {
	case "Cookie":
		return len(call.Args) == 2
	case "Product", "ProductAdminAccess":
		return len(call.Args) == 3
	}
	return false
}

// TestTheAuditLogListsProductChanges drives a few changes that had no audit row
// and reads them back from GET /api/audit.
func TestTheAuditLogListsProductChanges(t *testing.T) {
	env := apptest.New(t)
	session := env.EditorSession(t)
	call := func(method, path, body string, want int) map[string]any {
		t.Helper()
		status, text, _ := env.Do(t, &session, method, path, body)
		if status != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, status, text, want)
		}
		var decoded map[string]any
		_ = json.Unmarshal([]byte(text), &decoded)
		return decoded
	}
	project := session.ProjectID.String()

	site := call("POST", "/api/sites", `{"project_id":"`+project+`","name":"Shop","domain":"shop.example.com"}`, 201)["id"].(string)
	call("PUT", "/api/sites/"+site+"/public", `{"enabled":true,"slug":"shop-stats","threshold":0,"sections":[]}`, 200)

	created := call("POST", "/api/error-apps", `{"name":"API","platform":"php","project_id":"`+project+`"}`, 200)
	errorApp, key := created["id"].(string), created["publicKey"].(string)
	status, text, _ := doRaw(t, env, "POST", "/api/"+errorApp+"/store/",
		`{"event_id":"`+strings.Repeat("a", 32)+`","level":"error","message":"disk full"}`,
		"X-Sentry-Auth", "Sentry sentry_key="+key+", sentry_version=7")
	if status != 200 {
		t.Fatalf("store: %d %s", status, text)
	}
	issues := call("GET", "/api/error-issues?app_id="+errorApp, "", 200)["issues"].([]any)
	if len(issues) != 1 {
		t.Fatalf("issues: %v", issues)
	}
	issue := issues[0].(map[string]any)["id"].(string)
	call("POST", "/api/error-issues/bulk", `{"ids":["`+issue+`"],"status":"resolved"}`, 200)
	call("DELETE", "/api/error-apps/"+errorApp, "", 200)

	source := call("POST", "/api/telemetry-sources", `{"project_id":"`+project+`","name":"backend"}`, 200)["id"].(string)
	call("POST", "/api/telemetry-sources/"+source+"/rotate", "", 200)

	var got []string
	for _, item := range call("GET", "/api/audit?limit=100", "", 200)["items"].([]any) {
		event := item.(map[string]any)
		resource, _ := event["resource_id"].(string)
		got = append(got, event["action"].(string)+" "+resource)
	}
	slices.Reverse(got)
	want := []string{
		"site.created " + site,
		"site.public_updated " + site,
		"error_app.created " + errorApp,
		"error_issue.bulk_updated ",
		"error_app.deleted " + errorApp,
		"telemetry_source.created " + source,
		"telemetry_source.token_rotated " + source,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("audit log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// doRaw sends a request without a session, as an SDK does.
func doRaw(t *testing.T, env *apptest.Env, method, path, body string, headers ...string) (int, string, http.Header) {
	t.Helper()
	request, err := http.NewRequest(method, env.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(data), response.Header
}

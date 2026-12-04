package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coollabsio/owlee/apps/web"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// These tests send the same requests to the Rust server and to the Go handler
// on one database and compare the responses. They skip without the Rust binary.

const rustOrigin = "http://127.0.0.1:43123"

type probe struct {
	name    string
	method  string
	path    string
	headers map[string]string
	body    string
}

type answer struct {
	status  int
	headers map[string]string
	body    string
}

var comparedHeaders = []string{
	"Content-Type", "Cache-Control", "Content-Security-Policy", "X-Frame-Options", "X-Content-Type-Options",
	"Referrer-Policy", "Cross-Origin-Opener-Policy", "Permissions-Policy", "Allow", "Retry-After", "Location",
}

func send(t *testing.T, base string, p probe) answer {
	t.Helper()
	var body io.Reader
	if p.body != "" {
		body = strings.NewReader(p.body)
	}
	request, err := http.NewRequest(p.method, base+p.path, body)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range p.headers {
		request.Header.Set(name, value)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	out := answer{status: response.StatusCode, headers: map[string]string{}, body: string(data)}
	for _, name := range comparedHeaders {
		out.headers[name] = strings.Join(response.Header.Values(name), " | ")
	}
	return out
}

func rustBinary(t *testing.T) string {
	t.Helper()
	path := os.Getenv("OWLEE_RUST_BIN")
	if path == "" {
		path = filepath.Join("..", "..", "target", "release", "owlee")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(absolute); err != nil {
		t.Skipf("no Rust binary at %s", absolute)
	}
	return absolute
}

func assetPath(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join("..", "..", "apps", "web", "dist", "assets"))
	if err != nil || len(entries) == 0 {
		return "/assets/none.js"
	}
	return "/assets/" + entries[0].Name()
}

func TestGoAnswersLikeRust(t *testing.T) {
	binary := rustBinary(t)
	if _, err := web.Dist().Open("replay-player.html"); err != nil {
		t.Skip("apps/web/dist is not built, so the two binaries embed different files")
	}
	databasePath := filepath.Join(t.TempDir(), "rust.sqlite")
	env := []string{"OWLEE_ENV=development", "OWLEE_CONNECTIVITY_TARGETS=off", "PATH=" + os.Getenv("PATH")}
	seed := exec.Command(binary, "seed", "--database", databasePath)
	seed.Env = env
	if output, err := seed.CombinedOutput(); err != nil {
		t.Fatalf("seed: %v\n%s", err, output)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	rust := exec.Command(binary, "serve", "--listen", address, "--database", databasePath)
	rust.Env = env
	if err := rust.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			rust.Process.Signal(syscall.SIGTERM)
			rust.Wait()
		}
	}
	defer stop()
	rustURL := "http://" + address
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if response, err := http.Get(rustURL + "/api/health"); err == nil {
			response.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Rust server did not start")
		}
	}
	if _, err := LockSQLite(databasePath); err == nil || !strings.HasPrefix(err.Error(), "database is already owned by another Owlee process: ") {
		t.Fatalf("Go took the ownership lock while the Rust server holds it: %v", err)
	}
	login, err := http.Post(rustURL+"/api/auth/login", "application/json", strings.NewReader(`{"email":"test@example.com","password":"password"}`))
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	var cookie string
	for _, c := range login.Cookies() {
		if c.Name == "owlee_session" {
			cookie = c.Name + "=" + c.Value
		}
	}
	if cookie == "" {
		t.Fatalf("login returned %d without a session cookie", login.StatusCode)
	}
	rustSetCookie := login.Header.Get("Set-Cookie")

	evil := map[string]string{"Origin": "https://evil.example", "Cookie": cookie}
	probes := []probe{
		{name: "health", method: "GET", path: "/api/health"},
		{name: "health head", method: "HEAD", path: "/api/health"},
		{name: "ready", method: "GET", path: "/api/health/ready"},
		{name: "health trailing slash", method: "GET", path: "/api/health/"},
		{name: "unknown api path", method: "GET", path: "/api/does-not-exist"},
		{name: "unknown api path post", method: "POST", path: "/api/does/not/exist"},
		{name: "api root", method: "GET", path: "/api"},
		{name: "wrong method", method: "POST", path: "/api/health"},
		{name: "wrong method delete", method: "DELETE", path: "/api/health/ready"},
		{name: "wrong method from another origin", method: "POST", path: "/api/health", headers: evil},
		{name: "wrong method cross-site without origin", method: "PUT", path: "/api/health", headers: map[string]string{"Sec-Fetch-Site": "cross-site"}},
		{name: "wrong method same origin", method: "POST", path: "/api/health", headers: map[string]string{"Origin": rustOrigin}},
		{name: "api token on a cookie route", method: "GET", path: "/api/health", headers: map[string]string{"Authorization": "Bearer owl_abc"}},
		{name: "api token lowercase scheme", method: "GET", path: "/api/health", headers: map[string]string{"Authorization": "bearer owl_abc"}},
		{name: "another bearer is ignored", method: "GET", path: "/api/health", headers: map[string]string{"Authorization": "Bearer abc"}},
		{name: "index", method: "GET", path: "/"},
		{name: "index head", method: "HEAD", path: "/"},
		{name: "client route", method: "GET", path: "/monitors/abc"},
		{name: "dashboard status", method: "GET", path: "/status"},
		{name: "public status page", method: "GET", path: "/status/acme"},
		{name: "share page", method: "GET", path: "/share/site/acme"},
		{name: "replay player", method: "GET", path: "/replay-player.html"},
		{name: "favicon", method: "GET", path: "/favicon.svg"},
		{name: "asset", method: "GET", path: assetPath(t)},
		{name: "missing file", method: "GET", path: "/missing.png"},
		{name: "missing asset", method: "GET", path: "/assets/missing.js"},
		{name: "dot dot", method: "GET", path: "/a..b"},
		{name: "post to the web app", method: "POST", path: "/somewhere"},
	}
	fromRust := make([]answer, len(probes))
	for i, p := range probes {
		fromRust[i] = send(t, rustURL, p)
	}
	stop()

	config := TestingConfig(databasePath)
	config.PublicOrigin = rustOrigin
	config.ArgonMemoryKiB = 19456
	a, err := Boot(context.Background(), config)
	if err != nil {
		t.Fatalf("the Go server did not boot on the database the Rust server used: %v", err)
	}
	defer a.DB.Close()
	golang := httptest.NewServer(newHandler(a, requestTimeout, func(routes *app.Routes) {
		routes.Cookie("GET /probe/member", func(w http.ResponseWriter, r *http.Request) error {
			member, err := a.RequireMember(r)
			if err != nil {
				return err
			}
			app.WriteJSON(w, http.StatusOK, map[string]any{"email": member.User.Email, "role": member.Role, "editor": member.IsEditor()})
			return nil
		})
		routes.Cookie("POST /probe/write", func(w http.ResponseWriter, r *http.Request) error {
			var body struct {
				Name string  `json:"name"`
				Note *string `json:"note"`
			}
			if err := app.DecodeJSON(r, &body); err != nil {
				return err
			}
			if _, err := a.RequireUser(r); err != nil {
				return err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		})
		routes.Cookie("POST /probe/login", func(w http.ResponseWriter, r *http.Request) error {
			user, err := app.UserByEmail(r.Context(), a.DB, app.DemoEmail)
			if err != nil || user == nil {
				return app.Unauthorized()
			}
			if err := a.IssueSession(w, r, user, platform.Now()); err != nil {
				return err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		})
		routes.Product(app.ProductErrors, "GET /probe/product", func(w http.ResponseWriter, r *http.Request) error {
			if _, err := a.RequireMember(r); err != nil {
				return err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		})
		routes.Ingest("POST /{app_id}/probe-envelope", func(w http.ResponseWriter, r *http.Request) error {
			app.WriteJSON(w, http.StatusOK, map[string]string{"app": r.PathValue("app_id")})
			return nil
		})
		routes.Root("GET /probe-go/{slug...}", func(w http.ResponseWriter, r *http.Request) error {
			app.WriteJSON(w, http.StatusOK, map[string]string{"slug": r.PathValue("slug")})
			return nil
		})
	}))
	defer golang.Close()

	for i, p := range probes {
		got, want := send(t, golang.URL, p), fromRust[i]
		if got.status != want.status {
			t.Errorf("%s: status %d, Rust sent %d", p.name, got.status, want.status)
		}
		if got.body != want.body {
			t.Errorf("%s: body differs\n go:   %.300q\n rust: %.300q", p.name, got.body, want.body)
		}
		for _, name := range comparedHeaders {
			if got.headers[name] != want.headers[name] {
				t.Errorf("%s: %s is %q, Rust sent %q", p.name, name, got.headers[name], want.headers[name])
			}
		}
	}

	var workspaceID string
	if err := a.DB.QueryRowContext(context.Background(), "SELECT workspace_id FROM memberships LIMIT 1").Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	stranger := platform.NewID().String()
	session := map[string]string{"Cookie": cookie, app.WorkspaceHeader: workspaceID}
	cases := []struct {
		probe
		status int
		body   string
	}{
		{probe{"the cookie the Rust server set", "GET", "/api/probe/member", session, ""}, 200, `{"editor":true,"email":"test@example.com","role":"owner"}`},
		{probe{"no cookie", "GET", "/api/probe/member", map[string]string{app.WorkspaceHeader: workspaceID}, ""}, 401, `{"type":"https://owlee.io/problems/unauthorized","title":"Unauthorized","status":401,"code":"unauthorized","detail":"Sign in to continue."}`},
		{probe{"a forged cookie", "GET", "/api/probe/member", map[string]string{"Cookie": "owlee_session=" + platform.GenerateToken(), app.WorkspaceHeader: workspaceID}, ""}, 401, ""},
		{probe{"the https cookie name on http", "GET", "/api/probe/member", map[string]string{"Cookie": "__Host-" + cookie, app.WorkspaceHeader: workspaceID}, ""}, 401, ""},
		{probe{"no workspace header", "GET", "/api/probe/member", map[string]string{"Cookie": cookie}, ""}, 404, `{"type":"https://owlee.io/problems/workspace-not-found","title":"Workspace not found","status":404,"code":"workspace_not_found","detail":"Workspace not found."}`},
		{probe{"a workspace of someone else", "GET", "/api/probe/member", map[string]string{"Cookie": cookie, app.WorkspaceHeader: stranger}, ""}, 404, ""},
		{probe{"an unknown api token on a product route", "GET", "/api/probe/product", map[string]string{"Authorization": "Bearer owl_unknown", "Cookie": cookie, app.WorkspaceHeader: workspaceID}, ""}, 401, ""},
		{probe{"the cookie on a product route", "GET", "/api/probe/product", session, ""}, 204, ""},
		{probe{"a write from another origin", "POST", "/api/probe/write", map[string]string{"Cookie": cookie, "Origin": "https://evil.example", "Content-Type": "application/json"}, `{"name":"a"}`}, 403, `{"type":"https://owlee.io/problems/forbidden","title":"Forbidden","status":403,"code":"forbidden","detail":"This request came from the origin https://evil.example, but Owlee accepts changes only from http://127.0.0.1:43123. Open Owlee at http://127.0.0.1:43123, or set OWLEE_PUBLIC_ORIGIN to the address in the browser."}`},
		{probe{"a write from the public origin", "POST", "/api/probe/write", map[string]string{"Cookie": cookie, "Origin": rustOrigin, "Content-Type": "application/json"}, `{"name":"a"}`}, 204, ""},
		{probe{"a write without a content type", "POST", "/api/probe/write", map[string]string{"Cookie": cookie}, `{"name":"a"}`}, 415, "Expected request with `Content-Type: application/json`"},
		{probe{"a write that is not JSON", "POST", "/api/probe/write", map[string]string{"Cookie": cookie, "Content-Type": "application/json"}, `{"name":`}, 400, ""},
		{probe{"a write without a required field", "POST", "/api/probe/write", map[string]string{"Cookie": cookie, "Content-Type": "application/json"}, `{"note":"x"}`}, 422, "Failed to deserialize the JSON body into the target type: missing field `name` at line 1 column 12"},
		{probe{"a write with a null for a string", "POST", "/api/probe/write", map[string]string{"Cookie": cookie, "Content-Type": "application/json"}, `{"name":null}`}, 422, ""},
		{probe{"a write with a number for a string", "POST", "/api/probe/write", map[string]string{"Cookie": cookie, "Content-Type": "application/json"}, `{"name":5}`}, 422, ""},
		{probe{"a write over the body limit", "POST", "/api/probe/write", map[string]string{"Cookie": cookie, "Content-Type": "application/json"}, `{"name":"` + strings.Repeat("a", app.JSONBodyLimit) + `"}`}, 413, ""},
		{probe{"a literal segment wins over a parameter", "POST", "/api/probe/write", map[string]string{"Content-Type": "application/json"}, `{"name":"a"}`}, 401, ""},
		{probe{"a parameter route beside literal routes", "POST", "/api/abc%20def/probe-envelope", nil, ""}, 200, `{"app":"abc def"}`},
		{probe{"a rest parameter", "GET", "/probe-go/a/b/c", nil, ""}, 200, `{"slug":"a/b/c"}`},
	}
	for _, c := range cases {
		got := send(t, golang.URL, c.probe)
		if got.status != c.status {
			t.Errorf("%s: status %d, want %d (body %q)", c.name, got.status, c.status, got.body)
		}
		if c.body != "" && got.body != c.body {
			t.Errorf("%s: body\n got  %s\n want %s", c.name, got.body, c.body)
		}
	}
	empty := send(t, golang.URL, probe{"an empty rest parameter", "GET", "/probe-go/", nil, ""})
	if empty.status != 200 || !strings.HasPrefix(empty.headers["Content-Type"], "text/html") {
		t.Errorf("GET /probe-go/ should fall through to the web app, got %d %q", empty.status, empty.headers["Content-Type"])
	}

	response, err := http.Post(golang.URL+"/api/probe/login", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	goSetCookie := response.Header.Get("Set-Cookie")
	mask := func(setCookie string) string {
		name, rest, _ := strings.Cut(setCookie, "=")
		_, attributes, _ := strings.Cut(rest, ";")
		return fmt.Sprintf("%s=<%d>;%s", name, len(rest)-len(attributes)-1, attributes)
	}
	if mask(goSetCookie) != mask(rustSetCookie) {
		t.Errorf("Set-Cookie\n go:   %s\n rust: %s", mask(goSetCookie), mask(rustSetCookie))
	}
	goCookie, _, _ := strings.Cut(goSetCookie, ";")
	if got := send(t, golang.URL, probe{"a session Go issued", "GET", "/api/probe/member", map[string]string{"Cookie": goCookie, app.WorkspaceHeader: workspaceID}, ""}); got.status != 200 {
		t.Errorf("a session the Go server issued: status %d %s", got.status, got.body)
	}
	a.DB.Close()

	// Rollback: the Rust server opens the database again after the Go server
	// used it, and accepts the session the Go server issued.
	rust = exec.Command(binary, "serve", "--listen", address, "--database", databasePath)
	rust.Env = env
	if err := rust.Start(); err != nil {
		t.Fatal(err)
	}
	stopped = false
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if response, err := http.Get(rustURL + "/api/health"); err == nil {
			response.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the Rust server did not start again after the Go server used the database")
		}
	}
	me := send(t, rustURL, probe{"me", "GET", "/api/auth/me", map[string]string{"Cookie": goCookie}, ""})
	if me.status != 200 || !strings.Contains(me.body, `"email":"test@example.com"`) {
		t.Errorf("the Rust server refused the session the Go server issued: %d %s", me.status, me.body)
	}
}

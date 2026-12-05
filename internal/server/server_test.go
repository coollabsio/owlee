package server

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
)

func testApp(t *testing.T) *app.App {
	t.Helper()
	a, err := Boot(context.Background(), TestingConfig(filepath.Join(t.TempDir(), "owlee.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.DB.Close() })
	return a
}

// slowBody sends the head of a request and one byte of the body it declared,
// then nothing, and returns what the server answers.
func slowBody(t *testing.T, address, path, contentType string) (status int, header http.Header, closed bool) {
	t.Helper()
	conn, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: owlee.test\r\nContent-Type: %s\r\nContent-Length: 4000\r\n\r\n{", path, contentType)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("%s: no response to a body that never ends: %v", path, err)
	}
	body, _ := io.ReadAll(response.Body)
	if len(body) != 0 {
		t.Errorf("%s: body %q", path, body)
	}
	_, err = reader.ReadByte()
	return response.StatusCode, response.Header, err == io.EOF
}

func TestARequestOverItsTimeEndsWith408(t *testing.T) {
	a := testApp(t)
	const limit = 300 * time.Millisecond
	listener := httptest.NewServer(newHandler(a, limit, func(routes *app.Routes) {
		routes.Cookie("GET /probe/late", func(w http.ResponseWriter, r *http.Request) error {
			<-r.Context().Done()
			w.Header().Set("Set-Cookie", "late=1")
			app.WriteJSON(w, http.StatusOK, map[string]string{"late": "answer"})
			return nil
		})
	}))
	defer listener.Close()
	address := listener.Listener.Addr().String()

	// A JSON route, and an ingest route that answers a failed read itself.
	for _, route := range [][2]string{
		{"/api/auth/login", "application/json"},
		{"/api/receive", "text/plain"},
	} {
		started := time.Now()
		status, header, closed := slowBody(t, address, route[0], route[1])
		if status != http.StatusRequestTimeout || !closed {
			t.Errorf("%s: status %d, connection closed %v", route[0], status, closed)
		}
		if took := time.Since(started); took < limit || took > 5*time.Second {
			t.Errorf("%s: answered after %v", route[0], took)
		}
		if header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Content-Type") != "" {
			t.Errorf("%s: headers %v", route[0], header)
		}
	}

	late, err := http.Get(listener.URL + "/api/probe/late")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(late.Body)
	late.Body.Close()
	if late.StatusCode != http.StatusRequestTimeout || len(body) != 0 || late.Header.Get("Set-Cookie") != "" {
		t.Errorf("a handler that answers late: %d %q %v", late.StatusCode, body, late.Header)
	}

	health, err := http.Get(listener.URL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(health.Body)
	health.Body.Close()
	if health.StatusCode != http.StatusOK || string(body) != `{"status":"ok"}` {
		t.Errorf("a request inside its time: %d %s", health.StatusCode, body)
	}
}

func TestSecurityHeadersReadThePathAsTheClientSentIt(t *testing.T) {
	listener := httptest.NewServer(Handler(testApp(t)))
	defer listener.Close()
	for path, framable := range map[string]bool{
		"/status/acme":       true,
		"/share/site/acme":   true,
		"/status%2Fx":        false,
		"/share%2Fsite%2Fx":  false,
		"/status":            false,
		"/status/acme/extra": false,
	} {
		response, err := http.Get(listener.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		policy, frameOptions := response.Header.Get("Content-Security-Policy"), response.Header.Get("X-Frame-Options")
		if framable && (!strings.HasSuffix(policy, "frame-ancestors *") || frameOptions != "") {
			t.Errorf("%s may be framed: %q, X-Frame-Options %q", path, policy, frameOptions)
		}
		if !framable && (!strings.HasSuffix(policy, "frame-ancestors 'none'") || frameOptions != "DENY") {
			t.Errorf("%s may not be framed: %q, X-Frame-Options %q", path, policy, frameOptions)
		}
	}
}

func TestHSTSOnlyWhenThePublicOriginIsHTTPS(t *testing.T) {
	for origin, want := range map[string]string{
		"https://owlee.example.com": "max-age=31536000",
		"http://127.0.0.1:43123":    "",
	} {
		config := TestingConfig(filepath.Join(t.TempDir(), "owlee.sqlite"))
		config.PublicOrigin = origin
		a, err := Boot(context.Background(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.DB.Close() })
		listener := httptest.NewServer(Handler(a))
		for _, path := range []string{"/", "/api/health", "/status/acme"} {
			response, err := http.Get(listener.URL + path)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if got := response.Header.Get("Strict-Transport-Security"); got != want {
				t.Errorf("%s %s: Strict-Transport-Security %q, want %q", origin, path, got, want)
			}
		}
		listener.Close()
	}
}

func TestTheAccessLogHasTheRouteAndNoSecrets(t *testing.T) {
	var out bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	listener := httptest.NewServer(Handler(testApp(t)))
	defer listener.Close()
	for _, path := range []string{"/api/monitors/0190a6c5-secret-id?token=query-secret", "/invite/invite-secret", "/api/health"} {
		response, err := http.Get(listener.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
	}
	logged := out.String()
	for _, want := range []string{
		"method=GET route=/api/monitors/{id} status=401",
		"method=GET route=/invite/{token} status=200",
		"method=GET route=/api/health status=200",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("no %q in the access log:\n%s", want, logged)
		}
	}
	if strings.Contains(logged, "secret") {
		t.Errorf("the access log has a secret:\n%s", logged)
	}
}

func TestOnlyThePublicPagesOfTheWebAppMayBeFramed(t *testing.T) {
	for path, want := range map[string]pathClass{
		"/status/acme":            classEmbeddable,
		"/status/acme/":           classEmbeddable,
		"/status/a%2Fb":           classEmbeddable,
		"/share/site/acme":        classEmbeddable,
		"/share/link/acme/":       classEmbeddable,
		"/status":                 classApp,
		"/status/":                classApp,
		"/status//":               classApp,
		"/status/acme/incidents":  classApp,
		"/status/acme//":          classApp,
		"/share":                  classApp,
		"/share/site":             classApp,
		"/share/site/":            classApp,
		"/share//acme":            classApp,
		"/share/site/acme/extra":  classApp,
		"/statuses/acme":          classApp,
		"/api/status/acme":        classApp,
		"/":                       classApp,
		"/replay-player.html":     classPlayer,
		"/replay-player.html/":    classApp,
		"/status/replay-player":   classEmbeddable,
		"/share/replay-player.js": classApp,
	} {
		if got := classify(path); got != want {
			t.Errorf("classify(%q) = %d, want %d", path, got, want)
		}
	}
}

// A goroutine that panics ends the process, and work on a context without a
// deadline can wait forever for a database connection. So every goroutine
// starts through app.Go, and every context that outlives its caller comes
// from app.Detached. The files below are the ones that may do otherwise.
func TestBackgroundWorkIsGuarded(t *testing.T) {
	bareGo := map[string]string{
		"internal/app/detach.go":    "app.Go itself",
		"internal/server/server.go": "the HTTP server: when it panics the process must end, not serve nothing",
	}
	bareWithoutCancel := map[string]string{
		"internal/app/detach.go":    "app.Detached itself",
		"internal/accounts/auth.go": "one password hash, no database",
		"internal/accounts/mail.go": "one mail, no database, and SMTP has its own timeouts",
	}
	root := filepath.Join("..", "..")
	files := token.NewFileSet()
	for _, tree := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, tree), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			name, _ := filepath.Rel(root, path)
			name = filepath.ToSlash(name)
			parsed, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(parsed, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.GoStmt:
					if _, allowed := bareGo[name]; !allowed {
						t.Errorf("%s: a `go` statement. Start the goroutine with app.Go.", files.Position(node.Pos()))
					}
				case *ast.SelectorExpr:
					if pkg, ok := node.X.(*ast.Ident); ok && pkg.Name == "context" && node.Sel.Name == "WithoutCancel" {
						if _, allowed := bareWithoutCancel[name]; !allowed {
							t.Errorf("%s: context.WithoutCancel. Use app.Detached, which adds a limit.", files.Position(node.Pos()))
						}
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

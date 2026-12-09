// Package apptest boots a real App on a temporary database for tests. It
// imports the server package, which imports every domain package, so a test
// that uses it must be in an external test package (`package accounts_test`).
package apptest

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/server"
)

// Env is a booted App behind a real HTTP listener.
type Env struct {
	App *app.App
	// The base URL of the listener, without a trailing slash.
	URL    string
	Outbox *app.Outbox
}

// New boots Owlee on a new SQLite file. Account mails go to Env.Outbox.
func New(t *testing.T) *Env {
	t.Helper()
	return boot(t, server.TestingConfig(filepath.Join(t.TempDir(), "owlee.sqlite")))
}

// NewPostgres boots Owlee on OWLEE_TEST_POSTGRES_URL and skips the test when
// it is not set. Each test package gets its own schema, because go test runs
// packages at the same time and instance settings are one shared row. The
// schema is reused across the tests of the package: make every row a test
// needs, and filter by the workspace you made.
func NewPostgres(t *testing.T) *Env {
	t.Helper()
	postgresURL := os.Getenv("OWLEE_TEST_POSTGRES_URL")
	if !strings.HasPrefix(postgresURL, "postgres") {
		t.Skip("OWLEE_TEST_POSTGRES_URL is not set")
	}
	packageSchema.once.Do(func() { packageSchema.url, packageSchema.err = createPackageSchema(postgresURL) })
	if packageSchema.err != nil {
		t.Fatal(packageSchema.err)
	}
	config := server.TestingConfig("")
	config.DatabaseURL = packageSchema.url
	return boot(t, config)
}

var packageSchema struct {
	once sync.Once
	url  string
	err  error
}

// createPackageSchema creates the schema of the test package, which go test
// runs in its own directory, and returns the URL that selects it.
func createPackageSchema(postgresURL string) (string, error) {
	directory, err := os.Getwd()
	if err != nil {
		return "", err
	}
	hash := fnv.New32a()
	hash.Write([]byte(directory))
	schema := fmt.Sprintf("apptest_%s_%08x", strings.ReplaceAll(filepath.Base(directory), "-", "_"), hash.Sum32())
	ctx := context.Background()
	database, err := platform.Connect(ctx, platform.PostgresConfig(postgresURL))
	if err != nil {
		return "", err
	}
	defer database.Close()
	if _, err := database.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+schema); err != nil {
		return "", err
	}
	separator := "?"
	if strings.Contains(postgresURL, "?") {
		separator = "&"
	}
	return postgresURL + separator + "search_path=" + schema, nil
}

// Each runs the test on SQLite and, when OWLEE_TEST_POSTGRES_URL is set, on Postgres.
func Each(t *testing.T, test func(t *testing.T, env *Env)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { test(t, New(t)) })
	t.Run("postgres", func(t *testing.T) { test(t, NewPostgres(t)) })
}

func boot(t *testing.T, config platform.Config) *Env {
	t.Helper()
	a, err := server.Boot(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	a.Outbox = &app.Outbox{}
	listener := httptest.NewServer(server.Handler(a))
	t.Cleanup(func() {
		listener.Close()
		a.DB.Close()
	})
	return &Env{App: a, URL: listener.URL, Outbox: a.Outbox}
}

// Session is a signed-in test user inside one workspace.
type Session struct {
	// The `name=value` cookie pair.
	Cookie      string
	UserID      platform.ID
	WorkspaceID platform.ID
	// The workspace's first project.
	ProjectID platform.ID
}

// EditorSession signs in a new user who owns a new workspace with a "Default"
// project. It needs no mail and no setup, so it works on a reused database.
func (e *Env) EditorSession(t *testing.T) Session {
	t.Helper()
	now := platform.Now()
	session := e.user(t, "editor")
	session.WorkspaceID, session.ProjectID = platform.NewID(), platform.NewID()
	e.exec(t, "INSERT INTO workspaces (id, name, created_at, updated_at) VALUES ($1, $2, $3, $3)",
		session.WorkspaceID, "Test workspace", now)
	e.membership(t, session.WorkspaceID, session.UserID, app.RoleOwner)
	e.exec(t, "INSERT INTO projects (id, workspace_id, name, color, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)",
		session.ProjectID, session.WorkspaceID, "Default", "#4f46e5", now)
	return session
}

// MemberSession signs in a new read-only member of an existing workspace.
func (e *Env) MemberSession(t *testing.T, workspaceID platform.ID) Session {
	t.Helper()
	session := e.user(t, "member")
	session.WorkspaceID = workspaceID
	e.membership(t, workspaceID, session.UserID, app.RoleMember)
	err := e.App.DB.QueryRowContext(context.Background(),
		"SELECT id FROM projects WHERE workspace_id = $1 ORDER BY created_at, id LIMIT 1", workspaceID).Scan(&session.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func (e *Env) user(t *testing.T, label string) Session {
	t.Helper()
	now := platform.Now()
	id := platform.NewID()
	email := label + "-" + id.String() + "@example.com"
	e.exec(t, "INSERT INTO users (id, email, normalized_email, display_name, password_hash, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $6)",
		id, email, email, "Editor", "unusable", now)
	token := platform.GenerateToken()
	later := platform.FromMillis(now.Millis() + 86_400_000)
	if err := app.InsertSession(context.Background(), e.App.DB, platform.NewID(), platform.HashToken(token), id, now, later, later); err != nil {
		t.Fatal(err)
	}
	return Session{Cookie: e.App.CookieName() + "=" + token, UserID: id}
}

func (e *Env) membership(t *testing.T, workspaceID, userID platform.ID, role app.Role) {
	t.Helper()
	e.exec(t, "INSERT INTO memberships (id, workspace_id, user_id, role, created_at) VALUES ($1, $2, $3, $4, $5) "+
		"ON CONFLICT (workspace_id, user_id) DO NOTHING",
		platform.NewID(), workspaceID, userID, string(role), platform.Now())
}

func (e *Env) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.App.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// Do sends a request as the session. body "" sends none. A body is sent as
// JSON with the public origin, as the web app sends it.
func (e *Env) Do(t *testing.T, session *Session, method, path, body string) (status int, responseBody string, header http.Header) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, e.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Origin", e.App.Config.PublicOrigin)
	if session != nil {
		request.Header.Set("Cookie", session.Cookie)
		request.Header.Set(app.WorkspaceHeader, session.WorkspaceID.String())
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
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

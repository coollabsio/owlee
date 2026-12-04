package ops_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

func exec(t *testing.T, env *apptest.Env, query string, args ...any) {
	t.Helper()
	if _, err := env.App.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func count(t *testing.T, env *apptest.Env, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := env.App.DB.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// unique keeps rows apart on a reused Postgres database.
func unique() string { return strings.ReplaceAll(platform.NewID().String(), "-", "") }

// createToken stores an API token of the session's user and returns its secret.
func createToken(t *testing.T, env *apptest.Env, session apptest.Session, scopes ...string) string {
	t.Helper()
	token := app.TokenPrefix + platform.GenerateToken()
	scopesJSON, _ := json.Marshal(scopes)
	exec(t, env, "INSERT INTO api_tokens (id, workspace_id, user_id, name, token_prefix, token_hash, scopes_json, created_at) "+
		"VALUES ($1, $2, $3, $4, $5, $6, $7, $8)",
		platform.NewID(), session.WorkspaceID, session.UserID, "Test", token[:8], platform.HashToken(token), string(scopesJSON), platform.Now())
	return token
}

type reply struct {
	status int
	body   string
	header http.Header
}

// send makes a request with the given headers and no cookie.
func send(t *testing.T, env *apptest.Env, method, path, body string, headers ...string) reply {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request, err := http.NewRequest(method, env.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for index := 0; index+1 < len(headers); index += 2 {
		request.Header.Set(headers[index], headers[index+1])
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
	return reply{response.StatusCode, string(data), response.Header}
}

func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("not a JSON object: %q", text)
	}
	return value
}

// canonical prints JSON text with sorted keys, to compare it with a literal.
func canonical(t *testing.T, text string) string {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("not JSON: %q", text)
	}
	out, _ := json.Marshal(value)
	return string(out)
}

func canonicalValue(t *testing.T, value any) string {
	t.Helper()
	out, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

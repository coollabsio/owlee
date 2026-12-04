package accounts_test

import (
	"context"
	"testing"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

func TestADomainCoversItselfAndItsSubdomainsOnly(t *testing.T) {
	for _, c := range []struct {
		domain, host string
		want         bool
	}{
		{"example.com", "example.com", true},
		{"example.com", "www.example.com", true},
		{"example.com", "a.b.example.com", true},
		{"example.com", "notexample.com", false},
		{"www.example.com", "example.com", false},
		{"example.com", "example.com.evil.test", false},
	} {
		if got := accounts.Covers(c.domain, c.host); got != c.want {
			t.Errorf("Covers(%q, %q) = %v", c.domain, c.host, got)
		}
	}
}

func insertDomain(t *testing.T, env *apptest.Env, token string) (id, domain, workspaceID string) {
	t.Helper()
	session := env.EditorSession(t)
	id = platform.NewID().String()
	domain = "site-" + id + ".example.com"
	workspaceID = session.WorkspaceID.String()
	_, err := env.App.DB.ExecContext(context.Background(),
		"INSERT INTO domains (id, workspace_id, domain, verify_token, created_at) VALUES ($1, $2, $3, $4, $5)",
		id, workspaceID, domain, token, platform.Now().Millis())
	if err != nil {
		t.Fatal(err)
	}
	return id, domain, workspaceID
}

func verifyFlag(t *testing.T, env *apptest.Env, id string) int64 {
	t.Helper()
	var verified int64
	if err := env.App.DB.QueryRowContext(context.Background(), "SELECT verified FROM domains WHERE id = $1", id).Scan(&verified); err != nil {
		t.Fatal(err)
	}
	return verified
}

func TestVerifySetsAndRecheckClearsTheFlag(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		dns := &accounts.MapResolver{}
		env.App.DNS = dns
		id, domain, workspaceID := insertDomain(t, env, "tok-1")
		covered := func() bool {
			ok, err := accounts.Covered(ctx, env.App.DB, workspaceID, "www."+domain)
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}

		ok, err := accounts.Verify(ctx, env.App, id)
		if err != nil || ok || verifyFlag(t, env, id) != 0 || covered() {
			t.Fatalf("no record: ok = %v, err = %v", ok, err)
		}
		dns.Set("_owlee-verify."+domain+".", []string{`"owlee-verify=tok-1"`})
		ok, err = accounts.Verify(ctx, env.App, id)
		if err != nil || !ok || verifyFlag(t, env, id) != 1 || !covered() {
			t.Fatalf("matching record: ok = %v, err = %v", ok, err)
		}
		if _, err := accounts.RecheckVerified(ctx, env.App); err != nil || verifyFlag(t, env, id) != 1 {
			t.Fatalf("record still there keeps the flag: err = %v", err)
		}
		dns.Set("_owlee-verify."+domain, nil)
		if _, err := accounts.RecheckVerified(ctx, env.App); err != nil || verifyFlag(t, env, id) != 0 || covered() {
			t.Fatalf("record gone clears the flag: err = %v", err)
		}
	})
}

func TestVerifyAnUnknownDomainIsNotFound(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		env.App.DNS = &accounts.MapResolver{}
		_, err := accounts.Verify(context.Background(), env.App, platform.NewID().String())
		if !app.Is(err, app.KindNotFound) {
			t.Fatalf("unknown id: err = %v", err)
		}
	})
}

func TestEnsureDomainAddsAHostOnce(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		_, domain, workspaceID := insertDomain(t, env, "tok-2")
		for _, host := range []string{domain, "go." + domain, "other-" + domain, "other-" + domain} {
			if err := accounts.EnsureDomain(ctx, env.App.DB, workspaceID, host); err != nil {
				t.Fatal(err)
			}
		}
		var count int64
		if err := env.App.DB.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS BIGINT) FROM domains WHERE workspace_id = $1", workspaceID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 2 {
			t.Fatalf("domains = %d, want the first and other-", count)
		}
	})
}

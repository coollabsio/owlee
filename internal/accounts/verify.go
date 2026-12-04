package accounts

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// DNS TXT ownership for the workspace domain registry (`domains`). Record:
// `_owlee-verify.example.com` TXT `owlee-verify=<token>`. A site or short-link
// hostname is verified when a verified domain in the same workspace covers
// it. A re-check clears `verified` when DNS answers without the token. A
// lookup error leaves the flag alone, so a resolver blip does not drop
// traffic.

// TxtMatches reports whether one of the TXT records holds the token.
func TxtMatches(records []string, token string) bool {
	expected := RecordValue(token)
	for _, record := range records {
		record = strings.Trim(strings.TrimSpace(record), `"`)
		if record == expected {
			return true
		}
		for _, part := range strings.Fields(record) {
			if part == expected {
				return true
			}
		}
	}
	return false
}

// Covers reports whether a verified domain covers host: itself and every
// subdomain. Only the zone owner can write `_owlee-verify.<domain>`, and that
// owner controls the subdomains. (verify::covers)
func Covers(domain, host string) bool {
	prefix, ok := strings.CutSuffix(host, domain)
	return host == domain || ok && strings.HasSuffix(prefix, ".")
}

// Covered reports whether a verified domain in the workspace covers host.
// (verify::covered)
func Covered(ctx context.Context, db platform.Querier, workspaceID, host string) (bool, error) {
	domains, err := domainNames(ctx, db, "SELECT domain FROM domains WHERE workspace_id = $1 AND verified = 1", workspaceID)
	return coversAny(domains, host), err
}

// EnsureDomain adds host to the workspace's domains, unverified, unless a
// domain there already covers it. It runs when a site or link host is saved.
// (verify::ensure_domain)
func EnsureDomain(ctx context.Context, db platform.Querier, workspaceID, host string) error {
	domains, err := domainNames(ctx, db, "SELECT domain FROM domains WHERE workspace_id = $1", workspaceID)
	if err != nil || coversAny(domains, host) {
		return err
	}
	_, err = db.ExecContext(ctx,
		"INSERT INTO domains (id, workspace_id, domain, verify_token, created_at) "+
			"VALUES ($1, $2, $3, $4, $5) ON CONFLICT (workspace_id, domain) DO NOTHING",
		platform.NewID().String(), workspaceID, host, platform.GenerateToken(), time.Now().Unix())
	return err
}

func coversAny(domains []string, host string) bool {
	for _, domain := range domains {
		if Covers(domain, host) {
			return true
		}
	}
	return false
}

func domainNames(ctx context.Context, db platform.Querier, query, workspaceID string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var domains []string
	for rows.Next() {
		var domain string
		if err := rows.Scan(&domain); err != nil {
			return nil, err
		}
		domains = append(domains, domain)
	}
	return domains, rows.Err()
}

// Verify looks up the TXT record of the domain with id and sets or clears its
// verified flag. It reports whether the token matched. 404 when no domain has
// the id (the caller checks the workspace first), 400 when the lookup fails.
// (verify::verify)
func Verify(ctx context.Context, a *app.App, id string) (bool, error) {
	var domain, token string
	err := a.DB.QueryRowContext(ctx, "SELECT domain, verify_token FROM domains WHERE id = $1", id).Scan(&domain, &token)
	if errors.Is(err, sql.ErrNoRows) {
		return false, app.NotFound()
	}
	if err != nil {
		return false, err
	}
	name := RecordName(domain)
	records, err := a.DNS.LookupTXT(ctx, name)
	if err != nil {
		slog.Warn("domain verification lookup failed", "error", err, "name", name)
		return false, app.BadRequest("DNS lookup for " + name + " failed.")
	}
	ok := TxtMatches(records, token)
	if ok {
		_, err = a.DB.ExecContext(ctx, "UPDATE domains SET verified = 1, verified_at = $1 WHERE id = $2", time.Now().Unix(), id)
	} else {
		err = clearVerified(ctx, a, id)
	}
	return ok, err
}

func clearVerified(ctx context.Context, a *app.App, id string) error {
	_, err := a.DB.ExecContext(ctx, "UPDATE domains SET verified = 0, verified_at = NULL WHERE id = $1", id)
	return err
}

// RecheckVerified clears the verified flag of every verified domain whose TXT
// record is gone. A lookup error leaves the flag. It returns how many it
// cleared. The status scheduler calls it every OWLEE_DOMAIN_RECHECK_SECS.
// (verify::recheck_verified)
func RecheckVerified(ctx context.Context, a *app.App) (int, error) {
	type row struct{ id, domain, token string }
	var rows []row
	result, err := a.DB.QueryContext(ctx, "SELECT id, domain, verify_token FROM domains WHERE verified = 1")
	if err != nil {
		return 0, err
	}
	for result.Next() {
		var r row
		if err := result.Scan(&r.id, &r.domain, &r.token); err != nil {
			result.Close()
			return 0, err
		}
		rows = append(rows, r)
	}
	result.Close()
	if err := result.Err(); err != nil {
		return 0, err
	}
	cleared := 0
	for _, r := range rows {
		records, err := a.DNS.LookupTXT(ctx, RecordName(r.domain))
		if err != nil {
			slog.Warn("skipped domain re-check", "error", err, "domain", r.domain)
			continue
		}
		if TxtMatches(records, r.token) {
			continue
		}
		if err := clearVerified(ctx, a, r.id); err != nil {
			return cleared, err
		}
		cleared++
		slog.Info("domain verification lapsed", "domain", r.domain)
	}
	return cleared, nil
}

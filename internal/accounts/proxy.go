package accounts

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strconv"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// The custom hostnames that Owlee serves, with their workspace: enabled
// short-link hosts and the hostnames of published status pages.
const customHosts = "SELECT hostname, workspace_id FROM insight_link_hosts WHERE enabled = 1 " +
	"UNION ALL SELECT s.hostname, p.workspace_id FROM status_pages s JOIN projects p ON p.id = s.project_id " +
	"WHERE s.hostname IS NOT NULL AND s.published = 1"

// servedHosts lists the custom hostnames that a reverse proxy may route to
// Owlee and get a certificate for, sorted, or only host when it is not empty.
// In production a verified domain of the hostname's workspace must cover it.
// Names that are not DNS names never reach a proxy rule.
func servedHosts(ctx context.Context, a *app.App, host string) ([]string, error) {
	query, args := "SELECT hostname, workspace_id FROM ("+customHosts+") hosts", []any{}
	if host != "" {
		query, args = query+" WHERE hostname = $1", []any{host}
	}
	rows, err := a.DB.QueryContext(ctx, query+" ORDER BY hostname", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type row struct{ hostname, workspaceID string }
	var found []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.hostname, &r.workspaceID); err != nil {
			return nil, err
		}
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	verified := map[string][]string{}
	if a.Config.Environment != platform.Development && len(found) > 0 {
		err := eachDomain(ctx, a.DB, func(workspaceID, domain string) {
			verified[workspaceID] = append(verified[workspaceID], domain)
		})
		if err != nil {
			return nil, err
		}
	}
	hosts := []string{}
	for _, r := range found {
		if !DNSName(r.hostname) || len(hosts) > 0 && hosts[len(hosts)-1] == r.hostname {
			continue
		}
		if a.Config.Environment == platform.Development || coversAny(verified[r.workspaceID], r.hostname) {
			hosts = append(hosts, r.hostname)
		}
	}
	return hosts, nil
}

func eachDomain(ctx context.Context, db platform.Querier, each func(workspaceID, domain string)) error {
	rows, err := db.QueryContext(ctx, "SELECT workspace_id, domain FROM domains WHERE verified = 1")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var workspaceID, domain string
		if err := rows.Scan(&workspaceID, &domain); err != nil {
			return err
		}
		each(workspaceID, domain)
	}
	return rows.Err()
}

// tlsAllowed is the `ask` endpoint of Caddy's on-demand TLS: 200 when Owlee
// serves the hostname in `?domain=`, so the proxy may get a certificate for
// it, and 404 otherwise. It has no rate limit: the proxy calls it before a
// handshake, and a refused call fails the certificate.
func tlsAllowed(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		var domain string
		if err := app.QueryOf(r).Decode(app.StringField("domain", &domain)); err != nil {
			return err
		}
		host, message := CleanHost(domain)
		if message != "" {
			return app.NotFound()
		}
		hosts, err := servedHosts(r.Context(), a, host)
		if err != nil {
			return err
		}
		if len(hosts) == 0 {
			return app.NotFound()
		}
		w.WriteHeader(http.StatusOK)
		return nil
	}
}

// traefikConfig is the dynamic configuration of Traefik's HTTP provider: for
// each served custom hostname a TLS router with the certificate resolver, and
// a router that redirects plain HTTP to it. It answers 404 unless
// OWLEE_TRAEFIK_TOKEN is set, and 401 to any other bearer token, because the
// list names the hostnames of every workspace.
func traefikConfig(a *app.App) app.Handler {
	type object = map[string]any
	return func(w http.ResponseWriter, r *http.Request) error {
		config := a.Config.Traefik
		if config == nil {
			return app.NotFound()
		}
		token, _ := app.BearerToken(r.Header)
		if subtle.ConstantTimeCompare([]byte(token), []byte(config.Token)) != 1 {
			return app.Plain(http.StatusUnauthorized, "Send OWLEE_TRAEFIK_TOKEN as the bearer token.")
		}
		hosts, err := servedHosts(r.Context(), a, "")
		if err != nil {
			return err
		}
		routers := object{}
		for index, host := range hosts {
			name := "owlee-host-" + strconv.Itoa(index+1)
			rule := "Host(`" + host + "`)"
			routers[name] = object{
				"entryPoints": []string{config.HTTPSEntryPoint}, "rule": rule, "service": "owlee",
				"tls": object{"certResolver": config.CertResolver},
			}
			routers[name+"-http"] = object{
				"entryPoints": []string{config.HTTPEntryPoint}, "rule": rule, "service": "owlee",
				"middlewares": []string{"owlee-https"},
			}
		}
		app.WriteJSON(w, http.StatusOK, object{"http": object{
			"routers":     routers,
			"services":    object{"owlee": object{"loadBalancer": object{"servers": []object{{"url": config.Upstream}}}}},
			"middlewares": object{"owlee-https": object{"redirectScheme": object{"scheme": "https", "permanent": true}}},
		}})
		return nil
	}
}

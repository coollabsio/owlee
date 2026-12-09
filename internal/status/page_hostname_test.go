package status_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
)

// getOnHost sends a GET with the Host header host and returns the status.
func getOnHost(t *testing.T, env *apptest.Env, host, path string) int {
	t.Helper()
	code, _ := getOnHostHeaders(t, env, host, path)
	return code
}

func getOnHostHeaders(t *testing.T, env *apptest.Env, host, path string) (int, http.Header) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, env.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = host
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode, response.Header
}

func TestStatusPageHostnameIsCleanUniqueAndListedUnderDomains(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ada := env.EditorSession(t)
		zone := slug("zone") + ".test"
		pageBody := func(title, hostname string) obj {
			return obj{"project_id": ada.ProjectID, "title": title, "slug": slug("page"), "hostname": hostname, "monitor_ids": []string{}}
		}

		code, page := call(t, env, &ada, "POST", "/api/pages", pageBody("Ada", " Status."+strings.ToUpper(zone)+":443 "))
		if code != 201 || str(page, "hostname") != "status."+zone {
			t.Fatalf("create: %d %s", code, show(page))
		}
		pageID := str(page, "id")

		code, domains := call(t, env, &ada, "GET", "/api/domains", nil)
		covered := false
		for _, domain := range elements(domains) {
			if str(domain, "domain") == "status."+zone {
				covered = str(domain, "status_pages", 0, "id") == pageID && str(domain, "status_pages", 0, "title") == "Ada" &&
					str(domain, "status_pages", 0, "hostname") == "status."+zone
			}
		}
		if code != 200 || !covered {
			t.Fatalf("domains: %d %s", code, show(domains))
		}

		if code, body := call(t, env, &ada, "POST", "/api/pages", pageBody("Copy", "status."+zone)); code != 409 {
			t.Fatalf("a second page took the hostname: %d %s", code, show(body))
		}
		if code, body := call(t, env, &ada, "POST", "/api/link-hosts", obj{"hostname": "status." + zone}); code != 409 {
			t.Fatalf("a link host took the hostname: %d %s", code, show(body))
		}
		if code, body := call(t, env, &ada, "POST", "/api/link-hosts", obj{"hostname": "go." + zone}); code != 201 {
			t.Fatalf("link host: %d %s", code, show(body))
		}
		if code, body := call(t, env, &ada, "POST", "/api/pages", pageBody("Links", "go."+zone)); code != 409 {
			t.Fatalf("a page took a link hostname: %d %s", code, show(body))
		}
		for hostname, field := range map[string]string{
			"https://status." + zone + "/": "Enter a hostname without a scheme or path.",
			"127.0.0.1":                    "This is the Owlee server's own hostname. The page is at /status/{slug} there.",
			"bücher." + zone:               "Use letters a to z, digits, hyphens, and dots. Write an international name in its xn-- form.",
			"a`)||host(`" + zone:           "Use letters a to z, digits, hyphens, and dots. Write an international name in its xn-- form.",
		} {
			code, body := call(t, env, &ada, "POST", "/api/pages", pageBody("Bad", hostname))
			if code != 422 || str(body, "fields", "hostname") != field {
				t.Fatalf("%q: %d %s", hostname, code, show(body))
			}
		}

		// Saving the page again keeps its own hostname; an empty one clears it.
		update := obj{"title": "Ada", "slug": str(page, "slug"), "hostname": "status." + zone, "monitor_ids": []string{}}
		if code, body := call(t, env, &ada, "PUT", "/api/pages/"+pageID, update); code != 200 || str(body, "hostname") != "status."+zone {
			t.Fatalf("update: %d %s", code, show(body))
		}
		update["hostname"] = ""
		if code, body := call(t, env, &ada, "PUT", "/api/pages/"+pageID, update); code != 200 || at(body, "hostname") != nil {
			t.Fatalf("clear: %d %s", code, show(body))
		}
		if code, body := call(t, env, &ada, "POST", "/api/pages", pageBody("Next", "status."+zone)); code != 201 {
			t.Fatalf("a cleared hostname stayed taken: %d %s", code, show(body))
		}
	})
}

func TestStatusPageHostnameServesThePageOnlyWhenPublishedAndVerified(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		ada := env.EditorSession(t)
		host := "status." + slug("zone") + ".test"
		pageSlug := slug("page")
		pageID := create(t, env, &ada, "/api/pages", obj{
			"project_id": ada.ProjectID, "title": "Ada", "slug": pageSlug, "hostname": host, "monitor_ids": []string{},
		})

		// A status page host serves `/`, its files and the public API, and no other route of the web app.
		expectHost := func(want map[string]int) {
			t.Helper()
			for path, status := range want {
				if got := getOnHost(t, env, host, path); got != status {
					t.Errorf("%s%s: %d, want %d", host, path, got, status)
				}
			}
		}
		expectHost(map[string]int{"/": 200, "/login": 404, "/status/" + pageSlug: 404, "/api/public/" + pageSlug: 200, "/index.html": 200})
		if got := getOnHost(t, env, "other.test", "/login"); got != 200 {
			t.Fatalf("another host lost the web app: %d", got)
		}

		// Other sites may embed the page on its hostname, as at /status/{slug}, and nothing else.
		for _, request := range []struct {
			host, path string
			framable   bool
		}{{host, "/", true}, {host, "/assets/none.js", false}, {"other.test", "/", false}} {
			_, header := getOnHostHeaders(t, env, request.host, request.path)
			policy, options := header.Get("Content-Security-Policy"), header.Get("X-Frame-Options")
			if framable := strings.HasSuffix(policy, "frame-ancestors *") && options == ""; framable != request.framable {
				t.Errorf("%s%s: CSP %q, X-Frame-Options %q", request.host, request.path, policy, options)
			}
		}

		// Production waits for a verified domain that covers the hostname.
		env.App.Config.Environment = platform.Production
		expectHost(map[string]int{"/login": 200})
		if _, err := env.App.DB.ExecContext(ctx, "UPDATE domains SET verified = 1 WHERE domain = $1", host); err != nil {
			t.Fatal(err)
		}
		expectHost(map[string]int{"/login": 404, "/": 200})

		// A draft page serves nothing on its hostname.
		if _, err := env.App.DB.ExecContext(ctx, "UPDATE status_pages SET published = 0 WHERE id = $1", pageID); err != nil {
			t.Fatal(err)
		}
		expectHost(map[string]int{"/login": 200})
	})
}

func TestTLSAskAllowsOnlyServedHostnames(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		ada := env.EditorSession(t)
		zone := slug("zone") + ".test"
		pageID := create(t, env, &ada, "/api/pages", obj{
			"project_id": ada.ProjectID, "title": "Ada", "slug": slug("page"), "hostname": "status." + zone, "monitor_ids": []string{},
		})
		if code, body := call(t, env, &ada, "POST", "/api/link-hosts", obj{"hostname": "go." + zone}); code != 201 {
			t.Fatalf("link host: %d %s", code, show(body))
		}
		ask := func(want map[string]int) {
			t.Helper()
			for domain, status := range want {
				if code, body, _ := env.Do(t, nil, "GET", "/api/tls-allowed?domain="+domain, ""); code != status {
					t.Errorf("%s: %d, want %d: %s", domain, code, status, body)
				}
			}
		}
		ask(map[string]int{"status." + zone: 200, "STATUS." + zone + ".": 200, "go." + zone: 200, "other." + zone: 404, "127.0.0.1": 404, "": 404})
		if code, _, _ := env.Do(t, nil, "GET", "/api/tls-allowed", ""); code != 404 {
			t.Errorf("no domain: %d", code)
		}

		// Production asks for a verified domain that covers the hostname.
		env.App.Config.Environment = platform.Production
		ask(map[string]int{"status." + zone: 404, "go." + zone: 404})
		if _, err := env.App.DB.ExecContext(ctx, "UPDATE domains SET verified = 1 WHERE domain IN ($1, $2)", "status."+zone, "go."+zone); err != nil {
			t.Fatal(err)
		}
		ask(map[string]int{"status." + zone: 200, "go." + zone: 200})

		if _, err := env.App.DB.ExecContext(ctx, "UPDATE status_pages SET published = 0 WHERE id = $1", pageID); err != nil {
			t.Fatal(err)
		}
		ask(map[string]int{"status." + zone: 404})
	})
}

func TestTraefikGetsARouterForEachServedHostname(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		ada := env.EditorSession(t)
		zone := slug("zone") + ".test"
		create(t, env, &ada, "/api/pages", obj{
			"project_id": ada.ProjectID, "title": "Ada", "slug": slug("page"), "hostname": "status." + zone, "monitor_ids": []string{},
		})
		if code, body := call(t, env, &ada, "POST", "/api/link-hosts", obj{"hostname": "go." + zone}); code != 201 {
			t.Fatalf("link host: %d %s", code, show(body))
		}
		const token = "0123456789abcdef0123456789abcdef"
		get := func(bearer string) (int, any) {
			t.Helper()
			request, err := http.NewRequest(http.MethodGet, env.URL+"/api/traefik", nil)
			if err != nil {
				t.Fatal(err)
			}
			if bearer != "" {
				request.Header.Set("Authorization", "Bearer "+bearer)
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			body, _ := io.ReadAll(response.Body)
			return response.StatusCode, decode(string(body))
		}
		// Routers of this test's hostnames, by rule: other tests on a reused database add their own.
		rules := func(config any) map[string]any {
			found := map[string]any{}
			routers, _ := at(config, "http", "routers").(map[string]any)
			for _, router := range routers {
				if rule := str(router, "rule"); strings.HasSuffix(rule, "."+zone+"`)") {
					found[rule+" "+str(router, "entryPoints", 0)] = router
				}
			}
			return found
		}

		if code, _ := get(token); code != 404 {
			t.Fatalf("off: %d", code)
		}
		env.App.Config.Traefik = &platform.TraefikConfig{
			Token: token, Upstream: "http://owlee:8080", CertResolver: "letsencrypt", HTTPEntryPoint: "http", HTTPSEntryPoint: "https",
		}
		for _, bearer := range []string{"", token + "x", "wrong"} {
			if code, _ := get(bearer); code != 401 {
				t.Fatalf("bearer %q: %d", bearer, code)
			}
		}

		code, config := get(token)
		found := rules(config)
		if code != 200 || len(found) != 4 {
			t.Fatalf("%d %s", code, show(config))
		}
		secure := found["Host(`status."+zone+"`) https"]
		if str(secure, "service") != "owlee" || str(secure, "tls", "certResolver") != "letsencrypt" {
			t.Fatalf("%s", show(secure))
		}
		if plain := found["Host(`go."+zone+"`) http"]; str(plain, "middlewares", 0) != "owlee-https" || at(plain, "tls") != nil {
			t.Fatalf("%s", show(plain))
		}
		if str(config, "http", "services", "owlee", "loadBalancer", "servers", 0, "url") != "http://owlee:8080" ||
			str(config, "http", "middlewares", "owlee-https", "redirectScheme", "scheme") != "https" {
			t.Fatalf("%s", show(config))
		}

		// Production lists only hostnames that a verified domain covers.
		env.App.Config.Environment = platform.Production
		if _, config := get(token); len(rules(config)) != 0 {
			t.Fatalf("unverified: %s", show(config))
		}
		if _, err := env.App.DB.ExecContext(ctx, "UPDATE domains SET verified = 1 WHERE domain = $1", "go."+zone); err != nil {
			t.Fatal(err)
		}
		if _, config := get(token); len(rules(config)) != 2 || rules(config)["Host(`go."+zone+"`) https"] == nil {
			t.Fatalf("verified: %s", show(config))
		}
	})
}

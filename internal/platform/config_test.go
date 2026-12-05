package platform

import (
	"reflect"
	"strings"
	"testing"
)

func TestTraefikSettingsNeedATokenAndAnUpstream(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	for _, test := range []struct {
		env  map[string]string
		want *TraefikConfig
		err  string
	}{
		{env: map[string]string{}},
		{env: map[string]string{"OWLEE_TRAEFIK_TOKEN": token, "OWLEE_TRAEFIK_UPSTREAM": "http://Owlee:8080/"},
			want: &TraefikConfig{Token: token, Upstream: "http://owlee:8080", CertResolver: "letsencrypt", HTTPEntryPoint: "http", HTTPSEntryPoint: "https"}},
		{env: map[string]string{"OWLEE_TRAEFIK_TOKEN": token, "OWLEE_TRAEFIK_UPSTREAM": "http://owlee:8080",
			"OWLEE_TRAEFIK_CERT_RESOLVER": "le_dns", "OWLEE_TRAEFIK_HTTP_ENTRYPOINT": "web", "OWLEE_TRAEFIK_HTTPS_ENTRYPOINT": "websecure"},
			want: &TraefikConfig{Token: token, Upstream: "http://owlee:8080", CertResolver: "le_dns", HTTPEntryPoint: "web", HTTPSEntryPoint: "websecure"}},
		{env: map[string]string{"OWLEE_TRAEFIK_TOKEN": "short", "OWLEE_TRAEFIK_UPSTREAM": "http://owlee:8080"}, err: "32 or more"},
		{env: map[string]string{"OWLEE_TRAEFIK_TOKEN": token}, err: "OWLEE_TRAEFIK_UPSTREAM is required"},
		{env: map[string]string{"OWLEE_TRAEFIK_TOKEN": token, "OWLEE_TRAEFIK_UPSTREAM": "http://owlee:8080/api"}, err: "with no path"},
		{env: map[string]string{"OWLEE_TRAEFIK_TOKEN": token, "OWLEE_TRAEFIK_UPSTREAM": "http://owlee:8080", "OWLEE_TRAEFIK_CERT_RESOLVER": "a`b"}, err: "OWLEE_TRAEFIK_CERT_RESOLVER is invalid"},
	} {
		for _, name := range []string{"OWLEE_TRAEFIK_TOKEN", "OWLEE_TRAEFIK_UPSTREAM", "OWLEE_TRAEFIK_CERT_RESOLVER", "OWLEE_TRAEFIK_HTTP_ENTRYPOINT", "OWLEE_TRAEFIK_HTTPS_ENTRYPOINT"} {
			t.Setenv(name, test.env[name])
		}
		got, err := traefikFromEnv()
		if test.err != "" {
			if err == nil || !strings.Contains(err.Error(), test.err) || strings.Contains(err.Error(), token) {
				t.Errorf("%v: error %v, want %q", test.env, err, test.err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, test.want) {
			t.Errorf("%v: %+v, %v", test.env, got, err)
		}
	}
}

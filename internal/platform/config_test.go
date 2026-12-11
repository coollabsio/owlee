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

func TestS3SettingsNeedABucketEndpointAndKeys(t *testing.T) {
	const secret = "secret-key-value"
	full := map[string]string{"OWLEE_S3_BUCKET": "owlee", "OWLEE_S3_ENDPOINT": "http://minio:9000",
		"OWLEE_S3_ACCESS_KEY_ID": "id", "OWLEE_S3_SECRET_ACCESS_KEY": secret}
	with := func(extra map[string]string) map[string]string {
		env := map[string]string{}
		for k, v := range full {
			env[k] = v
		}
		for k, v := range extra {
			env[k] = v
		}
		return env
	}
	for _, test := range []struct {
		env  map[string]string
		want *S3Config
		err  string
	}{
		{env: map[string]string{}},
		{env: full, want: &S3Config{Endpoint: "http://minio:9000", Bucket: "owlee", AccessKeyID: "id", SecretAccessKey: secret, Blobs: true}},
		{env: with(map[string]string{"OWLEE_S3_REGION": "auto", "OWLEE_S3_PREFIX": "owlee/", "OWLEE_S3_PATH_STYLE": "true", "OWLEE_S3_BLOBS": "false"}),
			want: &S3Config{Endpoint: "http://minio:9000", Region: "auto", Bucket: "owlee", Prefix: "owlee/", AccessKeyID: "id", SecretAccessKey: secret, PathStyle: true}},
		{env: with(map[string]string{"OWLEE_S3_SECRET_ACCESS_KEY": ""}), err: "missing OWLEE_S3_SECRET_ACCESS_KEY"},
		{env: with(map[string]string{"OWLEE_S3_ENDPOINT": ""}), err: "missing OWLEE_S3_ENDPOINT"},
		{env: with(map[string]string{"OWLEE_S3_BLOBS": "maybe"}), err: "OWLEE_S3_BLOBS is invalid"},
		{env: map[string]string{"OWLEE_S3_ENDPOINT": "http://minio:9000"}, err: "OWLEE_S3_ENDPOINT is set without OWLEE_S3_BUCKET"},
	} {
		for _, name := range []string{"OWLEE_S3_BUCKET", "OWLEE_S3_ENDPOINT", "OWLEE_S3_REGION", "OWLEE_S3_PREFIX", "OWLEE_S3_ACCESS_KEY_ID",
			"OWLEE_S3_SECRET_ACCESS_KEY", "OWLEE_S3_PATH_STYLE", "OWLEE_S3_BLOBS"} {
			t.Setenv(name, test.env[name])
		}
		got, err := s3FromEnv()
		if test.err != "" {
			if err == nil || !strings.Contains(err.Error(), test.err) || strings.Contains(err.Error(), secret) {
				t.Errorf("%v: error %v, want %q", test.env, err, test.err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, test.want) {
			t.Errorf("%v: %+v, %v", test.env, got, err)
		}
		if got != nil && strings.Contains(got.String(), secret) {
			t.Errorf("String() shows the secret")
		}
	}
}

func TestProductionRefusesWeakPasswordHashes(t *testing.T) {
	for _, test := range []struct {
		env, memory string
		want        uint32
		err         bool
	}{
		{env: "production", want: 19456},
		{env: "production", memory: "65536", want: 65536},
		{env: "production", memory: "19455", err: true},
		{env: "development", memory: "32", want: 32},
	} {
		t.Setenv("OWLEE_ENV", test.env)
		t.Setenv("OWLEE_PUBLIC_ORIGIN", "https://owlee.example.com")
		t.Setenv("OWLEE_APP_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
		t.Setenv("OWLEE_ARGON_MEMORY_KIB", test.memory)
		config, err := ConfigFromEnv()
		if test.err {
			if err == nil || !strings.Contains(err.Error(), "OWLEE_ARGON_MEMORY_KIB") {
				t.Errorf("%s with %q: error %v", test.env, test.memory, err)
			}
			continue
		}
		if err != nil || config.ArgonMemoryKiB != test.want {
			t.Errorf("%s with %q: %d, %v, want %d", test.env, test.memory, config.ArgonMemoryKiB, err, test.want)
		}
	}
}

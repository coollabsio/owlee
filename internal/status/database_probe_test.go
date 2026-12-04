package status

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// These run against real servers: OWLEE_TEST_POSTGRES_URL, and
// OWLEE_TEST_MYSQL_URL as `mysql://user:password@host:port/database`.
func probeTarget(t *testing.T, variable string) (string, *login) {
	t.Helper()
	raw := os.Getenv(variable)
	if raw == "" {
		t.Skip(variable + " is not set")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	user := parsed.User.Username()
	password, _ := parsed.User.Password()
	database := strings.TrimPrefix(parsed.Path, "/")
	return parsed.Host, &login{User: &user, Password: &password, Database: &database}
}

func TestPostgresProbeLogsInAndReportsABadPassword(t *testing.T) {
	target, credentials := probeTarget(t, "OWLEE_TEST_POSTGRES_URL")
	probe := databaseProbe(context.Background(), databasePostgres, target, credentials, 5*time.Second)
	if probe.TransportError != nil {
		t.Fatalf("login failed: %s", *probe.TransportError)
	}
	wrong := "wrong"
	credentials.Password = &wrong
	probe = databaseProbe(context.Background(), databasePostgres, target, credentials, 5*time.Second)
	if probe.TransportError == nil || !strings.HasPrefix(*probe.TransportError, "error returned from database: password authentication failed") {
		t.Fatalf("bad password: %v", probe.TransportError)
	}
}

func TestMySQLProbeLogsInAndReportsABadPassword(t *testing.T) {
	target, credentials := probeTarget(t, "OWLEE_TEST_MYSQL_URL")
	// The first login takes the full exchange, the second the cached one.
	for range 2 {
		probe := databaseProbe(context.Background(), databaseMySQL, target, credentials, 5*time.Second)
		if probe.TransportError != nil {
			t.Fatalf("login failed: %s", *probe.TransportError)
		}
	}
	wrong := "wrong"
	credentials.Password = &wrong
	probe := databaseProbe(context.Background(), databaseMySQL, target, credentials, 5*time.Second)
	if probe.TransportError == nil || !strings.HasPrefix(*probe.TransportError, "error returned from database: 1045 (28000): Access denied for user") {
		t.Fatalf("bad password: %v", probe.TransportError)
	}
}

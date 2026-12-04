package accounts

import (
	"testing"

	gomailsmtp "github.com/wneessen/go-mail/smtp"
)

func TestSMTPAuthPicksPlainThenLoginLikeLettre(t *testing.T) {
	for _, test := range []struct {
		offered []string
		want    string
	}{
		{[]string{"SCRAM-SHA-256", "CRAM-MD5", "LOGIN", "PLAIN"}, "PLAIN"},
		{[]string{"CRAM-MD5", "LOGIN"}, "LOGIN"},
		{[]string{"plain", "login"}, "No compatible authentication mechanism was found"},
		{[]string{"SCRAM-SHA-256", "CRAM-MD5", "XOAUTH2"}, "No compatible authentication mechanism was found"},
		{nil, "No compatible authentication mechanism was found"},
	} {
		auth := &lettreAuth{host: "mail.example.com", username: "ops", password: "pw"}
		proto, _, err := auth.Start(&gomailsmtp.ServerInfo{Name: "mail.example.com", TLS: true, Auth: test.offered})
		got := proto
		if err != nil {
			got = err.Error()
		}
		if got != test.want {
			t.Errorf("%v: %q, want %q", test.offered, got, test.want)
		}
	}
}

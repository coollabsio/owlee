package accounts

import (
	"context"
	"encoding/binary"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
)

func TestParsesATXTAnswer(t *testing.T) {
	query, err := encodeQuery("_owlee-verify.example.com", 0x1234)
	if err != nil {
		t.Fatal(err)
	}
	response := append([]byte(nil), query...)
	response[2], response[3] = 0x81, 0x80
	response[6], response[7] = 0, 1
	response = append(response, 0xc0, 0x0c)
	response = binary.BigEndian.AppendUint16(response, 16)
	response = binary.BigEndian.AppendUint16(response, 1)
	response = binary.BigEndian.AppendUint32(response, 60)
	text := "owlee-verify=abc"
	response = binary.BigEndian.AppendUint16(response, uint16(len(text)+1))
	response = append(response, byte(len(text)))
	response = append(response, text...)
	records, err := parseTXTResponse(response, 0x1234)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(records, []string{"owlee-verify=abc"}) {
		t.Fatalf("records = %q", records)
	}
	if _, err := parseTXTResponse(response, 0x1235); err == nil || err.Error() != "DNS response id mismatch" {
		t.Fatalf("a foreign id must be refused, got %v", err)
	}
}

func TestNXDomainIsAnEmptyAnswer(t *testing.T) {
	response, err := encodeQuery("example.com", 7)
	if err != nil {
		t.Fatal(err)
	}
	response[2], response[3] = 0x81, 0x83
	records, err := parseTXTResponse(response, 7)
	if err != nil || len(records) != 0 {
		t.Fatalf("records = %q, err = %v", records, err)
	}
	response[3] = 0x82
	if _, err := parseTXTResponse(response, 7); err == nil || err.Error() != "DNS rcode 2" {
		t.Fatalf("SERVFAIL must be an error, got %v", err)
	}
}

func TestTxtMatchesAQuotedOrSpaceSeparatedValue(t *testing.T) {
	cases := []struct {
		records []string
		want    bool
	}{
		{[]string{"owlee-verify=tok"}, true},
		{[]string{` "owlee-verify=tok" `}, true},
		{[]string{"v=spf1 owlee-verify=tok -all"}, true},
		{[]string{"owlee-verify=tok2"}, false},
		{[]string{}, false},
	}
	for _, c := range cases {
		if got := TxtMatches(c.records, "tok"); got != c.want {
			t.Errorf("TxtMatches(%q) = %v", c.records, got)
		}
	}
}

func TestSignupNeedsSetupTheFlagAndAMailServer(t *testing.T) {
	view := func(open, smtp bool) *instanceView {
		v := &instanceView{registrationOpen: open, initialized: true, errorDailyQuota: 100_000, analyticsDailyQuota: 1_000_000}
		if smtp {
			v.smtp = &smtpSettings{Host: "smtp.example.com", Port: 587, From: "status@example.com"}
		}
		return v
	}
	checks := []struct {
		got, want bool
	}{
		{view(true, true).signupOpen(false, false), false},
		{view(false, true).signupOpen(false, true), false},
		{view(true, false).signupOpen(false, true), false},
		{view(true, false).signupOpen(true, true), true},
		{view(true, true).signupOpen(false, true), true},
	}
	for i, check := range checks {
		if check.got != check.want {
			t.Errorf("case %d: signupOpen = %v", i, check.got)
		}
	}
}

func TestOnlyTheHashIsStoredAndAnExpiredTokenCanBeReplaced(t *testing.T) {
	ctx := context.Background()
	db, err := platform.Connect(ctx, platform.SQLiteConfig(filepath.Join(t.TempDir(), "setup.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		"CREATE TABLE installation_state (id BIGINT PRIMARY KEY, initialized BIGINT NOT NULL DEFAULT 0, initialized_at BIGINT, root_user_id TEXT)",
		"CREATE TABLE setup_tokens (token_hash TEXT PRIMARY KEY, expires_at BIGINT NOT NULL, created_at BIGINT NOT NULL)",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	now := platform.Now()
	token, issued, err := InitializeSetupToken(ctx, db, now)
	if err != nil || !issued {
		t.Fatalf("issued = %v, err = %v", issued, err)
	}
	var stored string
	if err := db.QueryRowContext(ctx, "SELECT token_hash AS n FROM setup_tokens").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == token || strings.Contains(stored, token) {
		t.Fatal("the token itself was stored")
	}
	if valid, _ := setupTokenValid(ctx, db, "wrong", now); valid {
		t.Fatal("a wrong token is valid")
	}
	if valid, _ := setupTokenValid(ctx, db, token, now); !valid {
		t.Fatal("the issued token is not valid")
	}
	if _, again, _ := InitializeSetupToken(ctx, db, now); again {
		t.Fatal("a second token was issued while one is live")
	}
	if _, err := db.ExecContext(ctx, "UPDATE setup_tokens SET expires_at = 1"); err != nil {
		t.Fatal(err)
	}
	if valid, _ := setupTokenValid(ctx, db, token, now); valid {
		t.Fatal("an expired token is valid")
	}
	replaced, issued, err := InitializeSetupToken(ctx, db, now)
	if err != nil || !issued || replaced == token {
		t.Fatalf("expired token is replaced: issued = %v, err = %v", issued, err)
	}
	if valid, _ := setupTokenValid(ctx, db, replaced, now); !valid {
		t.Fatal("the replacement is not valid")
	}
	if err := markInitialized(ctx, db, platform.NewID(), now); err != nil {
		t.Fatal(err)
	}
	if _, err := RotateSetupToken(ctx, db, now); err == nil || err.Error() != "setup is already complete and cannot run again" {
		t.Fatalf("rotate after setup = %v", err)
	}
}

func TestCleanHostLowercasesFullUnicode(t *testing.T) {
	const message = "Enter a hostname without a scheme or path."
	for value, want := range map[string][2]string{
		" Shop.Example.COM.:8080 ": {"shop.example.com.", ""},
		"Shop.Example.COM..":       {"shop.example.com", ""},
		"İSTANBUL.example":         {"i̇stanbul.example", ""},
		"https://example.com/":     {"", message},
		":443":                     {"", message},
	} {
		host, problem := CleanHost(value)
		if host != want[0] || problem != want[1] {
			t.Errorf("CleanHost(%q) = %q, %q, want %q, %q", value, host, problem, want[0], want[1])
		}
	}
}

func TestDNSNameTakesOnlyASCIILabels(t *testing.T) {
	for host, want := range map[string]bool{
		"status.example.com": true, "xn--bcher-kva.example": true, "a-b.c0": true, "localhost": true,
		"": false, "bücher.example": false, "a..b": false, "-a.b": false, "a-.b": false, "a_b.c": false,
		"a`)||host(`b.c": false, strings.Repeat("a", 64) + ".b": false,
	} {
		if got := DNSName(host); got != want {
			t.Errorf("DNSName(%q) = %v, want %v", host, got, want)
		}
	}
}

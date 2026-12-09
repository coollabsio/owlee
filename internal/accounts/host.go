package accounts

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/coollabsio/owlee/internal/platform"
)

// CleanHost is the lowercase host without its port and trailing dots, as a
// site domain is stored, or the message of the 422 field error.
// Lowercasing is full Unicode.
func CleanHost(value string) (string, string) {
	const message = "Enter a hostname without a scheme or path."
	value = strings.TrimSpace(value)
	// Checked before the port is cut off, so `https://host/path` is refused rather than stored as `https`.
	if strings.Contains(value, "/") {
		return "", message
	}
	value = strings.TrimRight(value, ".")
	value, _, _ = strings.Cut(value, ":")
	value = cases.Lower(language.Und).String(value)
	if value == "" || len(value) > 253 || strings.Contains(value, " ") {
		return "", message
	}
	return value, ""
}

// DNSNameMessage is the 422 field error of a hostname that is not a DNSName.
const DNSNameMessage = "Use letters a to z, digits, hyphens, and dots. Write an international name in its xn-- form."

// DNSName reports whether host is a DNS name in ASCII: labels of 1 to 63
// letters, digits and inner hyphens, split by dots. An international name is
// in its `xn--` form. Proxy rules and certificates take no other name.
func DNSName(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for index := 0; index < len(label); index++ {
			c := label[index]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// OriginHost is the clean host of an origin such as `https://owlee.example.com`.
func OriginHost(origin string) (string, bool) {
	_, rest, ok := strings.Cut(origin, "://")
	if !ok {
		return "", false
	}
	host, _, _ := strings.Cut(rest, "/")
	host, message := CleanHost(host)
	return host, message == ""
}

// HostUse is the feature that serves a custom hostname.
type HostUse string

const (
	HostFree       HostUse = ""
	HostLinks      HostUse = "links"
	HostStatusPage HostUse = "status_page"
)

// HostInUse reports which feature serves host on this instance. A hostname
// routes to one feature only, so a short-link host and a status page cannot
// share one.
func HostInUse(ctx context.Context, db platform.Querier, host string) (HostUse, error) {
	var use string
	err := db.QueryRowContext(ctx,
		"SELECT 'links' FROM insight_link_hosts WHERE hostname = $1 "+
			"UNION ALL SELECT 'status_page' FROM status_pages WHERE hostname = $1 LIMIT 1", host).Scan(&use)
	if errors.Is(err, sql.ErrNoRows) {
		return HostFree, nil
	}
	return HostUse(use), err
}

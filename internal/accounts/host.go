package accounts

import (
	"context"
	"errors"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/coollabsio/owlee/internal/app"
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

// hostHolder is a short-link host or status page that serves a hostname.
type hostHolder struct {
	links           bool
	id, workspaceID string
}

// ClaimHost runs in the transaction that saves hostname for the short-link
// host or status page self of workspaceID. A hostname serves one link host or
// one status page on this instance, and never both.
//
// A hostname is saved before its domain is verified, so another workspace can
// hold one it cannot serve. When a verified domain of workspaceID covers the
// hostname and none of the holder's workspace does, ClaimHost releases it: a
// link host keeps its id, settings and links, but gets the placeholder hostname
// `<id>.released.invalid` and is disabled; a status page loses its hostname.
// The holder can give either another hostname. Any other holder is a 409.
func ClaimHost(ctx context.Context, tx platform.Querier, workspaceID, hostname, self string) error {
	rows, err := tx.QueryContext(ctx,
		"SELECT 1, id, workspace_id FROM insight_link_hosts WHERE hostname = $1 AND id <> $2 "+
			"UNION ALL SELECT 0, p.id, pr.workspace_id FROM status_pages p JOIN projects pr ON pr.id = p.project_id "+
			"WHERE p.hostname = $1 AND p.id <> $2", hostname, self)
	if err != nil {
		return err
	}
	var holders []hostHolder
	for rows.Next() {
		var holder hostHolder
		var links int
		if err := rows.Scan(&links, &holder.id, &holder.workspaceID); err != nil {
			rows.Close()
			return err
		}
		holder.links = links == 1
		holders = append(holders, holder)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(holders) == 0 {
		return nil
	}
	ours, err := Covered(ctx, tx, workspaceID, hostname)
	if err != nil {
		return err
	}
	for _, holder := range holders {
		if !ours || holder.workspaceID == workspaceID {
			return app.Conflict("That hostname is already in use.")
		}
		theirs, err := Covered(ctx, tx, holder.workspaceID, hostname)
		if err != nil {
			return err
		}
		if theirs {
			return app.Conflict("That hostname is already in use.")
		}
		if holder.links {
			_, err = tx.ExecContext(ctx, "UPDATE insight_link_hosts SET hostname = $1, enabled = 0 WHERE id = $2",
				holder.id+".released.invalid", holder.id)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE status_pages SET hostname = NULL, updated_at = $1 WHERE id = $2",
				platform.Now().Millis(), holder.id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

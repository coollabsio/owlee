package app

import (
	"net/http"
	"strings"
)

// Header reads that the ingest routes, API tokens, and agents share.

// HeaderText is the first value of a header when it is visible ASCII. A tab
// counts as visible; other control bytes and bytes from 0x7f up do not.
func HeaderText(header http.Header, name string) (string, bool) {
	values := header.Values(name)
	if len(values) == 0 {
		return "", false
	}
	for i := 0; i < len(values[0]); i++ {
		if c := values[0][i]; (c < 0x20 && c != '\t') || c >= 0x7f {
			return "", false
		}
	}
	return values[0], true
}

// BearerToken is the token of `Authorization: Bearer <token>`. The scheme is
// case-insensitive.
func BearerToken(header http.Header) (string, bool) {
	value, ok := HeaderText(header, "Authorization")
	if !ok {
		return "", false
	}
	scheme, token, found := strings.Cut(value, " ")
	token = strings.TrimSpace(token)
	return token, found && strings.EqualFold(scheme, "bearer") && token != ""
}

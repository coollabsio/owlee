// Package jsonerrors checks the answers to request bodies that do not
// deserialize: the status, and the text that names the error, the field path
// and the position, as serde_json words them through axum's Json extractor.
package jsonerrors

import (
	"fmt"
	"testing"

	"github.com/coollabsio/owlee/conformance/harness"
)

// bodyCase is one request and the answer the Rust server gives at HEAD.
type bodyCase struct {
	method, path string
	body         string
	status       int
	text         string
}

func TestBodyErrors(t *testing.T) {
	s := harness.Start(t)
	owner := s.Owner()
	for i, c := range cases {
		t.Run(fmt.Sprintf("%03d %s %s", i, c.method, c.path), func(t *testing.T) {
			r := owner.Send(harness.Req{Method: c.method, Path: c.path, Body: c.body,
				Header: map[string]string{"Content-Type": "application/json"}})
			if r.Status != c.status || r.Text() != c.text {
				t.Errorf("body %q\n got %d %s\nwant %d %s", c.body, r.Status, r.Text(), c.status, c.text)
			}
		})
	}
}

// TestOtherSpellings checks that the server takes the spellings serde_json
// accepts besides the plain one: a struct as an array of its fields in
// order, and a unit variant as a map from its name to null.
func TestOtherSpellings(t *testing.T) {
	s := harness.Start(t)
	owner := s.Owner()
	send := func(method, path, body string) *harness.Response {
		t.Helper()
		return owner.Send(harness.Req{Method: method, Path: path, Body: body,
			Header: map[string]string{"Content-Type": "application/json"}})
	}

	send("POST", "/api/projects", `["Beta",null]`).Expect(201).Eq("name", "Beta")

	member := s.Member(owner)
	membership := ""
	for _, m := range owner.Get("/api/members").Expect(200).JSON.([]any) {
		if row := m.(map[string]any); row["user_id"] == member.UserID {
			membership = row["id"].(string)
		}
	}
	if membership == "" {
		t.Fatalf("no membership for %s", member.UserID)
	}
	for _, spelling := range []struct{ body, role string }{
		{`{"role":{"admin":null}}`, "admin"},
		{`["member"]`, "member"},
		{`[{"admin":null}]`, "admin"},
	} {
		send("PUT", "/api/members/"+membership, spelling.body).Expect(200)
		for _, m := range owner.Get("/api/members").Expect(200).JSON.([]any) {
			if row := m.(map[string]any); row["id"] == membership && row["role"] != spelling.role {
				t.Errorf("after %s the role is %v, want %s", spelling.body, row["role"], spelling.role)
			}
		}
	}
}

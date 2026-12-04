package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

var httpClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Client is a caller of one server: anonymous, a signed-in user acting in one
// workspace, or a bearer token.
type Client struct {
	S         *Server
	t         testing.TB
	Cookie    string // "owlee_session=..." pair, or empty
	Workspace string // sent as x-owlee-workspace when set
	Project   string // the workspace's first project
	UserID    string
	Email     string
	Password  string
	Bearer    string // sent as Authorization: Bearer when set
}

// Anon is a caller with no session.
func (s *Server) Anon() *Client { return &Client{S: s, t: s.t} }

// WithCookie is a caller that sends a raw "owlee_session=..." cookie pair.
func (s *Server) WithCookie(cookie string) *Client { return &Client{S: s, t: s.t, Cookie: cookie} }

// As returns a copy acting in another workspace.
func (c *Client) As(workspace, project string) *Client {
	cp := *c
	cp.Workspace, cp.Project = workspace, project
	return &cp
}

// WithBearer returns an anonymous copy that authenticates with a token.
func (c *Client) WithBearer(token string) *Client {
	return &Client{S: c.S, t: c.t, Bearer: token}
}

// Response is one HTTP answer with its body read.
type Response struct {
	t      testing.TB
	Method string
	Path   string
	Status int
	Header http.Header
	Body   []byte
	JSON   any
}

// Req is a fully specified request. Body is JSON-encoded unless it is
// []byte or string, which go out as is.
type Req struct {
	Method  string
	Path    string
	Body    any
	Header  map[string]string
	NoAuth  bool
	RawHost string
}

// Do sends a JSON request. body may be nil.
func (c *Client) Do(method, path string, body any) *Response {
	c.t.Helper()
	return c.Send(Req{Method: method, Path: path, Body: body})
}

func (c *Client) Get(path string) *Response    { c.t.Helper(); return c.Do("GET", path, nil) }
func (c *Client) Delete(path string) *Response { c.t.Helper(); return c.Do("DELETE", path, nil) }
func (c *Client) Post(path string, body any) *Response {
	c.t.Helper()
	return c.Do("POST", path, body)
}
func (c *Client) Put(path string, body any) *Response {
	c.t.Helper()
	return c.Do("PUT", path, body)
}

// Send sends any request.
func (c *Client) Send(r Req) *Response {
	c.t.Helper()
	var reader io.Reader
	contentType := ""
	switch b := r.Body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(b)
	case string:
		reader = strings.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			c.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
		contentType = "application/json"
	}
	url := r.Path
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		url = c.S.URL + r.Path
	}
	req, err := http.NewRequest(r.Method, url, reader)
	if err != nil {
		c.t.Fatal(err)
	}
	if r.RawHost != "" {
		req.Host = r.RawHost
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if !r.NoAuth {
		if c.Cookie != "" {
			req.Header.Set("Cookie", c.Cookie)
		}
		if c.Workspace != "" {
			req.Header.Set("x-owlee-workspace", c.Workspace)
		}
		if c.Bearer != "" {
			req.Header.Set("Authorization", "Bearer "+c.Bearer)
		}
	}
	for k, v := range r.Header {
		if v == "" {
			req.Header.Del(k)
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", r.Method, r.Path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	out := &Response{t: c.t, Method: r.Method, Path: r.Path, Status: resp.StatusCode, Header: resp.Header, Body: data}
	if len(data) > 0 {
		var v any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if dec.Decode(&v) == nil {
			out.JSON = v
		}
	}
	return out
}

// Expect fails the test unless the status matches. It returns r for chaining.
func (r *Response) Expect(status int) *Response {
	r.t.Helper()
	if r.Status != status {
		r.t.Fatalf("%s %s: status %d, want %d\n%s", r.Method, r.Path, r.Status, status, truncate(r.Body))
	}
	return r
}

// Cookie returns the "name=value" pair the response set, or "".
func (r *Response) Cookie(name string) string {
	for _, line := range r.Header.Values("Set-Cookie") {
		pair := strings.SplitN(line, ";", 2)[0]
		if strings.HasPrefix(pair, name+"=") {
			return pair
		}
	}
	return ""
}

// SetCookieLine returns the full Set-Cookie header for name, or "".
func (r *Response) SetCookieLine(name string) string {
	for _, line := range r.Header.Values("Set-Cookie") {
		if strings.HasPrefix(line, name+"=") {
			return line
		}
	}
	return ""
}

// Text is the body as a string.
func (r *Response) Text() string { return string(r.Body) }

// At reads a dotted path such as "workspaces.0.id" from the JSON body.
// A missing key yields nil.
func (r *Response) At(path string) any { return At(r.JSON, path) }

// Str reads a string at path and fails when it is not a string.
func (r *Response) Str(path string) string {
	r.t.Helper()
	v, ok := r.At(path).(string)
	if !ok {
		r.t.Fatalf("%s %s: %q is %#v, not a string\n%s", r.Method, r.Path, path, r.At(path), truncate(r.Body))
	}
	return v
}

// Num reads a number at path.
func (r *Response) Num(path string) float64 {
	r.t.Helper()
	n, ok := r.At(path).(json.Number)
	if !ok {
		r.t.Fatalf("%s %s: %q is %#v, not a number\n%s", r.Method, r.Path, path, r.At(path), truncate(r.Body))
	}
	f, _ := n.Float64()
	return f
}

// Len is the length of the array at path ("" for the root).
func (r *Response) Len(path string) int {
	r.t.Helper()
	a, ok := r.At(path).([]any)
	if !ok {
		r.t.Fatalf("%s %s: %q is %#v, not an array\n%s", r.Method, r.Path, path, r.At(path), truncate(r.Body))
	}
	return len(a)
}

// Eq asserts that the value at path equals want after JSON normalization:
// numbers compare by value, and want may be any JSON-encodable value.
func (r *Response) Eq(path string, want any) *Response {
	r.t.Helper()
	got := r.At(path)
	if !JSONEqual(got, want) {
		r.t.Fatalf("%s %s: %q = %s, want %s\n%s", r.Method, r.Path, path, Show(got), Show(want), truncate(r.Body))
	}
	return r
}

// Has asserts that the key at path exists (it may be null).
func (r *Response) Has(path string) *Response {
	r.t.Helper()
	if !Exists(r.JSON, path) {
		r.t.Fatalf("%s %s: %q is missing\n%s", r.Method, r.Path, path, truncate(r.Body))
	}
	return r
}

// Missing asserts that the key at path does not exist.
func (r *Response) Missing(path string) *Response {
	r.t.Helper()
	if Exists(r.JSON, path) {
		r.t.Fatalf("%s %s: %q should be absent, is %s\n%s", r.Method, r.Path, path, Show(r.At(path)), truncate(r.Body))
	}
	return r
}

// Problem asserts the status and the error "code" field.
func (r *Response) Problem(status int, code string) *Response {
	r.t.Helper()
	r.Expect(status)
	if code != "" {
		r.Eq("code", code)
	}
	return r
}

// At reads a dotted path from decoded JSON. Integer segments index arrays.
func At(v any, path string) any {
	if path == "" {
		return v
	}
	for _, part := range strings.Split(path, ".") {
		switch node := v.(type) {
		case map[string]any:
			v = node[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(node) {
				return nil
			}
			v = node[i]
		default:
			return nil
		}
	}
	return v
}

// Exists reports whether the dotted path names a present key or index.
func Exists(v any, path string) bool {
	parts := strings.Split(path, ".")
	for i, part := range parts {
		switch node := v.(type) {
		case map[string]any:
			next, ok := node[part]
			if !ok {
				return false
			}
			v = next
		case []any:
			idx, err := strconv.Atoi(part)
			if err != nil || idx < 0 || idx >= len(node) {
				return false
			}
			v = node[idx]
		default:
			return false
		}
		_ = i
	}
	return true
}

// JSONEqual compares two values as JSON documents.
func JSONEqual(a, b any) bool {
	return Show(normalize(a)) == Show(normalize(b))
}

func normalize(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&out) != nil {
		return v
	}
	return canonNumbers(out)
}

func canonNumbers(v any) any {
	switch node := v.(type) {
	case json.Number:
		f, err := node.Float64()
		if err != nil {
			return node.String()
		}
		return f
	case map[string]any:
		for k, x := range node {
			node[k] = canonNumbers(x)
		}
	case []any:
		for i, x := range node {
			node[i] = canonNumbers(x)
		}
	}
	return v
}

// Show renders a value as compact JSON for messages.
func Show(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%#v", v)
	}
	return string(data)
}

func truncate(b []byte) string {
	if len(b) > 2000 {
		return string(b[:2000]) + "..."
	}
	return string(b)
}

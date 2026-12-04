package workspaces

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coollabsio/owlee/conformance/harness"
)

func names(t *testing.T, r *harness.Response) []string {
	t.Helper()
	out := []string{}
	for i := 0; i < r.Len(""); i++ {
		out = append(out, r.Str(itoa(i)+".name"))
	}
	return out
}

func eqStrings(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") || len(got) != len(want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

// tokenOf is the link token in an invitation's url, which must sit under
// the public origin.
func tokenOf(t *testing.T, s *harness.Server, invitation *harness.Response) string {
	t.Helper()
	url := invitation.Str("url")
	prefix := s.EnvValue("OWLEE_PUBLIC_ORIGIN") + "/invite/"
	if !strings.HasPrefix(url, prefix) || len(url) == len(prefix) {
		t.Fatalf("invitation url %q is not under %q", url, prefix)
	}
	return strings.TrimPrefix(url, prefix)
}

// membershipURI finds the /api/members/{id} path of a user in admin's workspace.
func membershipURI(t *testing.T, admin *harness.Client, userID string) string {
	t.Helper()
	members := admin.Get("/api/members").Expect(200)
	for i := 0; i < members.Len(""); i++ {
		if members.At(itoa(i)+".user_id") == userID {
			return "/api/members/" + members.Str(itoa(i)+".id")
		}
	}
	t.Fatalf("user %s is not a member\n%s", userID, members.Text())
	return ""
}

// mailSink counts connections from the server's mail client. Owlee speaks
// SMTP over implicit TLS with public roots, so a local sink cannot finish the
// handshake or read the message; a connection proves only that a send began.
type mailSink struct {
	Host string
	Port int
	mu   sync.Mutex
	n    int
}

func newMailSink(t *testing.T) *mailSink {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	m := &mailSink{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			m.mu.Lock()
			m.n++
			m.mu.Unlock()
			go func() {
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				buf := make([]byte, 4096)
				_, _ = conn.Read(buf)
				conn.Close()
			}()
		}
	}()
	return m
}

func (m *mailSink) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.n
}

// waitFor polls until the sink saw want connections, then checks no more come.
func (m *mailSink) waitFor(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for m.count() < want && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	// hook: wait the mail is sent in the background after the response
	time.Sleep(300 * time.Millisecond)
	if got := m.count(); got != want {
		t.Fatalf("mail server saw %d connections, want %d", got, want)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

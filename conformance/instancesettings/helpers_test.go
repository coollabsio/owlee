package instancesettings

import (
	"net"
	"strconv"
	"sync"
	"testing"
	"time"
)

func itoa(i int) string { return strconv.Itoa(i) }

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
				_, _ = conn.Read(make([]byte, 4096))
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

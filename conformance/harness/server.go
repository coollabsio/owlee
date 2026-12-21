// Package harness starts an Owlee binary as a subprocess and drives it over
// HTTP and its CLI, so the same tests judge any implementation.
package harness

import (
	"bufio"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

// Server is one running Owlee process with its own database.
type Server struct {
	t      testing.TB
	Bin    string
	URL    string
	Port   int
	Dir    string
	DBPath string
	DBURL  string
	env    map[string]string

	originFixed bool

	mu         sync.Mutex
	logs       strings.Builder
	setupToken string
	cmd        *exec.Cmd
	exited     chan struct{}
	db         *sql.DB
	owner      *Client
}

// Option changes the environment of a server before it starts.
type Option func(env map[string]string)

// Env sets one environment variable on the server and on its CLI calls.
func Env(name, value string) Option {
	return func(env map[string]string) { env[name] = value }
}

// Production runs with OWLEE_ENV=production, a fixed app key, and the
// default password hash memory, because production refuses less.
func Production() Option {
	return func(env map[string]string) {
		env["OWLEE_ENV"] = "production"
		delete(env, "OWLEE_ARGON_MEMORY_KIB")
		env["OWLEE_APP_KEY"] = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	}
}

// Bin is the binary under test, from OWLEE_BIN.
func Bin(t testing.TB) string {
	t.Helper()
	bin := os.Getenv("OWLEE_BIN")
	if bin == "" {
		t.Fatal("OWLEE_BIN is not set; point it at the owlee binary under test")
	}
	abs, err := filepath.Abs(bin)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// Start launches a fresh server and waits for /api/health/ready.
// The process stops and its database is dropped when the test ends.
func Start(t testing.TB, opts ...Option) *Server {
	t.Helper()
	s := &Server{t: t, Bin: Bin(t), Dir: t.TempDir()}
	s.env = map[string]string{
		"OWLEE_ENV":                    "development",
		"OWLEE_BIND":                   "127.0.0.1",
		"OWLEE_ARGON_MEMORY_KIB":       "32",
		"OWLEE_CONNECTIVITY_TARGETS":   "off",
		"OWLEE_ALLOW_PRIVATE_WEBHOOKS": "true",
		// Tests do not ask the CDN for the latest release.
		"OWLEE_UPDATE_CHECK": "false",
		"OWLEE_LOG":          "warn",
	}
	s.DBPath = filepath.Join(s.Dir, "owlee.sqlite")
	s.env["OWLEE_DATABASE_PATH"] = s.DBPath
	if pg := os.Getenv("OWLEE_TEST_POSTGRES_URL"); pg != "" {
		s.DBURL = freshPostgres(t, pg)
		s.env["OWLEE_DATABASE_URL"] = s.DBURL
	}
	for _, opt := range opts {
		opt(s.env)
	}
	_, s.originFixed = s.env["OWLEE_PUBLIC_ORIGIN"]
	t.Cleanup(s.Stop)
	s.Restart()
	return s
}

// Postgres reports whether the server runs on Postgres.
func (s *Server) Postgres() bool { return s.DBURL != "" }

// Backend is the database name /api/meta and /api/health/ready report.
func (s *Server) Backend() string {
	if s.Postgres() {
		return "postgres"
	}
	return "sqlite"
}

// SetupToken is the token from the "Initial setup URL" line of the current start.
// The line can reach the log reader after /api/health/ready answers, so wait briefly.
func (s *Server) SetupToken() string {
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		token := s.setupToken
		s.mu.Unlock()
		if token != "" || time.Now().After(deadline) {
			return token
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Logs is everything the process wrote to stdout and stderr so far.
func (s *Server) Logs() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logs.String()
}

// PID is the process id of the running server, or 0 when it is stopped.
func (s *Server) PID() int {
	if s.cmd == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

// EnvValue returns the value the server was started with.
func (s *Server) EnvValue(name string) string { return s.env[name] }

// SetEnv changes the environment for the next Restart and CLI calls.
func (s *Server) SetEnv(name, value string) { s.env[name] = value }

var setupLine = regexp.MustCompile(`Initial setup URL: (\S+)`)

// Restart starts the process again on a new port with the same database.
// Call Stop first when it is running.
func (s *Server) Restart() {
	s.t.Helper()
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		port := freePort(s.t)
		s.Port = port
		s.URL = fmt.Sprintf("http://127.0.0.1:%d", port)
		s.env["OWLEE_PORT"] = fmt.Sprint(port)
		if !s.originFixed {
			s.env["OWLEE_PUBLIC_ORIGIN"] = s.URL
		}
		if lastErr = s.spawn(); lastErr == nil {
			return
		}
	}
	s.t.Fatalf("owlee did not become ready: %v\n--- logs ---\n%s", lastErr, s.Logs())
}

func (s *Server) spawn() error {
	cmd := exec.Command(s.Bin, "serve")
	cmd.Env = s.environ()
	cmd.Dir = s.Dir
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	s.mu.Lock()
	s.setupToken = ""
	s.mu.Unlock()
	exited := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			s.mu.Lock()
			s.logs.WriteString(line + "\n")
			if m := setupLine.FindStringSubmatch(line); m != nil {
				if u, err := url.Parse(m[1]); err == nil {
					s.setupToken = u.Query().Get("token")
				}
			}
			s.mu.Unlock()
		}
		_, _ = io.Copy(io.Discard, out)
		_ = cmd.Wait()
		close(exited)
	}()
	s.cmd, s.exited = cmd, exited
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			s.cmd = nil
			return fmt.Errorf("process exited")
		default:
		}
		if r, err := httpClient.Get(s.URL + "/api/health/ready"); err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				if listensOn(cmd.Process.Pid, s.Port) {
					return nil
				}
				s.Stop()
				return fmt.Errorf("another process answers on port %d", s.Port)
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	s.Stop()
	return fmt.Errorf("timed out waiting for /api/health/ready")
}

// Stop ends the process with SIGTERM and waits for it to exit.
func (s *Server) Stop() {
	if s.cmd == nil {
		return
	}
	_ = s.cmd.Process.Signal(os.Interrupt)
	select {
	case <-s.exited:
	case <-time.After(10 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.exited
	}
	s.cmd = nil
	if s.t.Failed() {
		s.t.Logf("--- owlee logs ---\n%s", s.Logs())
	}
}

func (s *Server) environ() []string {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.Dir}
	for k, v := range s.env {
		env = append(env, k+"="+v)
	}
	return env
}

// CLIResult is the outcome of one CLI run.
type CLIResult struct {
	Stdout string
	Stderr string
	Code   int
}

// CLI runs the binary with the server's environment. On SQLite most commands
// refuse while the server runs, so Stop it first.
func (s *Server) CLI(stdin string, args ...string) CLIResult {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Bin, args...)
	cmd.Env = s.environ()
	cmd.Dir = s.Dir
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		s.t.Fatalf("run %v: %v", args, err)
	}
	return CLIResult{Stdout: stdout.String(), Stderr: stderr.String(), Code: code}
}

// DB opens the server's database for direct SQL. Placeholders are $1, $2.
// Use it only where no HTTP or CLI path exists, and say so in the test.
func (s *Server) DB() *sql.DB {
	s.t.Helper()
	if s.db != nil {
		return s.db
	}
	var db *sql.DB
	var err error
	if s.Postgres() {
		db, err = sql.Open("pgx", s.DBURL)
	} else {
		db, err = sql.Open("sqlite", "file:"+s.DBPath+"?_pragma=busy_timeout(5000)")
	}
	if err != nil {
		s.t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	s.db = db
	s.t.Cleanup(func() { db.Close() })
	return db
}

// Exec runs one statement on the server's database.
func (s *Server) Exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.DB().Exec(query, args...); err != nil {
		s.t.Fatalf("exec %q: %v", query, err)
	}
}

// freePort picks a free port below the kernel's ephemeral range (32768+),
// so httptest servers and outgoing connections never take it in between.
func freePort(t testing.TB) int {
	t.Helper()
	for i := 0; i < 100; i++ {
		port := 20000 + mrand.IntN(12000)
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		l.Close()
		return port
	}
	t.Fatal("no free port")
	return 0
}

// listensOn reports whether pid holds the listening socket on port. Two test
// processes can still pick the same port, and then the readiness probe would
// reach the other server. Off Linux there is no /proc, so it trusts the probe.
func listensOn(pid, port int) bool {
	inodes := map[string]bool{}
	found := false
	for _, table := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(table)
		if err != nil {
			continue
		}
		found = true
		for _, line := range strings.Split(string(data), "\n")[1:] {
			f := strings.Fields(line)
			if len(f) < 10 || f[3] != "0A" {
				continue
			}
			local := f[1]
			if p, err := strconv.ParseInt(local[strings.LastIndex(local, ":")+1:], 16, 32); err == nil && int(p) == port {
				inodes[f[9]] = true
			}
		}
	}
	if !found {
		return true
	}
	fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return false
	}
	for _, fd := range fds {
		target, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, fd.Name()))
		if err == nil && strings.HasPrefix(target, "socket:[") && inodes[strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")] {
			return true
		}
	}
	return false
}

// RandomHex returns n random bytes as hex.
func RandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func freshPostgres(t testing.TB, base string) string {
	t.Helper()
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := "owlee_conformance_" + RandomHex(6)
	if _, err := admin.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		admin, err := sql.Open("pgx", base)
		if err != nil {
			return
		}
		defer admin.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

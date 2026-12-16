package status

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/coollabsio/owlee/internal/app"
)

const bodyLimit = 65_536

// job is what a runner needs to probe an HTTP or TCP target.
type job struct {
	JobType         JobType
	URL             string
	Method          string
	Headers         []HeaderPair
	Body            string
	TimeoutMs       int64
	FollowRedirects bool
}

func newJob(monitor *Monitor, request *MonitorRequest) *job {
	return &job{
		JobType:         monitor.JobType,
		URL:             monitor.URL,
		Method:          monitor.Method,
		Headers:         request.Headers,
		Body:            request.Body,
		TimeoutMs:       monitor.TimeoutMs,
		FollowRedirects: monitor.FollowRedirects,
	}
}

func runProbe(ctx context.Context, clients app.HTTPClients, j *job) Probe {
	started := time.Now()
	timeout := time.Duration(max(j.TimeoutMs, 1)) * time.Millisecond
	if j.JobType == JobHTTP {
		return httpProbe(ctx, clients, j, timeout, started)
	}
	return tcpProbe(ctx, clients.Dial, j, timeout, started)
}

func isToken(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range []byte(name) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0) {
			return false
		}
	}
	return true
}

func isHeaderValue(value string) bool {
	for _, c := range []byte(value) {
		if c < 32 && c != '\t' || c == 127 {
			return false
		}
	}
	return true
}

func httpProbe(ctx context.Context, clients app.HTTPClients, j *job, timeout time.Duration, started time.Time) Probe {
	failed := func(err error) Probe {
		message := trimError(errorChain(err))
		return Probe{LatencyMs: elapsedMs(started), TransportError: &message}
	}
	client := clients.Direct
	if j.FollowRedirects {
		client = clients.Follow
	}
	method := j.Method
	if !isToken(method) {
		method = http.MethodGet
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if (method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch) && j.Body != "" {
		body = strings.NewReader(j.Body)
	}
	request, err := app.NewRequest(ctx, method, j.URL, body)
	if err != nil {
		message := trimError(err.Error())
		return Probe{LatencyMs: elapsedMs(started), TransportError: &message}
	}
	request.Header.Set("Accept", "*/*")
	for _, header := range j.Headers {
		// A header that cannot be sent is left out, and the last of two with one name wins.
		if !isToken(header.Name) || !isHeaderValue(header.Value) {
			continue
		}
		if strings.EqualFold(header.Name, "Host") {
			request.Host = header.Value
			continue
		}
		request.Header.Set(header.Name, header.Value)
	}
	response, err := client.Do(request)
	if err != nil {
		return failed(err)
	}
	defer response.Body.Close()
	statusCode := int64(response.StatusCode)
	var headers []Header
	for name, values := range response.Header {
		for _, value := range values {
			headers = append(headers, Header{Name: strings.ToLower(name), Value: strings.ToValidUTF8(value, "�")})
		}
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, bodyLimit))
	if err != nil {
		probe := failed(err)
		probe.StatusCode, probe.Headers = &statusCode, headers
		return probe
	}
	return Probe{
		StatusCode:      &statusCode,
		Headers:         headers,
		Body:            strings.ToValidUTF8(string(content), "�"),
		LatencyMs:       elapsedMs(started),
		CertificateDays: certificateDays(response.TLS, time.Now()),
	}
}

// certificateDays are the whole days until the leaf certificate expires. With
// redirects followed, the leaf is the one of the last response.
func certificateDays(state *tls.ConnectionState, now time.Time) *int64 {
	if state == nil || len(state.PeerCertificates) == 0 {
		return nil
	}
	days := int64(state.PeerCertificates[0].NotAfter.Sub(now) / (24 * time.Hour))
	return &days
}

func timedOut(timeout time.Duration) *string {
	message := fmt.Sprintf("timed out after %dms", timeout.Milliseconds())
	return &message
}

func tcpProbe(ctx context.Context, dial func(ctx context.Context, network, address string) (net.Conn, error), j *job, timeout time.Duration, started time.Time) Probe {
	host, port, ok := ParseTCPTarget(j.URL)
	if !ok {
		message := "TCP target must look like host:port."
		return Probe{TransportError: &message}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err == nil {
		conn.Close()
		return Probe{LatencyMs: elapsedMs(started)}
	}
	if ctx.Err() != nil {
		return Probe{LatencyMs: elapsedMs(started), TransportError: timedOut(timeout)}
	}
	message := trimError(ioError(err))
	return Probe{LatencyMs: elapsedMs(started), TransportError: &message}
}

type databaseKind int

const (
	databasePostgres databaseKind = iota
	databaseMySQL
	databaseRedis
)

// login is the credentials for a database probe. They exist only on the agent host.
type login struct {
	User     *string
	Password *string
	Database *string
}

// databaseProbe logs in and runs a trivial command (`SELECT 1` or `PING`), so
// a pass proves more than an open port.
func databaseProbe(ctx context.Context, kind databaseKind, target string, credentials *login, timeout time.Duration) Probe {
	started := time.Now()
	host, port, ok := ParseTCPTarget(target)
	if !ok {
		message := "Target must look like host:port."
		return Probe{TransportError: &message}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var err error
	switch kind {
	case databasePostgres:
		err = postgresPing(ctx, host, port, credentials)
	case databaseMySQL:
		err = mysqlPing(ctx, host, port, credentials)
	case databaseRedis:
		err = redisPing(ctx, host, port, credentials)
	}
	probe := Probe{LatencyMs: elapsedMs(started)}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		probe.TransportError = timedOut(timeout)
	default:
		message := trimError(ioError(err))
		probe.TransportError = &message
	}
	return probe
}

func postgresPing(ctx context.Context, host string, port uint16, credentials *login) error {
	quote := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	config, err := pgx.ParseConfig(fmt.Sprintf("host='%s' port=%d sslmode=prefer", quote.Replace(host), port))
	if err != nil {
		return err
	}
	if credentials.User != nil {
		config.User = *credentials.User
	}
	if credentials.Password != nil {
		config.Password = *credentials.Password
	}
	if credentials.Database != nil {
		config.Database = *credentials.Database
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return databaseError(err)
	}
	_, err = conn.Exec(ctx, "SELECT 1")
	conn.Close(ctx)
	return databaseError(err)
}

func databaseError(err error) error {
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) {
		return errors.New("error returned from database: " + pgError.Message)
	}
	return err
}

func redisPing(ctx context.Context, host string, port uint16, credentials *login) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		return err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	reader := bufio.NewReader(conn)
	if credentials.Password != nil {
		auth := []string{"AUTH", *credentials.Password}
		if credentials.User != nil {
			auth = []string{"AUTH", *credentials.User, *credentials.Password}
		}
		if err := redisCommand(conn, reader, auth, "+OK"); err != nil {
			return err
		}
	}
	return redisCommand(conn, reader, []string{"PING"}, "+PONG")
}

func redisCommand(conn net.Conn, reader *bufio.Reader, args []string, expected string) error {
	var request strings.Builder
	fmt.Fprintf(&request, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&request, "$%d\r\n%s\r\n", len(arg), arg)
	}
	if _, err := io.WriteString(conn, request.String()); err != nil {
		return err
	}
	reply, err := reader.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF)) {
		return err
	}
	reply = strings.TrimRightFunc(reply, unicode.IsSpace)
	if reply == expected {
		return nil
	}
	if message, isError := strings.CutPrefix(reply, "-"); isError {
		return errors.New(message)
	}
	return errors.New("unexpected reply: " + reply)
}

func elapsedMs(started time.Time) int64 { return time.Since(started).Milliseconds() }

// ioError words a network failure in the format of older stored check errors,
// because they are shown next to each other: `Connection refused (os error 111)`.
func ioError(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		text := errno.Error()
		return strings.ToUpper(text[:1]) + text[1:] + fmt.Sprintf(" (os error %d)", int(errno))
	}
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) {
		if dnsError.IsNotFound {
			return "failed to lookup address information: Name or service not known"
		}
		return "failed to lookup address information: Temporary failure in name resolution"
	}
	return err.Error()
}

// errorChain is the cause of a failed request without its URL. The URL can
// carry credentials and tokens, and stored errors are shown to members and on
// public status pages.
func errorChain(err error) string {
	var urlError *url.Error
	if errors.As(err, &urlError) {
		err = urlError.Err
	}
	var netError net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netError) && netError.Timeout() {
		return "error sending request: operation timed out"
	}
	var dnsError *net.DNSError
	if errors.As(err, &dnsError) {
		return "error sending request: client error (Connect): dns error: " + ioError(err)
	}
	// A private address is refused at name resolution, so it reads as a DNS error.
	if errors.Is(err, app.ErrPrivateAddress) {
		return "error sending request: client error (Connect): dns error: " + app.PrivateRefused
	}
	var opError *net.OpError
	var errno syscall.Errno
	if errors.As(err, &opError) && opError.Op == "dial" && errors.As(err, &errno) {
		return "error sending request: client error (Connect): tcp connect error: " + ioError(err)
	}
	return "error sending request: " + err.Error()
}

func trimError(text string) string {
	trimmed := trimChars(text, 500)
	if len(trimmed) < len(text) {
		return trimmed + "…"
	}
	return trimmed
}

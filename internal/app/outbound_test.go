package app_test

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coollabsio/owlee/internal/app"
)

func TestCheckWebhookURLReadsEverySpellingOfAnIPLiteral(t *testing.T) {
	for _, private := range []string{
		"http://１２７.０.０.１:43992/x",
		"http://127。0。0。1:43992/x",
		"http://①②⑦.0.0.1/x",
		"http://0x7f.0.0.1/x",
		"http://0177.0.0.1/x",
		"http://127.1/x",
		"http://2130706433/x",
		"http://127.0.0.1./x",
		"http://１６９.２５４.１６９.２５４/latest",
		"http://[::ffff:127.0.0.1]/x",
	} {
		if err := app.CheckWebhookURL(private); err == nil || err.Error() != app.PrivateRefused {
			t.Errorf("%s: %v", private, err)
		}
	}
	for _, allowed := range []string{
		"http://１.１.１.１/x",
		"http://0x08080808/x",
		"https://hooks.example.com/x",
		"https://bücher.example/x",
		"http://1.2.3.4.5/x",
		"http://10.0.0.1x/x",
	} {
		if err := app.CheckWebhookURL(allowed); err != nil {
			t.Errorf("%s: %v", allowed, err)
		}
	}
}

func TestTheWebhookClientDialsNoPrivateAddress(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	port := server.URL[strings.LastIndexByte(server.URL, ':'):]
	client := app.NewHTTPClients().Webhook
	for _, host := range []string{"127.0.0.1", "１２７.０.０.１", "127。0。0。1", "①②⑦.0.0.1", "localhost"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+host+port+"/hook", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Do(request)
		cancel()
		if err == nil {
			response.Body.Close()
			t.Errorf("%s: the request went out", host)
			continue
		}
		if !strings.Contains(err.Error(), app.PrivateRefused) {
			t.Errorf("%s: %v", host, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("%d requests reached loopback", hits.Load())
	}
}

func TestThePrivateWebhookClientDialsNoMetadataAddress(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer server.Close()
	port := server.URL[strings.LastIndexByte(server.URL, ':'):]
	client := app.NewHTTPClients().PrivateWebhook
	post := func(host string) (*http.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+host+port+"/hook", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		return client.Do(request)
	}
	for _, host := range []string{"169.254.169.254", "[fd00:ec2::254]", "100.100.100.200", "[::ffff:169.254.169.254]", "[64:ff9b::a9fe:a9fe]", "[fe80::1]", "0.0.0.0"} {
		response, err := post(host)
		if err == nil {
			response.Body.Close()
			t.Errorf("%s: the request went out", host)
			continue
		}
		if !strings.Contains(err.Error(), "is not allowed for webhooks") {
			t.Errorf("%s: %v", host, err)
		}
	}
	for _, host := range []string{"127.0.0.1", "localhost"} {
		response, err := post(host)
		if err != nil {
			t.Errorf("%s: %v", host, err)
			continue
		}
		response.Body.Close()
	}
	if hits.Load() != 2 {
		t.Fatalf("%d requests reached loopback, want 2", hits.Load())
	}
}

func TestAddressesThatCarryAnIPv4AddressAreAsPublicAsThatAddress(t *testing.T) {
	for _, private := range []string{
		"64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe", "64:ff9b:1::1",
		"2002:7f00:1::1", "2002:c0a8:101::", "2002:a00:1::5",
		"::127.0.0.1", "::10.0.0.1", "::169.254.169.254",
	} {
		if app.IsPublic(netip.MustParseAddr(private)) {
			t.Errorf("%s is not public", private)
		}
	}
	for _, public := range []string{"64:ff9b::808:808", "2002:808:808::1", "2606:4700:4700::1111", "2001:4860:4860::8888"} {
		if !app.IsPublic(netip.MustParseAddr(public)) {
			t.Errorf("%s is public", public)
		}
	}
	if err := app.CheckWebhookURL("http://[64:ff9b::7f00:1]/x"); err == nil {
		t.Error("a NAT64 spelling of loopback passed")
	}
}

type seenHeaders struct{ authorization, cookie, proxy, apiKey string }

func seen(r *http.Request) seenHeaders {
	return seenHeaders{r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("Proxy-Authorization"), r.Header.Get("X-Api-Key")}
}

func TestRedirectsToAnotherOriginCarryNoCredentials(t *testing.T) {
	var atFirstHop, atLastHop, atSameOrigin seenHeaders
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/first" {
			atFirstHop = seen(r)
			http.Redirect(w, r, "/last", http.StatusFound)
			return
		}
		atLastHop = seen(r)
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/away":
			http.Redirect(w, r, other.URL+"/first", http.StatusFound)
		case "/stay":
			http.Redirect(w, r, "/here", http.StatusFound)
		default:
			atSameOrigin = seen(r)
		}
	}))
	defer origin.Close()

	get := func(path string) {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, origin.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer secret")
		request.Header.Set("Cookie", "sid=secret")
		request.Header.Set("Proxy-Authorization", "Basic secret")
		request.Header.Set("X-Api-Key", "kept")
		response, err := app.NewHTTPClients().Follow.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
	}
	// The two servers differ in the port only.
	get("/away")
	stripped := seenHeaders{apiKey: "kept"}
	if atFirstHop != stripped {
		t.Errorf("the other origin got %+v", atFirstHop)
	}
	if atLastHop != stripped {
		t.Errorf("the hop after the other origin got %+v", atLastHop)
	}
	get("/stay")
	if want := (seenHeaders{"Bearer secret", "sid=secret", "Basic secret", "kept"}); atSameOrigin != want {
		t.Errorf("a redirect inside one origin got %+v", atSameOrigin)
	}
}

type recordHandler struct {
	slog.Handler
	records chan slog.Record
}

func (h recordHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h recordHandler) Handle(_ context.Context, record slog.Record) error {
	h.records <- record
	return nil
}

func TestGoLogsAPanicAndKeepsTheProcess(t *testing.T) {
	records := make(chan slog.Record, 1)
	previous := slog.Default()
	slog.SetDefault(slog.New(recordHandler{slog.DiscardHandler, records}))
	defer slog.SetDefault(previous)

	app.Go("exploding work", func() { panic("boom") })
	select {
	case record := <-records:
		attrs := map[string]string{}
		record.Attrs(func(attr slog.Attr) bool {
			attrs[attr.Key] = attr.Value.String()
			return true
		})
		if record.Level != slog.LevelError || attrs["task"] != "exploding work" || attrs["panic"] != "boom" ||
			!strings.Contains(attrs["stack"], "TestGoLogsAPanicAndKeepsTheProcess") {
			t.Fatalf("%s %v", record.Message, attrs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the panic was not logged")
	}
}

func TestDetachedOutlivesItsCallerAndEndsAtItsLimit(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	detached, cancel := app.Detached(parent, 50*time.Millisecond)
	defer cancel()
	cancelParent()
	if err := detached.Err(); err != nil {
		t.Fatalf("ended with its caller: %v", err)
	}
	select {
	case <-detached.Done():
		if detached.Err() != context.DeadlineExceeded {
			t.Fatalf("ended with %v", detached.Err())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not end at its limit")
	}
}

// The expected values are what a parser of the URL standard gives.
func TestParseURLReadsURLsAsTheURLStandardDoes(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.1:45231/ok":                    "http://127.0.0.1:45231/ok",
		"http://0x7f.0.0.1:45231/":                 "http://127.0.0.1:45231/",
		"http://2130706433:45231/":                 "http://127.0.0.1:45231/",
		"http://0300.0250.1.1/":                    "http://192.168.1.1/",
		"http://h:45231/ok?a=b c":                  "http://h:45231/ok?a=b%20c",
		"http://h:45231/%zz":                       "http://h:45231/%zz",
		`http://h:45231\ok`:                        "http://h:45231/ok",
		"http://127.0.0.1:045231/":                 "http://127.0.0.1:45231/",
		"http://example.com:00080/":                "http://example.com/",
		"http://bücher.de/":                        "http://xn--bcher-kva.de/",
		"http://faß.de/":                           "http://xn--fa-hia.de/",
		"http://☃.net/":                            "http://xn--n3h.net/",
		`http://example.com\x`:                     "http://example.com/x",
		"http://0x7f.1/":                           "http://127.0.0.1/",
		"http://ex%41mple.com/":                    "http://example.com/",
		"http:///x":                                "http://x/",
		"HTTP://EXAMPLE.com:80/a b/c?q=ä d#f g":    "http://example.com/a%20b/c?q=%C3%A4%20d#f%20g",
		"http://[::1]:80/":                         "http://[::1]/",
		"http://[::ffff:127.0.0.1]/":               "http://[::ffff:7f00:1]/",
		"http://h/a\"b<c>`{}|^":                    "http://h/a%22b%3Cc%3E%60%7B%7D|%5E",
		"http://h/?'\"<>`":                         "http://h/?%27%22%3C%3E`",
		"http://user:p@ss@h/":                      "http://user:p%40ss@h/",
		"http://h/a/./b/../c":                      "http://h/a/c",
		"http://h/%2e%2E/x":                        "http://h/x",
		"http://h//x":                              "http://h//x",
		" http://h/ ":                              "http://h/",
		"http://h\t/x":                             "http://h/x",
		"http://a.b.c./":                           "http://a.b.c./",
		"https://hooks.slack.com/services/T0/B0/x": "https://hooks.slack.com/services/T0/B0/x",
		"http://example.com:65536/":                "invalid port number",
		"http://example.com:8o/":                   "invalid port number",
		"http://":                                  "empty host",
		"http://a b/":                              "invalid international domain name",
		"http://ex ample.com/":                     "invalid international domain name",
		"http://xn--/":                             "invalid international domain name",
		"http://exa%zzmple.com/":                   "invalid international domain name",
		"http://1.2.3.4.5/":                        "invalid IPv4 address",
		"http://256.0.0.1/":                        "invalid IPv4 address",
	} {
		got := ""
		if parsed, err := app.ParseURL(raw); err != nil {
			got = err.Error()
		} else {
			got = parsed.Href(false)
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}

func TestNewRequestSendsThePathAndQueryAsTheURLStandardWritesThem(t *testing.T) {
	// A raw listener: net/http's server answers `/%zz` with 400 itself.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	seenTarget := make(chan string, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			reader := bufio.NewReader(conn)
			line, _ := reader.ReadString('\n')
			target := strings.Fields(line)[1]
			for {
				header, _ := reader.ReadString('\n')
				if host, found := strings.CutPrefix(header, "Host: "); found {
					target = strings.TrimSpace(host) + " " + target
				}
				if strings.TrimSpace(header) == "" {
					break
				}
			}
			seenTarget <- target
			io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			conn.Close()
		}
	}()
	port := listener.Addr().String()[strings.LastIndexByte(listener.Addr().String(), ':')+1:]
	for raw, want := range map[string]string{
		"http://127.1:" + port + "/ok?a=b c":   "127.0.0.1:" + port + " /ok?a=b%20c",
		"http://0x7f.0.0.1:" + port + "/%zz":   "127.0.0.1:" + port + " /%zz",
		"http://2130706433:0" + port + `\ok?`:  "127.0.0.1:" + port + " /ok?",
		"http://127.0.0.1:" + port + "/a|b%2F": "127.0.0.1:" + port + " /a|b%2F",
	} {
		request, err := app.NewRequest(context.Background(), http.MethodGet, raw, nil)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		response, err := app.NewHTTPClients().Direct.Do(request)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		response.Body.Close()
		if got := <-seenTarget; got != want {
			t.Errorf("%s: got %q, want %q", raw, got, want)
		}
	}
	if _, err := app.NewRequest(context.Background(), http.MethodGet, "http://", nil); err == nil || err.Error() != "builder error: empty host" {
		t.Errorf("http://: %v", err)
	}
}

func TestMonitorsNeverReachCloudMetadataAddresses(t *testing.T) {
	for _, refused := range []string{
		"169.254.169.254", "169.254.170.2", "100.100.100.200", "fe80::1", "fe80::1%eth0", "fd00:ec2::254",
		"::ffff:169.254.169.254", "::ffff:100.100.100.200",
		"64:ff9b::a9fe:a9fe", "64:ff9b::6464:64c8",
		"2002:a9fe:a9fe::", "2002:6464:64c8::1",
		"::169.254.169.254", "0.0.0.0", "::", "224.0.0.1", "ff02::1",
	} {
		for _, privateTargets := range []bool{true, false} {
			if app.MonitorAddress(netip.MustParseAddr(refused), privateTargets) == nil {
				t.Errorf("%s passed with private targets %v", refused, privateTargets)
			}
		}
	}
	for _, private := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.1", "100.64.0.1", "::1", "fd00::1", "64:ff9b::7f00:1"} {
		addr := netip.MustParseAddr(private)
		if err := app.MonitorAddress(addr, true); err != nil {
			t.Errorf("%s with private targets: %v", private, err)
		}
		if app.MonitorAddress(addr, false) == nil {
			t.Errorf("%s passed without private targets", private)
		}
	}
	if err := app.MonitorAddress(netip.MustParseAddr("8.8.8.8"), false); err != nil {
		t.Errorf("8.8.8.8: %v", err)
	}
}

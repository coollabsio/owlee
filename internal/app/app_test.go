package app_test

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"testing"

	"github.com/andybalholm/brotli"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

func TestDecodeBody(t *testing.T) {
	var gzipped, zlibbed bytes.Buffer
	gz := gzip.NewWriter(&gzipped)
	gz.Write([]byte("hello envelope"))
	gz.Close()
	zl := zlib.NewWriter(&zlibbed)
	zl.Write([]byte("hello envelope"))
	zl.Close()
	var brotlied bytes.Buffer
	br := brotli.NewWriter(&brotlied)
	br.Write([]byte("hello envelope"))
	br.Close()
	rawDeflate := zlibbed.Bytes()[2 : zlibbed.Len()-4]
	for name, c := range map[string]struct {
		encoding string
		body     []byte
	}{
		"gzip": {"gzip", gzipped.Bytes()}, "sniffed gzip": {"", gzipped.Bytes()}, "x-gzip list": {"X-GZIP, identity", gzipped.Bytes()},
		"zlib": {"deflate", zlibbed.Bytes()}, "raw deflate": {"deflate", rawDeflate}, "plain": {"", []byte("hello envelope")},
		"brotli": {"br", brotlied.Bytes()},
	} {
		got, err := app.DecodeBody(c.encoding, c.body, 1024)
		if err != nil || string(got) != "hello envelope" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	var bomb bytes.Buffer
	gz = gzip.NewWriter(&bomb)
	gz.Write(make([]byte, 4<<20))
	gz.Close()
	if _, err := app.DecodeBody("gzip", bomb.Bytes(), 1<<20); !errors.Is(err, app.ErrBodyTooLarge) {
		t.Errorf("a body that inflates past the limit: %v", err)
	}
	if _, err := app.DecodeBody("", make([]byte, 11), 10); !errors.Is(err, app.ErrBodyTooLarge) {
		t.Errorf("a plain body over the limit: %v", err)
	}
	var brBomb bytes.Buffer
	br = brotli.NewWriter(&brBomb)
	br.Write(make([]byte, 4<<20))
	br.Close()
	if _, err := app.DecodeBody("br", brBomb.Bytes(), 1<<20); !errors.Is(err, app.ErrBodyTooLarge) {
		t.Errorf("a brotli body that inflates past the limit: %v", err)
	}
	if _, err := app.DecodeBody("zstd", nil, 10); err == nil || err.Error() != "unsupported content encoding: zstd" {
		t.Errorf("zstd: %v", err)
	}
	var decompress *app.BodyDecompressError
	if _, err := app.DecodeBody("gzip", []byte("not gzip"), 10); !errors.As(err, &decompress) {
		t.Errorf("garbage: %v", err)
	}
	if _, err := app.DecodeBody("br", []byte("{}"), 10); !errors.As(err, &decompress) {
		t.Errorf("brotli garbage: %v", err)
	}
}

func TestClientAddress(t *testing.T) {
	config := platform.DevelopmentConfig()
	config.ProxyHops = 2
	headers := http.Header{}
	headers.Add("X-Forwarded-For", "6.6.6.6, 203.0.113.9")
	headers.Add("X-Forwarded-For", "10.0.0.2")
	proxy, internet := netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("198.51.100.7")
	if got := app.ResolveClient(&config, headers, proxy); got.IP != "203.0.113.9" || got.LimitKey != "203.0.113.9" || got.Hops != 2 {
		t.Errorf("behind two trusted proxies: %+v", got)
	}
	if got := app.ResolveClient(&config, headers, internet); got.IP != "198.51.100.7" || got.Hops != 0 {
		t.Errorf("a direct visitor must not choose its address: %+v", got)
	}
	config.ProxyHops = 0
	if got := app.ResolveClient(&config, headers, proxy); got.IP != "10.0.0.1" {
		t.Errorf("zero hops: %+v", got)
	}
	if got := app.ResolveClient(&config, http.Header{}, netip.MustParseAddr("2001:db8:1:2:3:4:5:6")); got.LimitKey != "2001:db8:1:2::/64" {
		t.Errorf("an IPv6 client: %+v", got)
	}
	if got := app.ResolveClient(&config, http.Header{}, netip.MustParseAddr("::ffff:192.0.2.1")); got.LimitKey != "192.0.2.1" {
		t.Errorf("an IPv4-mapped client: %+v", got)
	}
	if got := app.ResolveClient(&config, http.Header{}, netip.Addr{}); got.IP != "0.0.0.0" || got.LimitKey != "0.0.0.0" {
		t.Errorf("no peer: %+v", got)
	}
}

func TestTokenBucket(t *testing.T) {
	bucket := app.PerMinute(60, 2)
	if !bucket.Check("a").Allowed || !bucket.Check("a").Allowed {
		t.Fatal("the burst should pass")
	}
	if denied := bucket.Check("a"); denied.Allowed || denied.RetryAfterSecs != 1 {
		t.Fatalf("got %+v, want a refusal with Retry-After 1", denied)
	}
	if !bucket.Check("b").Allowed {
		t.Fatal("another key has its own bucket")
	}
	bucket.Refund("a")
	if !bucket.Check("a").Allowed {
		t.Fatal("a refunded token should pass")
	}
	bucket.Check("a")
	bucket.Forget("a")
	if !bucket.Check("a").Allowed {
		t.Fatal("a forgotten bucket starts full")
	}
	slow := app.PerHour(3, 1)
	slow.Check("k")
	if denied := slow.Check("k"); denied.Allowed || denied.RetryAfterSecs != 1200 {
		t.Fatalf("got %+v, want Retry-After 1200", denied)
	}
}

func TestPaging(t *testing.T) {
	cursor := app.IntCursor(1764072000123, "0193-ab_c")
	if cursor.Encode() != "eyJrIjoxNzY0MDcyMDAwMTIzLCJpZCI6IjAxOTMtYWJfYyJ9" {
		t.Fatalf("cursor encodes as %s", cursor.Encode())
	}
	paging, err := app.ParsePaging(app.ParseQuery("cursor="+cursor.Encode()+"&limit=500"), 50)
	if err != nil || paging.Limit != 50 {
		t.Fatalf("got %+v, %v", paging, err)
	}
	if key, id, ok, err := paging.IntAfter(); err != nil || !ok || key != 1764072000123 || id != "0193-ab_c" {
		t.Fatalf("got %d %q %v %v", key, id, ok, err)
	}
	if _, _, _, err := paging.TextAfter(); !app.Is(err, app.KindBadRequest) {
		t.Fatalf("an int cursor on a text list: %v", err)
	}
	for _, bad := range []string{"!!", "e30", app.TextCursor("a", "has space").Encode(), string(make([]byte, 513))} {
		if _, err := app.ParsePaging(app.ParseQuery("cursor="+url.QueryEscape(bad)), 50); !app.Is(err, app.KindBadRequest) {
			t.Errorf("cursor %q: %v", bad, err)
		}
	}
	if first, err := app.ParsePaging(app.ParseQuery("cursor=&limit=0"), 50); err != nil || first.After != nil || first.Limit != 1 {
		t.Fatalf("got %+v, %v", first, err)
	}
	two := app.Paging{Limit: 2}
	page := app.Finish(two, []int64{7, 8, 9}, func(row int64) app.Cursor { return app.IntCursor(row, "x") })
	if len(page.Items) != 2 || page.NextCursor == nil || *page.NextCursor != app.IntCursor(8, "x").Encode() {
		t.Fatalf("got %+v", page)
	}
	if last := app.Finish(two, []int64{7, 8}, func(row int64) app.Cursor { return app.IntCursor(row, "x") }); last.NextCursor != nil {
		t.Fatal("the last page has no next cursor")
	}
}

func TestWebhookAddresses(t *testing.T) {
	for _, private := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "198.18.0.1", "::1", "fd00::1", "fe80::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1"} {
		if app.IsPublic(netip.MustParseAddr(private)) {
			t.Errorf("%s is not public", private)
		}
	}
	for _, public := range []string{"1.1.1.1", "93.184.216.34", "2606:4700:4700::1111"} {
		if !app.IsPublic(netip.MustParseAddr(public)) {
			t.Errorf("%s is public", public)
		}
	}
	if err := app.CheckWebhookURL("http://169.254.169.254/latest"); err == nil || err.Error() != app.PrivateRefused {
		t.Errorf("metadata address: %v", err)
	}
	if err := app.CheckWebhookURL("http://[::1]:8080/hook"); err == nil {
		t.Error("IPv6 loopback literal passed")
	}
	if err := app.CheckWebhookURL("https://hooks.example.com/x"); err != nil {
		t.Errorf("a host name is checked when it is dialed: %v", err)
	}
}

func TestBearerTakesTheSchemeInAnyCase(t *testing.T) {
	for value, want := range map[string]string{
		"Bearer abc":    "abc",
		"bearer abc":    "abc",
		"BEARER  abc ":  "abc",
		"Bearer ":       "",
		"Bearer":        "",
		"Basic abc":     "",
		"Bearer ab\x01": "",
	} {
		got := ""
		if token, ok := app.BearerToken(http.Header{"Authorization": {value}}); ok {
			got = token
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", value, got, want)
		}
	}
}

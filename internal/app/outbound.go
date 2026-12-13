package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	weburl "github.com/nationallibraryofnorway/whatwg-url/url"
	"golang.org/x/net/idna"

	"github.com/coollabsio/owlee/internal/platform"
)

// Notification webhooks must stay away from addresses inside the server's
// network: a member who saves a webhook URL chooses where this server sends a
// POST. IP literals are refused when the URL is saved, by CheckWebhookURL.
// The Webhook client dials only public addresses, whatever the host was, so
// the address that is checked is the address that is dialed.
// With OWLEE_ALLOW_PRIVATE_WEBHOOKS, the PrivateWebhook client dials private
// addresses, but still none that [MonitorAddress] refuses for monitors.
// Monitors are not covered: checking internal targets is their job. They have
// their own, narrower refusal in [MonitorAddress].

const PrivateRefused = "This URL points to a private or local address. Set OWLEE_ALLOW_PRIVATE_WEBHOOKS=true to allow it."

// CheckWebhookURL is an error when the URL host is an IP literal that is not public.
func CheckWebhookURL(raw string) error {
	parsed, err := ParseURL(raw)
	if err != nil {
		return nil
	}
	addr, err := netip.ParseAddr(strings.Trim(parsed.Hostname(), "[]"))
	if err != nil || IsPublic(addr) {
		return nil
	}
	return ErrPrivateAddress
}

// ErrPrivateAddress is the refusal of a webhook to a private or local address.
var ErrPrivateAddress = errors.New(PrivateRefused)

// RefusedWebhookAddressError is the refusal of a webhook to an address that
// no setting allows, such as a cloud metadata address.
type RefusedWebhookAddressError struct{ Addr netip.Addr }

func (e *RefusedWebhookAddressError) Error() string {
	return "the address " + e.Addr.String() + " is not allowed for webhooks"
}

// A check that this server runs may not reach link-local addresses and the
// other addresses where clouds serve instance metadata and credentials, nor
// unspecified and multicast addresses, also when an IPv6 address carries the
// IPv4 address. Loopback and private addresses are allowed only in
// development: in production, an agent checks targets in a private network.

// The instance metadata services outside link-local: AWS over IPv6, and Alibaba Cloud.
var (
	awsMetadataV6     = netip.MustParseAddr("fd00:ec2::254")
	alibabaMetadataV4 = netip.MustParseAddr("100.100.100.200")
)

// RefusedAddressError is the refusal of a check that this server runs to an address.
type RefusedAddressError struct{ Addr netip.Addr }

func (e *RefusedAddressError) Error() string {
	return "the address " + e.Addr.String() + " is not allowed for monitors"
}

// MonitorAddress is a [RefusedAddressError] when a check that this server runs
// may not connect to addr.
func MonitorAddress(addr netip.Addr, privateTargets bool) error {
	addr = addr.Unmap().WithZone("")
	target := carriedAddr(addr)
	if target.IsLinkLocalUnicast() || target.IsUnspecified() || target.IsMulticast() ||
		target == awsMetadataV6 || target == alibabaMetadataV4 ||
		!privateTargets && !IsPublic(addr) {
		return &RefusedAddressError{Addr: addr}
	}
	return nil
}

// ParseURL reads raw as the URL standard does (https://url.spec.whatwg.org),
// as browsers do: `127.1`, `0x7f.0.0.1`,
// and `2130706433` are 127.0.0.1, `bücher.de` is `xn--bcher-kva.de`, `\` is
// `/` in an http URL, a port may have leading zeros, and spaces and other
// characters that a request line cannot carry are percent-encoded. net/url
// reads all of these differently or not at all. The error is a short text,
// such as `empty host`.
func ParseURL(raw string) (*weburl.Url, error) {
	parsed, err := weburl.Parse(raw)
	if err == nil {
		if !punycodeValid(parsed) {
			return nil, errors.New("invalid international domain name")
		}
		return parsed, nil
	}
	var parseError *weburl.ParseError
	if !errors.As(err, &parseError) || len(parseError.ValidationErrors()) == 0 {
		return nil, errors.New("relative URL without a base")
	}
	problems := parseError.ValidationErrors()
	code := string(problems[len(problems)-1].Code())
	switch {
	case code == string(weburl.CodeHostMissing):
		return nil, errors.New("empty host")
	case strings.HasPrefix(code, "port-"):
		return nil, errors.New("invalid port number")
	case strings.HasPrefix(code, "IPv6-"), strings.HasPrefix(code, "IPv4-in-IPv6-"):
		return nil, errors.New("invalid IPv6 address")
	case strings.HasPrefix(code, "IPv4-"):
		return nil, errors.New("invalid IPv4 address")
	case code == string(weburl.CodeMissingSchemeNonRelativeURL):
		return nil, errors.New("relative URL without a base")
	default:
		return nil, errors.New("invalid international domain name")
	}
}

// The domain-to-Unicode step of the URL standard (UTS 46, non-transitional).
var urlHost = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.BidiRule(), idna.CheckJoiners(true),
	idna.CheckHyphens(false), idna.StrictDomainName(false), idna.VerifyDNSLength(false))

// punycodeValid is false for a host with an `xn--` label that is no valid
// Punycode, such as `xn--` or `xn--a`. The URL parser keeps those, so
// ParseURL refuses them here.
func punycodeValid(parsed *weburl.Url) bool {
	if !parsed.IsSpecialScheme() || parsed.IsIPv4() || parsed.IsIPv6() {
		return true
	}
	for label := range strings.SplitSeq(parsed.Hostname(), ".") {
		if !strings.HasPrefix(label, "xn--") {
			continue
		}
		if decoded, err := urlHost.ToUnicode(label); err != nil || decoded == "" {
			return false
		}
	}
	return true
}

// NewRequest is an outbound request to raw, read by [ParseURL]. Its path and
// query go out exactly as the URL standard writes them, so `/%zz` stays
// `/%zz` and `a=b c` goes out as `a=b%20c`. A URL that does not parse is an
// error such as `builder error: empty host`.
func NewRequest(ctx context.Context, method, raw string, body io.Reader) (*http.Request, error) {
	parsed, err := ParseURL(raw)
	if err != nil {
		return nil, fmt.Errorf("builder error: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://placeholder/", body)
	if err != nil {
		return nil, err
	}
	request.URL = requestURL(parsed)
	request.Host = request.URL.Host
	return request, nil
}

// requestURL is parsed as net/url holds it for net/http.
func requestURL(parsed *weburl.Url) *url.URL {
	target := &url.URL{Scheme: parsed.Scheme(), Host: parsed.Host()}
	authority := parsed.Scheme() + "://" + parsed.Host()
	if username, password := parsed.Username(), parsed.Password(); username != "" || password != "" {
		authority = parsed.Scheme() + "://" + username
		if password != "" {
			authority += ":" + password
		}
		authority += "@" + parsed.Host()
		target.User = url.UserPassword(unescape(username), unescape(password))
	}
	// The path and the query, as the URL standard serialized them.
	rest := strings.TrimPrefix(parsed.Href(true), authority)
	path, query, hasQuery := strings.Cut(rest, "?")
	target.RawQuery, target.ForceQuery = query, hasQuery && query == ""
	if decoded, err := url.PathUnescape(path); err == nil {
		target.Path, target.RawPath = decoded, path
		if target.EscapedPath() == path {
			return target
		}
	}
	// net/url would write this path differently, as for `%zz` or `|`. An
	// opaque path is sent as it is; one that starts with `//` needs the host
	// before it, or it would be read as the host.
	target.Path, target.RawPath = "", ""
	target.Opaque = path
	if strings.HasPrefix(path, "//") {
		target.Opaque = "//" + parsed.Host() + path
	}
	return target
}

func unescape(text string) string {
	if decoded, err := url.PathUnescape(text); err == nil {
		return decoded
	}
	return text
}

// carriedAddr is the IPv4 address that addr reaches when it carries one:
// IPv4-mapped (::ffff:0:0/96), NAT64 (64:ff9b::/96), 6to4 (2002::/16), or
// IPv4-compatible (::/96). Otherwise it is addr, without a zone.
func carriedAddr(addr netip.Addr) netip.Addr {
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr
	}
	b := addr.As16()
	s := func(i int) uint16 { return uint16(b[2*i])<<8 | uint16(b[2*i+1]) }
	switch {
	case s(0) == 0x0064 && s(1) == 0xff9b && s(2) == 0 && s(3) == 0 && s(4) == 0 && s(5) == 0:
		return netip.AddrFrom4([4]byte(b[12:16]))
	case s(0) == 0x2002:
		return netip.AddrFrom4([4]byte(b[2:6]))
	case s(0) == 0 && s(1) == 0 && s(2) == 0 && s(3) == 0 && s(4) == 0 && s(5) == 0:
		return netip.AddrFrom4([4]byte(b[12:16]))
	}
	return addr
}

func IsPublic(addr netip.Addr) bool {
	addr = carriedAddr(addr)
	if addr.Is4() {
		b := addr.As4()
		return !(addr.IsUnspecified() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
			b == [4]byte{255, 255, 255, 255} ||
			(b[0] == 192 && b[1] == 0 && b[2] == 2) || (b[0] == 198 && b[1] == 51 && b[2] == 100) || (b[0] == 203 && b[1] == 0 && b[2] == 113) ||
			addr.IsMulticast() ||
			b[0] == 0 || b[0] >= 240 ||
			(b[0] == 100 && b[1]&0xc0 == 64) ||
			(b[0] == 192 && b[1] == 0 && b[2] == 0) ||
			(b[0] == 198 && b[1]&0xfe == 18))
	}
	b := addr.As16()
	s := func(i int) uint16 { return uint16(b[2*i])<<8 | uint16(b[2*i+1]) }
	return !(addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() ||
		s(0)&0xfe00 == 0xfc00 ||
		s(0)&0xffc0 == 0xfe80 ||
		s(0)&0xffc0 == 0xfec0 ||
		(s(0) == 0x2001 && s(1) == 0x0db8) ||
		(s(0) == 0x2001 && s(1) == 0) ||
		(s(0) == 0x0064 && s(1) == 0xff9b && s(2) == 1) ||
		(s(0) == 0x0100 && s(1) == 0 && s(2) == 0 && s(3) == 0))
}

// HTTPClients are the outbound clients. None of them has a total timeout:
// callers set one per request with a context.
type HTTPClients struct {
	// Follows up to 5 redirects. Follow and Direct use the proxy of
	// HTTP_PROXY and HTTPS_PROXY, but not when they refuse addresses.
	Follow *http.Client
	// Returns a redirect response as it is.
	Direct *http.Client
	// No redirects, no proxy, and host names resolve to public addresses only.
	Webhook *http.Client
	// As Webhook, but private addresses are allowed: all but the addresses
	// that [MonitorAddress] refuses with private targets.
	PrivateWebhook *http.Client
	// The dial of Follow and Direct, for TCP checks.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

var userAgent = "Owlee/" + platform.Version

// UserAgent is the User-Agent of every outbound request.
func UserAgent() string { return userAgent }

type userAgentTransport struct{ next http.RoundTripper }

func (t userAgentTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Header.Get("User-Agent") == "" {
		request = request.Clone(request.Context())
		request.Header.Set("User-Agent", userAgent)
	}
	return t.next.RoundTrip(request)
}

// dropCredentialsAcrossOrigins removes the credential headers from a redirected
// request when any hop so far changed the scheme, the host, or the port.
// net/http alone keeps them for a subdomain and for another port,
// and it copies them from the first request again on every hop.
func dropCredentialsAcrossOrigins(next *http.Request, via []*http.Request) {
	previous := via[0].URL
	for _, hop := range append(via[1:len(via):len(via)], next) {
		if !sameTarget(previous, hop.URL) {
			for _, name := range []string{"Authorization", "Cookie", "Cookie2", "Proxy-Authorization", "Www-Authenticate"} {
				next.Header.Del(name)
			}
			return
		}
		previous = hop.URL
	}
}

func sameTarget(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// NewHTTPClients builds the clients. None asks for compression: they send no
// Accept-Encoding, so a monitor sees the body as the server sent it.
func NewHTTPClients() HTTPClients { return newHTTPClients(nil) }

// MonitorHTTPClients are the clients of the checks this server runs. Follow,
// Direct and Dial refuse the addresses that [MonitorAddress] refuses. Agents
// check from their own network and use [NewHTTPClients].
func MonitorHTTPClients(privateTargets bool) HTTPClients {
	return newHTTPClients(func(addr netip.Addr) error { return MonitorAddress(addr, privateTargets) })
}

// allowed is nil when Follow, Direct and Dial may dial any address.
func newHTTPClients(allowed func(netip.Addr) error) HTTPClients {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.DisableCompression = true
	dial := dialer.DialContext
	if allowed != nil {
		dial = guardedDial(dialer, allowed)
		base.DialContext = dial
		// Through a proxy, the guard would check only the proxy's address.
		base.Proxy = nil
	}
	webhook := base.Clone()
	webhook.Proxy = nil
	webhook.DialContext = guardedDial(dialer, func(addr netip.Addr) error {
		if !IsPublic(addr) {
			return ErrPrivateAddress
		}
		return nil
	})
	privateWebhook := webhook.Clone()
	privateWebhook.DialContext = guardedDial(dialer, func(addr netip.Addr) error {
		if MonitorAddress(addr, true) != nil {
			return &RefusedWebhookAddressError{Addr: addr.Unmap().WithZone("")}
		}
		return nil
	})
	return HTTPClients{
		Follow: &http.Client{Transport: userAgentTransport{base}, CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return errors.New("too many redirects")
			}
			dropCredentialsAcrossOrigins(next, via)
			return nil
		}},
		Direct:         &http.Client{Transport: userAgentTransport{base}, CheckRedirect: noRedirect},
		Webhook:        &http.Client{Transport: userAgentTransport{webhook}, CheckRedirect: noRedirect},
		PrivateWebhook: &http.Client{Transport: userAgentTransport{privateWebhook}, CheckRedirect: noRedirect},
		Dial:           dial,
	}
}

// guardedDial dials the first address of the host that allowed lets through.
// Every address is checked here, also an IP literal: net/http maps the host
// before it dials, and every redirect dials again, so this is the one place
// that sees the address the connection goes to.
func guardedDial(dialer *net.Dialer, allowed func(netip.Addr) error) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		var addrs []netip.Addr
		if literal, err := netip.ParseAddr(host); err == nil {
			addrs = []netip.Addr{literal}
		} else if addrs, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
			return nil, err
		}
		var lastErr error
		for _, addr := range addrs {
			if err := allowed(addr); err != nil {
				lastErr = cmp.Or(lastErr, err)
				continue
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, cmp.Or(lastErr, error(&net.DNSError{Err: "no such host", Name: host, IsNotFound: true}))
	}
}

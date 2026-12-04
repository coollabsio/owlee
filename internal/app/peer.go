package app

import (
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"

	"github.com/coollabsio/owlee/internal/platform"
)

// Client is the client address for rate limits and analytics.
//
// Forwarding headers are used only when the TCP peer is inside
// OWLEE_TRUSTED_PROXIES. Then OWLEE_PROXY_HOPS says how many proxies append to
// X-Forwarded-For, and the client is that many entries from the right. A peer
// from anywhere else is the client, so a visitor that reaches the port
// directly cannot fake its address or the Cloudflare geo headers.
type Client struct {
	IP string
	// Rate-limit key. An IPv6 client is its /64, because one host usually
	// owns the whole /64 and can rotate through it.
	LimitKey string
	// OWLEE_PROXY_HOPS when the peer is a trusted proxy, else 0.
	Hops int
}

var warnedHops sync.Once

// ClientOf resolves the client of a request from its TCP peer and headers.
func ClientOf(config *platform.Config, r *http.Request) Client {
	var peer netip.Addr
	if addrPort, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		peer = addrPort.Addr().WithZone("")
	}
	return ResolveClient(config, r.Header, peer)
}

// ResolveClient takes the zero Addr for an unknown peer.
func ResolveClient(config *platform.Config, headers http.Header, peer netip.Addr) Client {
	trusted := false
	if peer.IsValid() {
		for _, network := range config.TrustedProxies {
			if network.Contains(peer) {
				trusted = true
				break
			}
		}
	}
	if trusted && config.ProxyHops == 0 && len(headers.Values("X-Forwarded-For")) > 0 {
		warnedHops.Do(func() {
			slog.Warn("a trusted proxy sent X-Forwarded-For, but OWLEE_PROXY_HOPS is 0, so every " +
				"client behind the proxy shares one rate limit; set OWLEE_PROXY_HOPS to the " +
				"number of proxies in front of Owlee")
		})
	}
	hops := 0
	if trusted {
		hops = config.ProxyHops
	}
	addr := forwarded(headers, hops)
	if !addr.IsValid() {
		addr = peer
	}
	if !addr.IsValid() {
		return Client{IP: "0.0.0.0", LimitKey: "0.0.0.0", Hops: hops}
	}
	return Client{IP: addr.String(), LimitKey: limitKey(addr), Hops: hops}
}

// forwarded is the hops-th address from the right across every
// X-Forwarded-For line. A value that is not an IP address is ignored.
func forwarded(headers http.Header, hops int) netip.Addr {
	if hops == 0 {
		return netip.Addr{}
	}
	var entries []string
	for _, line := range headers.Values("X-Forwarded-For") {
		for _, entry := range strings.Split(line, ",") {
			entries = append(entries, strings.TrimSpace(entry))
		}
	}
	if hops > len(entries) {
		return netip.Addr{}
	}
	addr, err := netip.ParseAddr(entries[len(entries)-hops])
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}
	}
	return addr
}

func limitKey(addr netip.Addr) string {
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	network, _ := addr.Prefix(64)
	return network.Addr().String() + "/64"
}

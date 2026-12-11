package platform

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

type EnvironmentMode string

const (
	Development EnvironmentMode = "development"
	Production  EnvironmentMode = "production"
)

// GeoPrecision is the finest location saved for an analytics visit (OWLEE_ANALYTICS_GEO).
type GeoPrecision string

const (
	GeoCity    GeoPrecision = "city"
	GeoRegion  GeoPrecision = "region"
	GeoCountry GeoPrecision = "country"
	GeoOff     GeoPrecision = "off"
)

// IngestConfig holds the limits of the public ingest endpoints and the login routes.
type IngestConfig struct {
	ErrorMaxBodyBytes       int
	AnalyticsMaxBodyBytes   int
	ErrorRateProjectPerMin  uint32
	ErrorRateProjectBurst   uint32
	ErrorRateIPPerMin       uint32
	ErrorRateIPBurst        uint32
	AnalyticsRateSitePerMin uint32
	AnalyticsRateSiteBurst  uint32
	AnalyticsRateIPPerMin   uint32
	AnalyticsRateIPBurst    uint32
	// Days of monitor check results to keep.
	CheckRetentionDays     int64
	ErrorRetentionDays     int64
	AnalyticsRetentionDays int64
	// The read limit of an envelope. The `event` item keeps ErrorMaxBodyBytes.
	ReplayMaxBodyBytes int
	// The most a replay recording may inflate to.
	ReplayMaxSegmentBytes int
	// The largest artifact bundle a source map upload may assemble.
	SourcemapMaxBundleBytes int
	// The memory for built source map caches, which ingest uses to resolve frames.
	SourcemapCacheMB int
	// Days a source map file stays after its last use.
	SourcemapRetentionDays int64
	// The compressed bytes of ProGuard mappings one error app may keep.
	ProguardMaxAppBytes int
	// Token buckets of envelopes with replay items and no event. The burst is a quarter of the rate.
	ReplayRateAppPerMin uint32
	ReplayRateIPPerMin  uint32
	ReplayRetentionDays int64
	// The most an OTLP request may inflate to.
	OTLPMaxBodyBytes     int
	OTLPRateSourcePerMin uint32
	OTLPRateSourceBurst  uint32
	OTLPRateIPPerMin     uint32
	OTLPRateIPBurst      uint32
	// Log records per source per UTC day. A source's own daily_quota replaces it.
	LogDailyQuota      int64
	LogRetentionDays   int64
	SpanDailyQuota     int64
	TraceRetentionDays int64
	// Span rollups, which the service pages read after the spans are gone.
	RollupRetentionDays   int64
	ErrorKeepFirst        int64
	ErrorSampleWindowSecs int64
	// Accept localhost / 127.0.0.1 analytics origins in addition to the site domain.
	AllowLocalhost    bool
	DomainRecheckSecs int64
	// nil leaves the Settings value. Applied until the root user saves quotas.
	ErrorDailyQuota     *int64
	AnalyticsDailyQuota *int64
	LoginRateIPPerMin   uint32
	LoginRateIPBurst    uint32
	// Failed passwords per account and client address. The limit for the
	// account across all addresses is 5 times this rate and 20 times the burst.
	LoginRateAccountPerMin uint32
	LoginRateAccountBurst  uint32
	AnalyticsGeo           GeoPrecision
}

func DefaultIngestConfig() IngestConfig {
	return IngestConfig{
		ErrorMaxBodyBytes:       1024 * 1024,
		AnalyticsMaxBodyBytes:   8 * 1024,
		ErrorRateProjectPerMin:  120,
		ErrorRateProjectBurst:   30,
		ErrorRateIPPerMin:       60,
		ErrorRateIPBurst:        20,
		AnalyticsRateSitePerMin: 240,
		AnalyticsRateSiteBurst:  60,
		AnalyticsRateIPPerMin:   60,
		AnalyticsRateIPBurst:    30,
		CheckRetentionDays:      14,
		ErrorRetentionDays:      30,
		AnalyticsRetentionDays:  90,
		ReplayMaxBodyBytes:      10 * 1024 * 1024,
		ReplayMaxSegmentBytes:   64 * 1024 * 1024,
		SourcemapMaxBundleBytes: 100 * 1024 * 1024,
		SourcemapCacheMB:        128,
		SourcemapRetentionDays:  90,
		ProguardMaxAppBytes:     1024 * 1024 * 1024,
		ReplayRateAppPerMin:     1200,
		ReplayRateIPPerMin:      120,
		ReplayRetentionDays:     14,
		OTLPMaxBodyBytes:        4 * 1024 * 1024,
		OTLPRateSourcePerMin:    600,
		OTLPRateSourceBurst:     120,
		OTLPRateIPPerMin:        600,
		OTLPRateIPBurst:         120,
		LogDailyQuota:           1_000_000,
		LogRetentionDays:        7,
		SpanDailyQuota:          1_000_000,
		TraceRetentionDays:      7,
		RollupRetentionDays:     90,
		ErrorKeepFirst:          5,
		ErrorSampleWindowSecs:   3600,
		AllowLocalhost:          true,
		DomainRecheckSecs:       3600,
		LoginRateIPPerMin:       30,
		LoginRateIPBurst:        10,
		LoginRateAccountPerMin:  1,
		LoginRateAccountBurst:   5,
		AnalyticsGeo:            GeoCity,
	}
}

type SMTPConfig struct {
	Host     string
	Port     uint16
	Username *string
	Password *string
	From     string
}

// S3Config is the bucket from OWLEE_S3_*. It replaces the bucket and the
// switch saved in Admin > Storage.
type S3Config struct {
	Endpoint        string
	Region          string
	Bucket          string
	Prefix          string
	AccessKeyID     string
	SecretAccessKey string
	PathStyle       bool
	// OWLEE_S3_BLOBS, true when unset: new blobs go to the bucket. False moves them back to the database.
	Blobs bool
}

// String leaves out the secret.
func (c S3Config) String() string {
	return fmt.Sprintf("S3Config{Endpoint:%s Bucket:%s Prefix:%s}", c.Endpoint, c.Bucket, c.Prefix)
}

// AppKey is the 32-byte key that encrypts secrets saved in the database. It
// is base64 in OWLEE_APP_KEY.
type AppKey [32]byte

// DevelopmentAppKey is public, so anything sealed with it is only obscured.
var DevelopmentAppKey = func() AppKey {
	var key AppKey
	for i := range key {
		key[i] = 0x0e
	}
	return key
}()

func ParseAppKey(value string) (AppKey, error) {
	value = strings.TrimSpace(value)
	if strings.ContainsAny(value, "\r\n") {
		return AppKey{}, ErrAppKey
	}
	bytes, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(bytes) != 32 {
		return AppKey{}, ErrAppKey
	}
	return AppKey(bytes), nil
}

// String never prints the key.
func (AppKey) String() string { return "[REDACTED]" }

func (AppKey) GoString() string { return "[REDACTED]" }

func (AppKey) LogValue() slog.Value { return slog.StringValue("[REDACTED]") }

type Config struct {
	Environment  EnvironmentMode
	Bind         netip.Addr
	Port         uint16
	PublicOrigin string
	DatabasePath string
	// Empty selects SQLite at DatabasePath.
	DatabaseURL string
	OpenSignup  bool
	SMTP        *SMTPConfig
	// Nil unless OWLEE_S3_BUCKET is set.
	S3             *S3Config
	ArgonMemoryKiB uint32
	// host:port targets that prove the Owlee host itself has network. Empty disables the check.
	ConnectivityTargets []string
	// Lets notification webhooks reach loopback, private, and link-local addresses.
	AllowPrivateWebhooks bool
	// Lets the checks this server runs reach loopback and private addresses
	// (OWLEE_MONITOR_PRIVATE_TARGETS). Link-local and cloud metadata
	// addresses stay refused. Agents do not use it.
	MonitorPrivateTargets bool
	// Trusted reverse proxies in front of Owlee. 0 means the socket address is the client.
	ProxyHops int
	// Forwarding headers are used only when the TCP peer is in one of these networks.
	TrustedProxies []netip.Prefix
	// Optional MaxMind or DB-IP city database (.mmdb). Empty means none.
	GeoIPPath string
	Ingest    IngestConfig
	AppKey    AppKey
	// Asks the coolLabs CDN for the latest Owlee release (OWLEE_UPDATE_CHECK).
	UpdateCheck bool
	// The Traefik HTTP provider endpoint (OWLEE_TRAEFIK_*). Nil turns it off.
	Traefik *TraefikConfig
}

// TraefikConfig is what `GET /api/traefik` needs to give Traefik a router for
// each custom hostname that Owlee serves.
type TraefikConfig struct {
	// The bearer token that Traefik sends. Never logged.
	Token string
	// The URL at which Traefik reaches Owlee, such as http://owlee:8080.
	Upstream       string
	CertResolver   string
	HTTPEntryPoint string
	// The TLS entry point.
	HTTPSEntryPoint string
}

var (
	ErrDatabaseURL         = errors.New("OWLEE_DATABASE_URL must be a postgres:// or postgresql:// URL. SQLite is the default; set OWLEE_DATABASE_PATH to move the file")
	ErrPublicOriginMissing = errors.New("OWLEE_PUBLIC_ORIGIN is required in production. Set it to the URL people open, such as https://status.example.com")
	// The value is a secret, so the message does not repeat it.
	ErrAppKey = errors.New("OWLEE_APP_KEY must be base64 of 32 bytes. Make one with `openssl rand -base64 32`")
)

func invalid(name, value string) error { return fmt.Errorf("%s is invalid: %s", name, value) }

func DevelopmentConfig() Config {
	return Config{
		Environment:           Development,
		Bind:                  netip.AddrFrom4([4]byte{127, 0, 0, 1}),
		Port:                  43123,
		PublicOrigin:          "http://127.0.0.1:43123",
		DatabasePath:          "data/owlee.sqlite",
		ArgonMemoryKiB:        19456,
		ConnectivityTargets:   []string{"1.1.1.1:443", "8.8.8.8:443", "9.9.9.9:443"},
		AllowPrivateWebhooks:  true,
		MonitorPrivateTargets: true,
		TrustedProxies:        DefaultTrustedProxies(),
		Ingest:                DefaultIngestConfig(),
		AppKey:                DevelopmentAppKey,
		UpdateCheck:           true,
	}
}

func ConfigFromEnv() (Config, error) {
	var environment EnvironmentMode
	switch value, set := optional("OWLEE_ENV"); {
	// Unset is production, so a bare binary never runs with the public app key.
	case !set, value == "production":
		environment = Production
	case value == "development":
		environment = Development
	default:
		return Config{}, invalid("OWLEE_ENV", value)
	}
	config := DevelopmentConfig()
	config.Environment = environment
	if environment == Production {
		config.OpenSignup = false
		config.Bind = netip.IPv4Unspecified()
		config.Ingest.AllowLocalhost = false
		config.AllowPrivateWebhooks = false
		config.MonitorPrivateTargets = false
	}
	if bind, set := optional("OWLEE_BIND"); set {
		addr, err := parseIP(bind)
		if err != nil {
			return Config{}, invalid("OWLEE_BIND", bind)
		}
		config.Bind = addr
	}
	if err := envUint("OWLEE_PORT", 16, func(v uint64) { config.Port = uint16(v) }); err != nil {
		return Config{}, err
	}
	if value, set := optional("OWLEE_PUBLIC_ORIGIN"); set {
		origin, ok := parseOrigin(value)
		if !ok {
			return Config{}, fmt.Errorf("OWLEE_PUBLIC_ORIGIN must be an http:// or https:// origin with no path, such as https://status.example.com: %s", value)
		}
		config.PublicOrigin = origin
	} else {
		config.PublicOrigin = defaultOrigin(config)
	}
	if path, set := optional("OWLEE_DATABASE_PATH"); set {
		config.DatabasePath = path
	} else {
		config.DatabasePath = "data/owlee.sqlite"
	}
	if databaseURL, set := optional("OWLEE_DATABASE_URL"); set {
		if !strings.HasPrefix(databaseURL, "postgres://") && !strings.HasPrefix(databaseURL, "postgresql://") {
			return Config{}, ErrDatabaseURL
		}
		config.DatabaseURL = databaseURL
	}
	// Parsed so an existing environment still boots. Registration is the
	// instance setting in the database, not this flag.
	if err := envBool("OWLEE_OPEN_SIGNUP", &config.OpenSignup); err != nil {
		return Config{}, err
	}
	if host, set := optional("OWLEE_SMTP_HOST"); set {
		from, set := optional("OWLEE_SMTP_FROM")
		if !set {
			return Config{}, errors.New("missing OWLEE_SMTP_FROM")
		}
		smtp := &SMTPConfig{Host: host, Port: 587, From: from}
		if err := envUint("OWLEE_SMTP_PORT", 16, func(v uint64) { smtp.Port = uint16(v) }); err != nil {
			return Config{}, err
		}
		if username, set := optional("OWLEE_SMTP_USERNAME"); set {
			smtp.Username = &username
		}
		if password, set := optional("OWLEE_SMTP_PASSWORD"); set {
			smtp.Password = &password
		}
		config.SMTP = smtp
	}
	s3, err := s3FromEnv()
	if err != nil {
		return Config{}, err
	}
	config.S3 = s3
	if err := envU32("OWLEE_ARGON_MEMORY_KIB", &config.ArgonMemoryKiB); err != nil {
		return Config{}, err
	}
	targets, set, err := ConnectivityTargetsFromEnv()
	if err != nil {
		return Config{}, err
	}
	if set {
		config.ConnectivityTargets = targets
	}
	if err := envBool("OWLEE_ALLOW_PRIVATE_WEBHOOKS", &config.AllowPrivateWebhooks); err != nil {
		return Config{}, err
	}
	if err := envBool("OWLEE_MONITOR_PRIVATE_TARGETS", &config.MonitorPrivateTargets); err != nil {
		return Config{}, err
	}
	if err := envBool("OWLEE_UPDATE_CHECK", &config.UpdateCheck); err != nil {
		return Config{}, err
	}
	if err := envUint("OWLEE_PROXY_HOPS", strconv.IntSize-1, func(v uint64) { config.ProxyHops = int(v) }); err != nil {
		return Config{}, err
	}
	if networks, set := optional("OWLEE_TRUSTED_PROXIES"); set {
		parsed, ok := parseNetworks(networks)
		if !ok {
			return Config{}, invalid("OWLEE_TRUSTED_PROXIES", networks)
		}
		config.TrustedProxies = parsed
	}
	if path, set := optional("OWLEE_GEOIP_PATH"); set {
		config.GeoIPPath = path
	}
	if value, set := optional("OWLEE_APP_KEY"); set {
		key, err := ParseAppKey(value)
		if err != nil {
			return Config{}, err
		}
		config.AppKey = key
	} else if environment == Production {
		return Config{}, ErrAppKey
	} else {
		slog.Warn("OWLEE_APP_KEY is not set, so saved secrets use the public development key")
	}
	if err := applyIngestEnv(&config.Ingest); err != nil {
		return Config{}, err
	}
	traefik, err := traefikFromEnv()
	if err != nil {
		return Config{}, err
	}
	config.Traefik = traefik
	return config, nil
}

// traefikFromEnv is nil unless OWLEE_TRAEFIK_TOKEN is set. The defaults are
// the names of the Coolify proxy.
func traefikFromEnv() (*TraefikConfig, error) {
	token, set := optional("OWLEE_TRAEFIK_TOKEN")
	if !set {
		return nil, nil
	}
	// The value is a secret, so the message does not repeat it.
	if len(token) < 32 || strings.ContainsFunc(token, func(c rune) bool { return c <= ' ' || c > '~' }) {
		return nil, errors.New("OWLEE_TRAEFIK_TOKEN must be 32 or more visible ASCII characters. Make one with `openssl rand -hex 32`")
	}
	upstream, set := optional("OWLEE_TRAEFIK_UPSTREAM")
	if !set {
		return nil, errors.New("OWLEE_TRAEFIK_UPSTREAM is required with OWLEE_TRAEFIK_TOKEN. Set it to the URL at which Traefik reaches Owlee, such as http://owlee:8080")
	}
	origin, ok := parseOrigin(upstream)
	if !ok {
		return nil, fmt.Errorf("OWLEE_TRAEFIK_UPSTREAM must be an http:// or https:// URL with no path, such as http://owlee:8080: %s", upstream)
	}
	traefik := &TraefikConfig{Token: token, Upstream: origin, CertResolver: "letsencrypt", HTTPEntryPoint: "http", HTTPSEntryPoint: "https"}
	for name, value := range map[string]*string{
		"OWLEE_TRAEFIK_CERT_RESOLVER":    &traefik.CertResolver,
		"OWLEE_TRAEFIK_HTTP_ENTRYPOINT":  &traefik.HTTPEntryPoint,
		"OWLEE_TRAEFIK_HTTPS_ENTRYPOINT": &traefik.HTTPSEntryPoint,
	} {
		if text, set := optional(name); set {
			if !traefikName(text) {
				return nil, invalid(name, text)
			}
			*value = text
		}
	}
	return traefik, nil
}

// traefikName is a Traefik entry point or resolver name: letters, digits, `-` and `_`.
func traefikName(value string) bool {
	return !strings.ContainsFunc(value, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_')
	})
}

func (c *Config) ApplyListen(listen netip.AddrPort) {
	c.Bind = listen.Addr()
	c.Port = listen.Port()
}

func (c *Config) ListenAddr() netip.AddrPort { return netip.AddrPortFrom(c.Bind, c.Port) }

// CheckServeOrigin is for `serve`. In production it needs the origin that
// browsers open: the same-origin check and Secure cookies follow it. Loopback
// and plain http:// are allowed with a warning, for a test box or a LAN install.
func (c *Config) CheckServeOrigin() error {
	if c.Environment != Production {
		return nil
	}
	if _, set := optional("OWLEE_PUBLIC_ORIGIN"); !set {
		return ErrPublicOriginMissing
	}
	if originIsLoopback(c.PublicOrigin) {
		slog.Warn("OWLEE_PUBLIC_ORIGIN is a loopback address, so sign-in fails from any other host", "origin", c.PublicOrigin)
	}
	if !c.SecureCookies() {
		slog.Warn("OWLEE_PUBLIC_ORIGIN is plain http, so the session cookie is not Secure", "origin", c.PublicOrigin)
	}
	return nil
}

func (c *Config) SecureCookies() bool { return strings.HasPrefix(c.PublicOrigin, "https://") }

func (c *Config) BackendName() string {
	if c.DatabaseURL != "" {
		return "postgres"
	}
	return "sqlite"
}

func (c *Config) String() string {
	database := c.DatabasePath
	if c.DatabaseURL != "" {
		database = RedactDatabaseURL(c.DatabaseURL)
	}
	signup := "closed"
	if c.OpenSignup {
		signup = "open"
	}
	return fmt.Sprintf("env=%s listen=%s database=%s signup=%s", c.Environment, c.ListenAddr(), database, signup)
}

// DefaultTrustedProxies is loopback and the private networks: Docker,
// Traefik, and Coolify proxies live here, and a visitor from the internet does not.
func DefaultTrustedProxies() []netip.Prefix {
	networks := []string{"127.0.0.0/8", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}
	prefixes := make([]netip.Prefix, len(networks))
	for i, network := range networks {
		prefixes[i] = netip.MustParsePrefix(network)
	}
	return prefixes
}

// parseNetworks reads comma-separated CIDRs or plain addresses. `none` trusts
// no proxy. A network that holds every address (0.0.0.0/0, ::/0) is refused.
func parseNetworks(value string) ([]netip.Prefix, bool) {
	if strings.EqualFold(value, "none") {
		return []netip.Prefix{}, true
	}
	networks := []netip.Prefix{}
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		network, err := netip.ParsePrefix(part)
		if err != nil || network.Addr().Zone() != "" {
			addr, addrErr := parseIP(part)
			if addrErr != nil {
				return nil, false
			}
			network = netip.PrefixFrom(addr, addr.BitLen())
		}
		if network.Bits() <= 0 {
			return nil, false
		}
		networks = append(networks, network)
	}
	return networks, true
}

func parseIP(value string) (netip.Addr, error) {
	addr, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Addr{}, err
	}
	if addr.Zone() != "" {
		return netip.Addr{}, errors.New("zones are not accepted")
	}
	return addr, nil
}

// optional is the trimmed value of a variable that is set and not blank.
// s3FromEnv reads OWLEE_S3_*. OWLEE_S3_BUCKET turns the bucket on, and the
// other variables without it are an error, so a typo does not go unnoticed.
func s3FromEnv() (*S3Config, error) {
	bucket, set := optional("OWLEE_S3_BUCKET")
	if !set {
		for _, name := range []string{"OWLEE_S3_ENDPOINT", "OWLEE_S3_REGION", "OWLEE_S3_PREFIX", "OWLEE_S3_ACCESS_KEY_ID",
			"OWLEE_S3_SECRET_ACCESS_KEY", "OWLEE_S3_PATH_STYLE", "OWLEE_S3_BLOBS"} {
			if _, set := optional(name); set {
				return nil, fmt.Errorf("%s is set without OWLEE_S3_BUCKET", name)
			}
		}
		return nil, nil
	}
	s3 := &S3Config{Bucket: bucket, Blobs: true}
	for _, field := range []struct {
		name   string
		target *string
	}{{"OWLEE_S3_ENDPOINT", &s3.Endpoint}, {"OWLEE_S3_ACCESS_KEY_ID", &s3.AccessKeyID}, {"OWLEE_S3_SECRET_ACCESS_KEY", &s3.SecretAccessKey}} {
		value, set := optional(field.name)
		if !set {
			return nil, fmt.Errorf("missing %s, which OWLEE_S3_BUCKET needs", field.name)
		}
		*field.target = value
	}
	s3.Region, _ = optional("OWLEE_S3_REGION")
	s3.Prefix, _ = optional("OWLEE_S3_PREFIX")
	if err := envBool("OWLEE_S3_PATH_STYLE", &s3.PathStyle); err != nil {
		return nil, err
	}
	if err := envBool("OWLEE_S3_BLOBS", &s3.Blobs); err != nil {
		return nil, err
	}
	return s3, nil
}

func optional(name string) (string, bool) {
	value := strings.TrimSpace(os.Getenv(name))
	return value, value != ""
}

// ConnectivityTargetsFromEnv reads OWLEE_CONNECTIVITY_TARGETS alone, for
// `owlee agent`, which runs on hosts without the server's app key or origin.
// The bool is false when the variable is unset.
func ConnectivityTargetsFromEnv() ([]string, bool, error) {
	value, set := optional("OWLEE_CONNECTIVITY_TARGETS")
	if !set {
		return nil, false, nil
	}
	targets, ok := parseTargets(value)
	if !ok {
		return nil, false, invalid("OWLEE_CONNECTIVITY_TARGETS", value)
	}
	return targets, true, nil
}

func parseTargets(value string) ([]string, bool) {
	if value == "off" {
		return []string{}, true
	}
	targets := []string{}
	for _, target := range strings.Split(value, ",") {
		target = strings.TrimSpace(target)
		index := strings.LastIndexByte(target, ':')
		if index <= 0 {
			return nil, false
		}
		if _, err := parseUnsigned(target[index+1:], 16); err != nil {
			return nil, false
		}
		targets = append(targets, target)
	}
	return targets, true
}

// parseOrigin returns the serialized origin (https://status.example.com), as
// browsers send it in Origin: lowercase, ASCII host, no default port.
func parseOrigin(value string) (string, bool) {
	if strings.ContainsAny(value, "#\\") {
		return "", false
	}
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	bare := (scheme == "http" || scheme == "https") &&
		parsed.Opaque == "" &&
		parsed.Hostname() != "" &&
		parsed.User == nil &&
		(parsed.Path == "" || parsed.Path == "/") &&
		parsed.RawQuery == "" && !parsed.ForceQuery &&
		parsed.Fragment == ""
	if !bare {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return "", false
		}
		host = addr.String()
		if addr.Is6() {
			host = "[" + host + "]"
		}
	} else {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil || ascii == "" {
			return "", false
		}
		host = ascii
	}
	origin := scheme + "://" + host
	if port := parsed.Port(); port != "" {
		number, err := parseUnsigned(port, 16)
		if err != nil {
			return "", false
		}
		defaultPort := uint64(80)
		if scheme == "https" {
			defaultPort = 443
		}
		if number != defaultPort {
			origin += ":" + strconv.FormatUint(number, 10)
		}
	}
	return origin, true
}

func defaultOrigin(config Config) string {
	host := config.Bind.String()
	switch {
	case config.Bind.Is4() && config.Bind.IsUnspecified():
		host = "127.0.0.1"
	case config.Bind.Is6():
		host = "[" + host + "]"
	}
	return fmt.Sprintf("http://%s:%d", host, config.Port)
}

func originIsLoopback(origin string) bool {
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

func applyIngestEnv(ingest *IngestConfig) error {
	type step func() error
	size := func(name string, target *int) step {
		return func() error { return envUint(name, strconv.IntSize-1, func(v uint64) { *target = int(v) }) }
	}
	rate := func(name string, target *uint32) step {
		return func() error { return envU32(name, target) }
	}
	positive := func(name string, target *int64, floor int64) step {
		return func() error {
			value, set, err := envPositive(name)
			if err == nil && set {
				*target = max(value, floor)
			}
			return err
		}
	}
	quota := func(name string, target **int64) step {
		return func() error {
			value, set, err := envPositive(name)
			if err == nil && set {
				*target = &value
			}
			return err
		}
	}
	steps := []step{
		size("OWLEE_ERROR_MAX_BODY_BYTES", &ingest.ErrorMaxBodyBytes),
		size("OWLEE_ANALYTICS_MAX_BODY_BYTES", &ingest.AnalyticsMaxBodyBytes),
		rate("OWLEE_ERROR_RATE_PROJECT_PER_MIN", &ingest.ErrorRateProjectPerMin),
		rate("OWLEE_ERROR_RATE_PROJECT_BURST", &ingest.ErrorRateProjectBurst),
		rate("OWLEE_ERROR_RATE_IP_PER_MIN", &ingest.ErrorRateIPPerMin),
		rate("OWLEE_ERROR_RATE_IP_BURST", &ingest.ErrorRateIPBurst),
		rate("OWLEE_ANALYTICS_RATE_SITE_PER_MIN", &ingest.AnalyticsRateSitePerMin),
		rate("OWLEE_ANALYTICS_RATE_SITE_BURST", &ingest.AnalyticsRateSiteBurst),
		rate("OWLEE_ANALYTICS_RATE_IP_PER_MIN", &ingest.AnalyticsRateIPPerMin),
		rate("OWLEE_ANALYTICS_RATE_IP_BURST", &ingest.AnalyticsRateIPBurst),
		positive("OWLEE_CHECK_RETENTION_DAYS", &ingest.CheckRetentionDays, 1),
		positive("OWLEE_ERROR_RETENTION_DAYS", &ingest.ErrorRetentionDays, 1),
		positive("OWLEE_ANALYTICS_RETENTION_DAYS", &ingest.AnalyticsRetentionDays, 1),
		size("OWLEE_REPLAY_MAX_BODY_BYTES", &ingest.ReplayMaxBodyBytes),
		size("OWLEE_REPLAY_MAX_SEGMENT_BYTES", &ingest.ReplayMaxSegmentBytes),
		size("OWLEE_SOURCEMAP_MAX_BUNDLE_BYTES", &ingest.SourcemapMaxBundleBytes),
		size("OWLEE_SOURCEMAP_CACHE_MB", &ingest.SourcemapCacheMB),
		positive("OWLEE_SOURCEMAP_RETENTION_DAYS", &ingest.SourcemapRetentionDays, 1),
		size("OWLEE_PROGUARD_MAX_APP_BYTES", &ingest.ProguardMaxAppBytes),
		rate("OWLEE_REPLAY_RATE_APP_PER_MIN", &ingest.ReplayRateAppPerMin),
		rate("OWLEE_REPLAY_RATE_IP_PER_MIN", &ingest.ReplayRateIPPerMin),
		positive("OWLEE_REPLAY_RETENTION_DAYS", &ingest.ReplayRetentionDays, 1),
		size("OWLEE_OTLP_MAX_BODY_BYTES", &ingest.OTLPMaxBodyBytes),
		rate("OWLEE_OTLP_RATE_SOURCE_PER_MIN", &ingest.OTLPRateSourcePerMin),
		rate("OWLEE_OTLP_RATE_SOURCE_BURST", &ingest.OTLPRateSourceBurst),
		rate("OWLEE_OTLP_RATE_IP_PER_MIN", &ingest.OTLPRateIPPerMin),
		rate("OWLEE_OTLP_RATE_IP_BURST", &ingest.OTLPRateIPBurst),
		positive("OWLEE_LOG_DAILY_QUOTA", &ingest.LogDailyQuota, 1),
		positive("OWLEE_LOG_RETENTION_DAYS", &ingest.LogRetentionDays, 1),
		positive("OWLEE_SPAN_DAILY_QUOTA", &ingest.SpanDailyQuota, 1),
		positive("OWLEE_TRACE_RETENTION_DAYS", &ingest.TraceRetentionDays, 1),
		positive("OWLEE_ROLLUP_RETENTION_DAYS", &ingest.RollupRetentionDays, 1),
		positive("OWLEE_ERROR_KEEP_FIRST", &ingest.ErrorKeepFirst, 1),
		positive("OWLEE_ERROR_SAMPLE_WINDOW_SECS", &ingest.ErrorSampleWindowSecs, 1),
		func() error { return envBool("OWLEE_INGEST_ALLOW_LOCALHOST", &ingest.AllowLocalhost) },
		positive("OWLEE_DOMAIN_RECHECK_SECS", &ingest.DomainRecheckSecs, 60),
		quota("OWLEE_ERROR_DAILY_QUOTA", &ingest.ErrorDailyQuota),
		quota("OWLEE_ANALYTICS_DAILY_QUOTA", &ingest.AnalyticsDailyQuota),
		rate("OWLEE_LOGIN_RATE_IP_PER_MIN", &ingest.LoginRateIPPerMin),
		rate("OWLEE_LOGIN_RATE_IP_BURST", &ingest.LoginRateIPBurst),
		rate("OWLEE_LOGIN_RATE_ACCOUNT_PER_MIN", &ingest.LoginRateAccountPerMin),
		rate("OWLEE_LOGIN_RATE_ACCOUNT_BURST", &ingest.LoginRateAccountBurst),
		func() error {
			value, set := optional("OWLEE_ANALYTICS_GEO")
			if !set {
				return nil
			}
			switch precision := GeoPrecision(value); precision {
			case GeoCity, GeoRegion, GeoCountry, GeoOff:
				ingest.AnalyticsGeo = precision
				return nil
			}
			return invalid("OWLEE_ANALYTICS_GEO", value)
		},
	}
	for _, apply := range steps {
		if err := apply(); err != nil {
			return err
		}
	}
	return nil
}

// parseUnsigned accepts digits with an optional leading plus sign.
func parseUnsigned(text string, bits int) (uint64, error) {
	return strconv.ParseUint(strings.TrimPrefix(text, "+"), 10, bits)
}

func envUint(name string, bits int, set func(uint64)) error {
	value, present := optional(name)
	if !present {
		return nil
	}
	parsed, err := parseUnsigned(value, bits)
	if err != nil {
		return invalid(name, value)
	}
	set(parsed)
	return nil
}

func envU32(name string, target *uint32) error {
	return envUint(name, 32, func(v uint64) { *target = uint32(v) })
}

// envPositive reads an integer of 1 or more.
func envPositive(name string) (int64, bool, error) {
	value, present := optional(name)
	if !present {
		return 0, false, nil
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || parsed < 1 {
		return 0, false, invalid(name, value)
	}
	return parsed, true, nil
}

func envBool(name string, target *bool) error {
	value, present := optional(name)
	if !present {
		return nil
	}
	switch value {
	case "1", "true", "yes", "on":
		*target = true
	case "0", "false", "no", "off":
		*target = false
	default:
		return invalid(name, value)
	}
	return nil
}

// RedactDatabaseURL replaces the password of the URL, for logs.
func RedactDatabaseURL(databaseURL string) string {
	parsed, err := url.Parse(databaseURL)
	if err != nil {
		return "[invalid database URL]"
	}
	if _, has := parsed.User.Password(); has {
		parsed.User = url.UserPassword(parsed.User.Username(), "REDACTED")
	}
	return parsed.String()
}

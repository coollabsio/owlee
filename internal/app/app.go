// Package app is what every domain package builds on: the App state, the
// route registrar, the error type, authentication and workspace
// authorization, rate limits, paging, and the client address. It imports no
// domain package, so every domain package can import it.
package app

import (
	"context"
	"net/http"
	"reflect"
	"runtime"
	"sync"

	"golang.org/x/sync/semaphore"

	"github.com/coollabsio/owlee/internal/platform"
)

// The demo account `owlee seed` creates. `/api/meta` shows it in development.
const (
	DemoEmail    = "test@example.com"
	DemoPassword = "password"
)

// IssueAlertsPerHour limits new and regressed issue alerts per project.
const IssueAlertsPerHour = 10

// DemoScope is the demo workspace and its two projects. Every seed function writes into these.
type DemoScope struct {
	WorkspaceID      platform.ID
	WebsiteProjectID platform.ID
	APIProjectID     platform.ID
}

// SentMail is an account mail captured by an Outbox.
type SentMail struct {
	To      string
	Subject string
	Text    string
}

// Outbox collects account mails instead of sending them. Tests set App.Outbox.
type Outbox struct {
	mu    sync.Mutex
	mails []SentMail
}

func (o *Outbox) Add(mail SentMail) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.mails = append(o.mails, mail)
}

func (o *Outbox) Mails() []SentMail {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]SentMail(nil), o.mails...)
}

// TxtResolver looks up DNS TXT records for domain verification.
type TxtResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// Limits are the in-memory token buckets, built from the configuration at boot.
type Limits struct {
	ErrorProject *TokenBucket
	ErrorIP      *TokenBucket
	// Envelopes with replay items and no event use these instead of the error buckets.
	ReplayApp     *TokenBucket
	ReplayIP      *TokenBucket
	AnalyticsSite *TokenBucket
	AnalyticsIP   *TokenBucket
	OTLPSource    *TokenBucket
	OTLPIP        *TokenBucket
	LoginIP       *TokenBucket
	// Failed passwords per account and client address.
	LoginAccount *TokenBucket
	// Failed passwords per account from every address. Five times the rate
	// of LoginAccount, so one address cannot empty it.
	LoginAccountWide *TokenBucket
	PublicPage       *TokenBucket
	AgentResult      *TokenBucket
	AgentChecks      *TokenBucket
	// Account mails per address, so the auth routes cannot flood an inbox.
	MailAddress *TokenBucket
	// Checks an editor starts by hand, per user: "Run check" and the unsaved test.
	Check *TokenBucket
	// New and regressed issue alerts per project, so an ingest flood of
	// distinct errors cannot flood the channels.
	IssueAlert *TokenBucket
	// Public analytics pages and short-link clicks.
	InsightsPublic     *TokenBucket
	InsightsLinkClicks *TokenBucket
	// Heartbeat pings per client address, and pings and check-ins per monitor.
	Heartbeat        *TokenBucket
	HeartbeatMonitor *TokenBucket
}

func NewLimits(ingest *platform.IngestConfig) Limits {
	saturating := func(value, factor uint32) uint32 {
		if product := uint64(value) * uint64(factor); product <= 1<<32-1 {
			return uint32(product)
		}
		return 1<<32 - 1
	}
	return Limits{
		ErrorProject:       PerMinute(ingest.ErrorRateProjectPerMin, ingest.ErrorRateProjectBurst),
		ErrorIP:            PerMinute(ingest.ErrorRateIPPerMin, ingest.ErrorRateIPBurst),
		ReplayApp:          PerMinute(ingest.ReplayRateAppPerMin, ingest.ReplayRateAppPerMin/4),
		ReplayIP:           PerMinute(ingest.ReplayRateIPPerMin, ingest.ReplayRateIPPerMin/4),
		AnalyticsSite:      PerMinute(ingest.AnalyticsRateSitePerMin, ingest.AnalyticsRateSiteBurst),
		AnalyticsIP:        PerMinute(ingest.AnalyticsRateIPPerMin, ingest.AnalyticsRateIPBurst),
		OTLPSource:         PerMinute(ingest.OTLPRateSourcePerMin, ingest.OTLPRateSourceBurst),
		OTLPIP:             PerMinute(ingest.OTLPRateIPPerMin, ingest.OTLPRateIPBurst),
		LoginIP:            PerMinute(ingest.LoginRateIPPerMin, ingest.LoginRateIPBurst),
		LoginAccount:       PerMinute(ingest.LoginRateAccountPerMin, ingest.LoginRateAccountBurst),
		LoginAccountWide:   PerMinute(saturating(ingest.LoginRateAccountPerMin, 5), saturating(ingest.LoginRateAccountBurst, 20)),
		PublicPage:         PerMinute(600, 200),
		AgentResult:        PerMinute(600, 200),
		AgentChecks:        PerMinute(6, 3),
		MailAddress:        PerHour(3, 3),
		Check:              PerMinute(30, 15),
		IssueAlert:         PerHour(IssueAlertsPerHour, IssueAlertsPerHour),
		InsightsPublic:     PerMinute(60, 60),
		InsightsLinkClicks: PerMinute(30, 10),
		Heartbeat:          PerMinute(600, 200),
		HeartbeatMonitor:   PerMinute(10, 10),
	}
}

// Hooks are calls from a lower package into a higher one, which an import
// would turn into a cycle. The owner sets its hook in Register.
type Hooks struct {
	// Set by ops. The status scheduler calls it hourly, after it prunes check results.
	PruneExpired func(ctx context.Context) error
	// Set by insights. Serves a short link on a custom domain. It reports
	// whether it wrote the response. Called for GET and HEAD requests that
	// match no route, before the web app is served.
	HostRedirect HostRedirect
	// Set by errortrack. The PostHog intake hands it a `$exception` event of a
	// site that names the error app appID, and the app's own rules apply. at
	// is the event time in unix seconds. It reports whether the event is
	// stored. A refusal by the app's rules is no error: ErrorIntake counts it.
	PosthogException func(r *http.Request, appID string, event map[string]any, at int64) (bool, error)
	// Set by errortrack. The PostHog intake hands it the `$snapshot` events of
	// one `/s/` request of a site that names the error app appID, and the app's
	// replay rules apply. A refusal is an app error, such as app.Limited.
	PosthogRecording func(r *http.Request, appID string, snapshots []map[string]any) error
	// Set by status. The title and description of the published status page
	// slug, which the web app's HTML carries for link previews. found is false
	// for an unknown or unpublished page.
	StatusPageMeta func(ctx context.Context, slug string) (title, description string, found bool)
	// Set by status. The slug of the published status page that serves on
	// host, a custom hostname from the Host header. found is false for any
	// other host, Owlee's own included.
	StatusPageHost func(ctx context.Context, host string) (slug string, found bool)
}

// App is the state every handler and background job shares. Fields are set at
// boot and not replaced afterwards, except Outbox and DNS, which tests swap
// before the first request.
type App struct {
	DB        *platform.Database
	Config    *platform.Config
	Passwords platform.PasswordService
	HTTP      HTTPClients
	// The clients of the checks this server runs, see [MonitorHTTPClients].
	MonitorHTTP HTTPClients
	// A new id per process. The scheduler lock names its owner with it.
	SchedulerID string
	// Monitor ids with a check in flight.
	Inflight *Inflight
	Limits   Limits
	// Keyed by error app id.
	ErrorIntake *IntakeStats
	// Keyed by analytics site id.
	AnalyticsIntake *IntakeStats
	// Keyed by `{source_id}:{signal}`, as `abc:logs`.
	TelemetryIntake *IntakeStats
	// Tests set this to read account mails instead of sending them.
	Outbox *Outbox
	// Set by accounts.Boot. Tests replace it with a map.
	DNS   TxtResolver
	Hooks Hooks

	// One permit per CPU for argon2, so password requests cannot take every
	// thread and all the memory at once.
	hashPermits *semaphore.Weighted
	state       sync.Map
}

// New builds the state around an open, migrated database.
func New(db *platform.Database, config *platform.Config) (*App, error) {
	passwords, err := platform.NewPasswordService(config.ArgonMemoryKiB)
	if err != nil {
		return nil, err
	}
	return &App{
		DB:              db,
		Config:          config,
		Passwords:       passwords,
		HTTP:            NewHTTPClients(),
		MonitorHTTP:     MonitorHTTPClients(config.Environment == platform.Development),
		SchedulerID:     platform.NewID().String(),
		Inflight:        &Inflight{},
		Limits:          NewLimits(&config.Ingest),
		ErrorIntake:     &IntakeStats{},
		AnalyticsIntake: &IntakeStats{},
		TelemetryIntake: &IntakeStats{},
		hashPermits:     semaphore.NewWeighted(int64(max(runtime.NumCPU(), 1))),
	}, nil
}

// HashPassword hashes under a CPU permit. The work holds the permit to its
// end, also when the request is cancelled while it waits.
func (a *App) HashPassword(ctx context.Context, password string) (string, error) {
	if err := a.hashPermits.Acquire(ctx, 1); err != nil {
		return "", platform.ErrPasswordHashing
	}
	defer a.hashPermits.Release(1)
	return a.Passwords.Hash(password)
}

func (a *App) VerifyPassword(ctx context.Context, password, encoded string) (bool, error) {
	if err := a.hashPermits.Acquire(ctx, 1); err != nil {
		return false, platform.ErrPasswordHashing
	}
	defer a.hashPermits.Release(1)
	return a.Passwords.Verify(password, encoded)
}

// State returns the one *T of this App, made by init on the first call. A
// domain package keeps its own per-process state here (a connectivity cache,
// an analytics salt, a GeoIP reader) without a field on App.
func State[T any](a *App, init func(*App) *T) *T {
	key := reflect.TypeFor[T]()
	if existing, ok := a.state.Load(key); ok {
		return existing.(*T)
	}
	actual, _ := a.state.LoadOrStore(key, init(a))
	return actual.(*T)
}

// Inflight holds the ids of monitors with a check in flight.
type Inflight struct {
	mu  sync.Mutex
	ids map[string]struct{}
}

// TryAcquire is false when the id is already held. Call release when the check ends.
func (i *Inflight) TryAcquire(id string) (release func(), ok bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if _, held := i.ids[id]; held {
		return nil, false
	}
	if i.ids == nil {
		i.ids = make(map[string]struct{})
	}
	i.ids[id] = struct{}{}
	return func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		delete(i.ids, id)
	}, true
}

package status

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// `owlee agent` runs the checks in its own config (a TOML file,
// `OWLEE_AGENT_CHECK_<n>_<KEY>` environment variables, or both) from inside a
// private network. It tells the server which checks exist, judges each result
// itself, and sends only the outcome. The server never tells an agent what to
// connect to, and secrets never leave the agent host.

const (
	heartbeatEvery = 15 * time.Second
	retryEvery     = 10 * time.Second
	envPrefix      = "OWLEE_AGENT_CHECK_"
)

type checkConfig struct {
	Name             *string `toml:"name"`
	Type             *string `toml:"type"`
	Target           *string `toml:"target"`
	Interval         *int64  `toml:"interval"`
	Timeout          *int64  `toml:"timeout"`
	FailureThreshold *int64  `toml:"failure_threshold"`
	DegradedAfterMs  *int64  `toml:"degraded_after_ms"`
	User             *string `toml:"user"`
	PasswordEnv      *string `toml:"password_env"`
	Database         *string `toml:"database"`
	ExpectedStatus   *int64  `toml:"expected_status"`
	BodyContains     *string `toml:"body_contains"`
	CertificateDays  *int64  `toml:"certificate_days"`
}

const checkKeys = "`name`, `type`, `target`, `interval`, `timeout`, `failure_threshold`, `degraded_after_ms`, " +
	"`user`, `password_env`, `database`, `expected_status`, `body_contains`, `certificate_days`"

func (c *checkConfig) text(field string) **string {
	switch field {
	case "name":
		return &c.Name
	case "type":
		return &c.Type
	case "target":
		return &c.Target
	case "user":
		return &c.User
	case "password_env":
		return &c.PasswordEnv
	case "database":
		return &c.Database
	case "body_contains":
		return &c.BodyContains
	}
	return nil
}

func (c *checkConfig) number(field string) **int64 {
	switch field {
	case "interval":
		return &c.Interval
	case "timeout":
		return &c.Timeout
	case "failure_threshold":
		return &c.FailureThreshold
	case "degraded_after_ms":
		return &c.DegradedAfterMs
	case "expected_status":
		return &c.ExpectedStatus
	case "certificate_days":
		return &c.CertificateDays
	}
	return nil
}

// agentCheck is a check from the config with its secrets resolved from the environment.
type agentCheck struct {
	Name             string
	CheckType        CheckType
	Target           string
	Interval         time.Duration
	Timeout          time.Duration
	FailureThreshold int32
	// Job is set for http and tcp checks. The others log in to a database.
	Job      *job
	Database databaseKind
	Login    login
	Rules    Rules
}

func loadChecks(path string) ([]agentCheck, error) {
	var text *string
	if path != "" {
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", path, err)
		}
		read := string(content)
		text = &read
	}
	return parseChecks(text, os.Environ(), func(name string) (string, bool) { return os.LookupEnv(name) })
}

// parseChecks reads the checks from the config file text and from
// `OWLEE_AGENT_CHECK_<n>_<KEY>` variables. vars are `KEY=value` pairs.
func parseChecks(text *string, vars []string, env func(string) (string, bool)) ([]agentCheck, error) {
	var configs []checkConfig
	if text != nil {
		var file struct {
			Checks []checkConfig `toml:"check"`
		}
		meta, err := toml.Decode(*text, &file)
		if err != nil {
			return nil, err
		}
		if unknown := meta.Undecoded(); len(unknown) > 0 {
			key := unknown[0]
			return nil, fmt.Errorf("unknown field `%s`, expected one of %s", key[len(key)-1], checkKeys)
		}
		configs = file.Checks
	}
	fromEnv, err := envChecks(vars)
	if err != nil {
		return nil, err
	}
	fileChecks := len(configs)
	configs = append(configs, fromEnv.configs...)
	if len(configs) == 0 {
		return nil, fmt.Errorf("no checks: set %[1]s1_NAME, %[1]s1_TYPE, and %[1]s1_TARGET, "+
			"or a config file with [[check]] entries", envPrefix)
	}
	checks := make([]agentCheck, 0, len(configs))
	for index := range configs {
		check, err := resolveCheck(&configs[index], env)
		if err != nil {
			if index >= fileChecks && errors.Is(err, errShape) {
				return nil, fmt.Errorf("%s%d_*: %w", envPrefix, fromEnv.indexes[index-fileChecks], err)
			}
			return nil, err
		}
		checks = append(checks, check)
	}
	return checks, nil
}

type envConfigs struct {
	configs []checkConfig
	indexes []uint32
}

// envChecks groups `OWLEE_AGENT_CHECK_<n>_<KEY>` variables into one check for
// each `<n>`, in number order. `<KEY>` is a config key in upper case.
// `PASSWORD` holds the password itself.
func envChecks(vars []string) (envConfigs, error) {
	vars = append([]string(nil), vars...)
	sort.Strings(vars)
	tables := map[uint32]*checkConfig{}
	for _, pair := range vars {
		key, value, _ := strings.Cut(pair, "=")
		rest, ok := strings.CutPrefix(key, envPrefix)
		if !ok {
			continue
		}
		number, field, found := strings.Cut(rest, "_")
		index, err := strconv.ParseUint(strings.TrimPrefix(number, "+"), 10, 32)
		if !found || err != nil {
			return envConfigs{}, fmt.Errorf("%s: use %s<number>_<KEY>", key, envPrefix)
		}
		table := tables[uint32(index)]
		if table == nil {
			table = &checkConfig{}
			tables[uint32(index)] = table
		}
		field = strings.ToLower(field)
		if field == "password" {
			field, value = "password_env", key
		}
		taken := fmt.Errorf("%s sets a key that another variable already sets", key)
		if slot := table.number(field); slot != nil {
			parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return envConfigs{}, fmt.Errorf("%s must be a whole number", key)
			}
			if *slot != nil {
				return envConfigs{}, taken
			}
			*slot = &parsed
		} else if slot := table.text(field); slot != nil {
			if *slot != nil {
				return envConfigs{}, taken
			}
			*slot = &value
		} else {
			return envConfigs{}, fmt.Errorf("%s%d_*: unknown field `%s`, expected one of %s", envPrefix, index, field, checkKeys)
		}
	}
	var out envConfigs
	for index := range tables {
		out.indexes = append(out.indexes, index)
	}
	sort.Slice(out.indexes, func(a, b int) bool { return out.indexes[a] < out.indexes[b] })
	for _, index := range out.indexes {
		out.configs = append(out.configs, *tables[index])
	}
	return out, nil
}

// errShape marks a check that lacks a key or holds a value of the wrong kind.
var errShape = errors.New("invalid check")

func shapeError(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errShape}, args...)...)
}

func resolveCheck(config *checkConfig, env func(string) (string, bool)) (agentCheck, error) {
	for _, required := range []struct {
		name  string
		value *string
	}{{"name", config.Name}, {"type", config.Type}, {"target", config.Target}} {
		if required.value == nil {
			return agentCheck{}, shapeError("missing field `%s`", required.name)
		}
	}
	checkType, ok := ParseCheckType(*config.Type)
	if !ok {
		return agentCheck{}, shapeError("unknown variant `%s`, expected one of `http`, `tcp`, `postgres`, `mysql`, `redis`", *config.Type)
	}
	interval, timeout, threshold := int64(60), int64(10), int64(3)
	if config.Interval != nil {
		interval = *config.Interval
	}
	if config.Timeout != nil {
		timeout = *config.Timeout
	}
	if config.FailureThreshold != nil {
		threshold = *config.FailureThreshold
	}
	if interval < 0 || timeout < 0 {
		return agentCheck{}, shapeError("invalid value: expected a number of seconds that is not negative")
	}
	if threshold < math.MinInt32 || threshold > math.MaxInt32 {
		return agentCheck{}, shapeError("invalid value: `failure_threshold` is out of range")
	}

	name := strings.TrimSpace(*config.Name)
	check := agentCheck{
		Name:             name,
		CheckType:        checkType,
		Target:           *config.Target,
		Interval:         seconds(interval),
		Timeout:          seconds(timeout),
		FailureThreshold: int32(threshold),
		Rules: Rules{
			JobType:         checkType.JobType(),
			ExpectedStatus:  config.ExpectedStatus,
			DegradedAfterMs: config.DegradedAfterMs,
		},
	}
	if config.BodyContains != nil {
		check.Rules.Assertions = []Assertion{{Type: AssertBody, Compare: string(StrContains), Text: *config.BodyContains}}
	}
	if days := config.CertificateDays; days != nil {
		if checkType != CheckHTTP || !strings.HasPrefix(*config.Target, "https://") {
			return agentCheck{}, fmt.Errorf("check \"%s\": certificate_days needs an http check with an https target", name)
		}
		check.Rules.Assertions = append(check.Rules.Assertions, Assertion{Type: AssertCertificate, Compare: string(NumGte), Number: *days})
	}
	var password *string
	if config.PasswordEnv != nil {
		value, set := env(*config.PasswordEnv)
		if !set {
			return agentCheck{}, fmt.Errorf("check \"%s\": environment variable %s is not set", name, *config.PasswordEnv)
		}
		password = &value
	}
	switch checkType {
	case CheckHTTP, CheckTCP:
		check.Job = &job{
			JobType:         checkType.JobType(),
			URL:             *config.Target,
			Method:          "GET",
			TimeoutMs:       saturatingMul(timeout, 1000),
			FollowRedirects: true,
		}
		return check, nil
	case CheckPostgres:
		check.Database = databasePostgres
	case CheckMySQL:
		check.Database = databaseMySQL
	case CheckRedis:
		check.Database = databaseRedis
	}
	if check.Database != databaseRedis && config.User == nil {
		return agentCheck{}, fmt.Errorf("check \"%s\": set user for a %s check", name, checkType)
	}
	check.Login = login{User: config.User, Password: password, Database: config.Database}
	return check, nil
}

func seconds(count int64) time.Duration {
	if count > int64(math.MaxInt64/time.Second) {
		return math.MaxInt64
	}
	return time.Duration(count) * time.Second
}

type agentServer struct {
	client *http.Client
	base   string
	token  string
}

// errFinal means the server refused the token or the config. Retrying cannot help.
type errFinal struct{ reason string }

func (e *errFinal) Error() string { return e.reason }

func (s *agentServer) post(ctx context.Context, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := app.MarshalJSON(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+path, reader)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+s.token)
	request.Header.Set("User-Agent", "Owlee-Agent/"+platform.Version)
	request.Header.Set("Accept", "*/*")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return s.client.Do(request)
}

func statusError(response *http.Response) error {
	if response.StatusCode >= 400 {
		return fmt.Errorf("HTTP status %s for %s", statusLine(response.StatusCode), response.Request.URL.Path)
	}
	return nil
}

// register tells the server which checks exist. An *errFinal ends the agent.
// Any other error may pass on a later attempt.
func (s *agentServer) register(ctx context.Context, checks []agentCheck) (map[string]platform.ID, error) {
	list := make([]map[string]any, 0, len(checks))
	for _, check := range checks {
		list = append(list, map[string]any{
			"name":              check.Name,
			"check_type":        check.CheckType,
			"target":            check.Target,
			"interval_seconds":  int64(check.Interval / time.Second),
			"timeout_ms":        check.Timeout.Milliseconds(),
			"failure_threshold": check.FailureThreshold,
		})
	}
	response, err := s.post(ctx, "/api/agent/checks", map[string]any{"checks": list})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	content, readErr := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	switch status := response.StatusCode; {
	case status == http.StatusUnauthorized:
		return nil, &errFinal{"the server rejected the agent token; regenerate it in the dashboard"}
	case status == http.StatusTooManyRequests:
		return nil, statusError(response)
	case status >= 400 && status <= 499:
		var problem struct {
			Fields map[string]any `json:"fields"`
			Detail any            `json:"detail"`
		}
		_ = json.Unmarshal(content, &problem)
		reason, ok := problem.Fields["checks"].(string)
		if !ok {
			if reason, ok = problem.Detail.(string); !ok {
				reason = "unknown reason"
			}
		}
		return nil, &errFinal{"the server rejected the config: " + reason}
	}
	if err := statusError(response); err != nil {
		return nil, err
	}
	if readErr != nil {
		return nil, readErr
	}
	var registered struct {
		Checks []struct {
			Name      string      `json:"name"`
			MonitorID platform.ID `json:"monitor_id"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(content, &registered); err != nil {
		return nil, err
	}
	ids := make(map[string]platform.ID, len(registered.Checks))
	for _, check := range registered.Checks {
		ids[check.Name] = check.MonitorID
	}
	return ids, nil
}

func (s *agentServer) send(ctx context.Context, path string, body any) error {
	response, err := s.post(ctx, path, body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	return statusError(response)
}

func (s *agentServer) report(ctx context.Context, monitorID platform.ID, outcome *Outcome) error {
	return s.send(ctx, "/api/agent/results", map[string]any{
		"monitor_id":  monitorID,
		"status":      outcome.Status,
		"status_code": outcome.StatusCode,
		"latency_ms":  outcome.LatencyMs,
		"error":       outcome.Error,
	})
}

func runAgentCheck(ctx context.Context, check *agentCheck, clients app.HTTPClients) Outcome {
	var probe Probe
	if check.Job != nil {
		probe = runProbe(ctx, clients, check.Job)
	} else {
		probe = databaseProbe(ctx, check.Database, check.Target, &check.Login, check.Timeout)
	}
	return judgeProbe(&check.Rules, &probe)
}

func sleep(ctx context.Context, wait time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(wait):
		return true
	}
}

// RunAgent runs checks from this network and reports them to an Owlee server,
// until ctx ends. configPath "" means the checks come from the environment
// only. targets are the connectivity targets.
func RunAgent(ctx context.Context, serverURL, token, configPath string, targets []string) error {
	checks, err := loadChecks(configPath)
	if err != nil {
		return err
	}
	// Requests to the server carry no Accept-Encoding.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	server := &agentServer{
		client: &http.Client{Timeout: 15 * time.Second, Transport: transport},
		base:   strings.TrimRight(serverURL, "/"),
		token:  token,
	}
	clients := app.NewHTTPClients()
	network := &connectivity{targets: targets}
	var ids map[string]platform.ID
	for {
		ids, err = server.register(ctx, checks)
		if err == nil {
			break
		}
		var final *errFinal
		if errors.As(err, &final) {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		slog.Warn("could not register checks; retrying", "error", err)
		if !sleep(ctx, retryEvery) {
			return nil
		}
	}
	slog.Info("Owlee agent started", "server", server.base, "checks", len(checks))
	for index := range checks {
		check := &checks[index]
		monitorID, registered := ids[check.Name]
		if !registered {
			continue
		}
		if check.Interval <= 0 {
			slog.Error("a check with a zero interval cannot run", "check", check.Name)
			continue
		}
		// A panic ends one round, and the check runs again on the next tick.
		round := func() {
			defer app.Recover("agent check")
			outcome := runAgentCheck(ctx, check, clients)
			if ctx.Err() != nil {
				return
			}
			// With no network of its own the agent proves nothing about the target.
			if outcome.Error == nil || network.online(ctx) {
				if err := server.report(ctx, monitorID, &outcome); err != nil && ctx.Err() == nil {
					slog.Warn("could not report a check", "error", err, "check", check.Name)
				}
			}
		}
		app.Go("agent check loop", func() {
			ticks := time.NewTicker(check.Interval)
			defer ticks.Stop()
			for {
				round()
				select {
				case <-ctx.Done():
					return
				case <-ticks.C:
				}
			}
		})
	}
	for {
		if err := server.send(ctx, "/api/agent/heartbeat", nil); err != nil && ctx.Err() == nil {
			slog.Warn("heartbeat failed", "error", err)
		}
		if !sleep(ctx, heartbeatEvery) {
			slog.Info("shutting down")
			return nil
		}
	}
}

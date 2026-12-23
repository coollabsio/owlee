package status

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// ratioJSON prints a float with a `.0` on a whole number.
type ratioJSON float64

func (r ratioJSON) MarshalJSON() ([]byte, error) {
	text := strconv.FormatFloat(float64(r), 'f', -1, 64)
	if !strings.ContainsRune(text, '.') {
		text += ".0"
	}
	return []byte(text), nil
}

func ratioPtr(value *float64) *ratioJSON {
	if value == nil {
		return nil
	}
	out := ratioJSON(*value)
	return &out
}

type barResponse struct {
	Day          string     `json:"day"`
	Status       string     `json:"status"`
	UptimeRatio  *ratioJSON `json:"uptime_ratio"`
	Total        int64      `json:"total"`
	AvgLatencyMs *int64     `json:"avg_latency_ms"`
}

type checkResponse struct {
	ID         platform.ID `json:"id"`
	Status     CheckStatus `json:"status"`
	StatusCode *int64      `json:"status_code"`
	LatencyMs  int64       `json:"latency_ms"`
	Error      *string     `json:"error"`
	// `local` for this server, or the name of the agent that ran the check.
	Region    string                   `json:"region"`
	CheckedAt platform.TimestampMillis `json:"checked_at"`
}

type savedHeader struct {
	Name     string `json:"name"`
	HasValue bool   `json:"has_value"`
}

type monitorResponse struct {
	ID          platform.ID `json:"id"`
	ProjectID   platform.ID `json:"project_id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	JobType     JobType     `json:"job_type"`
	URL         string      `json:"url"`
	Method      string      `json:"method"`
	// Names only. Editors see which headers are saved, never their values.
	Headers []savedHeader `json:"headers"`
	HasBody bool          `json:"has_body"`
	// The saved headers and body do not open with OWLEE_APP_KEY.
	RequestUnreadable   bool                      `json:"request_unreadable"`
	TimeoutMs           int64                     `json:"timeout_ms"`
	IntervalSeconds     int64                     `json:"interval_seconds"`
	DegradedAfterMs     *int64                    `json:"degraded_after_ms"`
	ExpectedStatus      *int64                    `json:"expected_status"`
	Assertions          []Assertion               `json:"assertions"`
	FollowRedirects     bool                      `json:"follow_redirects"`
	FailureThreshold    int32                     `json:"failure_threshold"`
	Active              bool                      `json:"active"`
	State               MonitorState              `json:"state"`
	ConsecutiveFailures int32                     `json:"consecutive_failures"`
	LastCheckedAt       *platform.TimestampMillis `json:"last_checked_at"`
	NextCheckAt         platform.TimestampMillis  `json:"next_check_at"`
	CreatedAt           platform.TimestampMillis  `json:"created_at"`
	// When the shown state (up, down, paused, ...) last changed.
	StateChangedAt platform.TimestampMillis `json:"state_changed_at"`
	AgentID        *platform.ID             `json:"agent_id"`
	// The monitor is down because its agent is silent. No check failed.
	AgentOffline bool      `json:"agent_offline"`
	CheckType    CheckType `json:"check_type"`
	Slug         string    `json:"slug,omitempty"`
	Environment  string    `json:"environment,omitempty"`
	// Heartbeats only. A pointer, because 0 is a valid grace period.
	GraceSeconds      *int64 `json:"grace_seconds,omitempty"`
	MaxRuntimeSeconds int64  `json:"max_runtime_seconds,omitempty"`
	Crontab           string `json:"crontab,omitempty"`
	Timezone          string `json:"timezone,omitempty"`
	PingURL           string `json:"ping_url,omitempty"`
	// Heartbeats only. Missing until the first ping.
	LastPingAt   *platform.TimestampMillis `json:"last_ping_at,omitempty"`
	Uptime24h    *ratioJSON                `json:"uptime_24h"`
	Uptime30d    *ratioJSON                `json:"uptime_30d"`
	Uptime90d    *ratioJSON                `json:"uptime_90d"`
	AvgLatencyMs *int64                    `json:"avg_latency_ms"`
	Bars         []barResponse             `json:"bars"`
	Recent       []checkResponse           `json:"recent,omitempty"`
}

// monitorDetail is a monitor with what it is connected to, for its detail page.
type monitorDetail struct {
	monitorResponse
	OpenIncidentID *platform.ID `json:"open_incident_id"`
	// Empty for members, who may not read channels. The count is for everyone.
	AlertChannels     []linkedChannel `json:"alert_channels"`
	AlertChannelCount int             `json:"alert_channel_count"`
	StatusPages       []linkedPage    `json:"status_pages"`
	// The newest check with an error, even when it is older than `recent`.
	LastError  *checkResponse  `json:"last_error"`
	Latency24h *latencySummary `json:"latency_24h"`
	// The newest 10, newest first.
	Incidents []monitorIncident `json:"incidents"`
}

type latencySummary struct {
	P50 int64 `json:"p50"`
	P95 int64 `json:"p95"`
	Max int64 `json:"max"`
}

// summarizeLatency gives nearest-rank percentiles, nil when there are no samples.
func summarizeLatency(samples []int64) *latencySummary {
	if len(samples) == 0 {
		return nil
	}
	slices.Sort(samples)
	rank := func(percent int) int64 { return samples[(len(samples)*percent+99)/100-1] }
	return &latencySummary{P50: rank(50), P95: rank(95), Max: rank(100)}
}

type monitorIncident struct {
	ID         platform.ID               `json:"id"`
	Title      string                    `json:"title"`
	Status     IncidentStatus            `json:"status"`
	StartedAt  platform.TimestampMillis  `json:"started_at"`
	ResolvedAt *platform.TimestampMillis `json:"resolved_at"`
}

type linkedChannel struct {
	ID       platform.ID `json:"id"`
	Name     string      `json:"name"`
	Provider string      `json:"provider"`
}

type linkedPage struct {
	ID    platform.ID `json:"id"`
	Title string      `json:"title"`
	Slug  string      `json:"slug"`
}

type monitorStats struct {
	Daily  []dailyRow
	Counts []statusCount
}

func presentMonitor(monitor *Monitor, stats monitorStats, barDays int64, recent []checkRow) monitorResponse {
	today := platform.Now().UnixDay()
	var mine []DailyCount
	var todayCount *DailyCount
	for _, row := range stats.Daily {
		if row.MonitorID == monitor.ID {
			mine = append(mine, row.Count)
			if todayCount == nil && row.Count.Day == today {
				todayCount = &mine[len(mine)-1]
			}
		}
	}
	downNow := monitor.State == StateDown
	long := Summarize(mine, today, 90, downNow)
	mid := Summarize(mine, today, 30, downNow)
	bars := Summarize(mine, today, barDays, downNow)

	checkType := CheckTCP
	if monitor.JobType == JobHTTP {
		checkType = CheckHTTP
	}
	if monitor.JobType == JobHeartbeat {
		checkType = CheckHeartbeat
	}
	if monitor.CheckType != nil {
		checkType = *monitor.CheckType
	}
	uptime := uptime24h(stats.Counts, monitor.ID)
	var avgLatency *int64
	if todayCount != nil {
		if uptime == nil {
			uptime = upRatio(todayCount.Success+todayCount.Degraded, todayCount.Failure)
		}
		avgLatency = average(todayCount.LatencySum, todayCount.LatencyCount)
	}
	response := monitorResponse{
		ID:                  monitor.ID,
		ProjectID:           monitor.ProjectID,
		Name:                monitor.Name,
		Description:         monitor.Description,
		JobType:             monitor.JobType,
		URL:                 monitor.URL,
		Method:              monitor.Method,
		Headers:             []savedHeader{},
		TimeoutMs:           monitor.TimeoutMs,
		IntervalSeconds:     monitor.IntervalSeconds,
		DegradedAfterMs:     monitor.DegradedAfterMs,
		ExpectedStatus:      monitor.ExpectedStatus,
		Assertions:          monitor.Assertions,
		FollowRedirects:     monitor.FollowRedirects,
		FailureThreshold:    monitor.FailureThreshold,
		Active:              monitor.Active,
		State:               monitor.State,
		ConsecutiveFailures: monitor.ConsecutiveFailures,
		LastCheckedAt:       monitor.LastCheckedAt,
		NextCheckAt:         monitor.NextCheckAt,
		CreatedAt:           monitor.CreatedAt,
		StateChangedAt:      monitor.StateChangedAt,
		AgentID:             monitor.AgentID,
		AgentOffline:        monitor.AgentLostAt != nil,
		CheckType:           checkType,
		Slug:                monitor.HeartbeatSlug,
		Environment:         monitor.HeartbeatEnvironment,
		LastPingAt:          monitor.LastPingAt,
		MaxRuntimeSeconds:   monitor.MaxRuntimeSeconds,
		Crontab:             monitor.Crontab,
		Timezone:            monitor.Timezone,
		Uptime24h:           ratioPtr(uptime),
		Uptime30d:           ratioPtr(mid.UptimeRatio),
		Uptime90d:           ratioPtr(long.UptimeRatio),
		AvgLatencyMs:        avgLatency,
		Bars:                presentBars(bars.Days),
		Recent:              make([]checkResponse, 0, len(recent)),
	}
	if monitor.JobType == JobHeartbeat {
		response.GraceSeconds = &monitor.GraceSeconds
	}
	if response.Assertions == nil {
		response.Assertions = []Assertion{}
	}
	for _, check := range recent {
		response.Recent = append(response.Recent, presentCheck(check))
	}
	return response
}

func uptime24h(counts []statusCount, id platform.ID) *float64 {
	var up, down int64
	for _, count := range counts {
		if count.MonitorID != id {
			continue
		}
		switch count.Status {
		case CheckSuccess, CheckDegraded:
			up += count.Total
		case CheckFailure:
			down += count.Total
		}
	}
	return upRatio(up, down)
}

func upRatio(up, down int64) *float64 {
	if up+down == 0 {
		return nil
	}
	value := float64(up) / float64(up+down)
	return &value
}

func presentBars(days []DayBucket) []barResponse {
	bars := make([]barResponse, 0, len(days))
	for _, day := range days {
		bars = append(bars, barResponse{
			Day:          dayLabel(day.Day),
			Status:       string(day.Status),
			UptimeRatio:  ratioPtr(day.UptimeRatio),
			Total:        day.Total,
			AvgLatencyMs: day.AvgLatencyMs,
		})
	}
	return bars
}

func presentCheck(check checkRow) checkResponse {
	return checkResponse{
		ID:         check.ID,
		Status:     check.Status,
		StatusCode: check.StatusCode,
		LatencyMs:  check.LatencyMs,
		Error:      check.Error,
		Region:     check.Region,
		CheckedAt:  check.CheckedAt,
	}
}

func dayLabel(day int64) string {
	return time.Unix(day*86_400, 0).UTC().Format("2006-01-02")
}

type pageResponse struct {
	ID          platform.ID              `json:"id"`
	ProjectID   platform.ID              `json:"project_id"`
	Title       string                   `json:"title"`
	Description string                   `json:"description"`
	Slug        string                   `json:"slug"`
	Published   bool                     `json:"published"`
	HomepageURL *string                  `json:"homepage_url"`
	Hostname    *string                  `json:"hostname"`
	CreatedAt   platform.TimestampMillis `json:"created_at"`
	Components  []componentResponse      `json:"components"`
}

type componentResponse struct {
	ID          platform.ID `json:"id"`
	MonitorID   platform.ID `json:"monitor_id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Position    int64       `json:"position"`
}

func presentPage(page *Page, parts []Component) pageResponse {
	response := pageResponse{
		ID:          page.ID,
		ProjectID:   page.ProjectID,
		Title:       page.Title,
		Description: page.Description,
		Slug:        page.Slug,
		Published:   page.Published,
		HomepageURL: page.HomepageURL,
		Hostname:    page.Hostname,
		CreatedAt:   page.CreatedAt,
		Components:  make([]componentResponse, 0, len(parts)),
	}
	for _, part := range parts {
		response.Components = append(response.Components, componentResponse{
			ID: part.ID, MonitorID: part.MonitorID, Name: part.Name, Description: part.Description, Position: part.Position,
		})
	}
	return response
}

type updateResponse struct {
	ID        platform.ID              `json:"id"`
	Status    IncidentStatus           `json:"status"`
	Message   string                   `json:"message"`
	CreatedAt platform.TimestampMillis `json:"created_at"`
}

type incidentResponse struct {
	ID         platform.ID               `json:"id"`
	ProjectID  platform.ID               `json:"project_id"`
	PageID     *platform.ID              `json:"page_id"`
	MonitorID  *platform.ID              `json:"monitor_id"`
	Title      string                    `json:"title"`
	Status     IncidentStatus            `json:"status"`
	Impact     IncidentImpact            `json:"impact"`
	Auto       bool                      `json:"auto"`
	StartedAt  platform.TimestampMillis  `json:"started_at"`
	ResolvedAt *platform.TimestampMillis `json:"resolved_at"`
	Updates    []updateResponse          `json:"updates"`
}

func presentIncident(incident *Incident, updates []IncidentUpdate) incidentResponse {
	response := incidentResponse{
		ID:         incident.ID,
		ProjectID:  incident.ProjectID,
		PageID:     incident.PageID,
		MonitorID:  incident.MonitorID,
		Title:      incident.Title,
		Status:     incident.Status,
		Impact:     incident.Impact,
		Auto:       incident.Auto,
		StartedAt:  incident.StartedAt,
		ResolvedAt: incident.ResolvedAt,
		Updates:    []updateResponse{},
	}
	for _, update := range updates {
		if update.IncidentID == incident.ID {
			response.Updates = append(response.Updates, updateResponse{
				ID: update.ID, Status: update.Status, Message: update.Message, CreatedAt: update.CreatedAt,
			})
		}
	}
	return response
}

// publicIncident is an incident on the public page: no project, page, or monitor id.
type publicIncident struct {
	ID         platform.ID               `json:"id"`
	Title      string                    `json:"title"`
	Status     IncidentStatus            `json:"status"`
	Impact     IncidentImpact            `json:"impact"`
	Auto       bool                      `json:"auto"`
	StartedAt  platform.TimestampMillis  `json:"started_at"`
	ResolvedAt *platform.TimestampMillis `json:"resolved_at"`
	Updates    []updateResponse          `json:"updates"`
}

// presentPublicIncident takes `component`, the public name of the incident's
// monitor on this page, or nil. The texts Owlee writes for an automatic
// incident carry the monitor's internal name and the check error, so they are
// written again with the component name. Updates a person wrote stay as they are.
func presentPublicIncident(incident *Incident, updates []IncidentUpdate, component *string) publicIncident {
	view := presentIncident(incident, updates)
	name := "A component"
	if component != nil {
		name = *component
	}
	agentLost := false
	for _, update := range updates {
		agentLost = agentLost || strings.HasPrefix(update.Message, agentLostPrefix)
	}
	title := view.Title
	if incident.Auto {
		title = autoTitle(name)
		if agentLost {
			title = name + " is not being checked"
		}
	}
	if incident.Auto {
		for index, update := range view.Updates {
			switch message := update.Message; {
			case strings.HasPrefix(message, autoDownPrefix):
				view.Updates[index].Message = "Automatic checks for " + name + " are failing."
			case strings.HasSuffix(message, autoRecoveredSuffix):
				view.Updates[index].Message = "Checks for " + name + autoRecoveredSuffix
			case strings.HasPrefix(message, agentLostPrefix):
				view.Updates[index].Message = "Checks for " + name + " stopped arriving. Its real state is unknown."
			case strings.HasPrefix(message, agentBackPrefix):
				view.Updates[index].Message = "Checks for " + name + " continue. This incident was resolved automatically."
			}
		}
	}
	return publicIncident{
		ID:         view.ID,
		Title:      title,
		Status:     view.Status,
		Impact:     view.Impact,
		Auto:       view.Auto,
		StartedAt:  view.StartedAt,
		ResolvedAt: view.ResolvedAt,
		Updates:    view.Updates,
	}
}

type maintenanceResponse struct {
	ID         platform.ID              `json:"id"`
	ProjectID  platform.ID              `json:"project_id"`
	PageID     *platform.ID             `json:"page_id"`
	Title      string                   `json:"title"`
	Message    string                   `json:"message"`
	StartsAt   platform.TimestampMillis `json:"starts_at"`
	EndsAt     platform.TimestampMillis `json:"ends_at"`
	Repeat     Repeat                   `json:"repeat"`
	MonitorIDs []platform.ID            `json:"monitor_ids"`
	Active     bool                     `json:"active"`
}

func presentMaintenance(maintenance *Maintenance, now platform.TimestampMillis) maintenanceResponse {
	monitorIDs := maintenance.MonitorIDs
	if monitorIDs == nil {
		monitorIDs = []platform.ID{}
	}
	// A repeating window shows its current or next run, so a save of the view keeps the same runs.
	starts, ends := maintenance.Occurrence(now)
	return maintenanceResponse{
		ID:         maintenance.ID,
		ProjectID:  maintenance.ProjectID,
		PageID:     maintenance.PageID,
		Title:      maintenance.Title,
		Message:    maintenance.Message,
		StartsAt:   starts,
		EndsAt:     ends,
		Repeat:     maintenance.Repeat,
		MonitorIDs: monitorIDs,
		Active:     starts <= now && ends >= now,
	}
}

// publicMaintenance is a maintenance window on a public page, without workspace ids.
type publicMaintenance struct {
	ID       platform.ID              `json:"id"`
	Title    string                   `json:"title"`
	Message  string                   `json:"message"`
	StartsAt platform.TimestampMillis `json:"starts_at"`
	EndsAt   platform.TimestampMillis `json:"ends_at"`
	Repeat   Repeat                   `json:"repeat"`
	Active   bool                     `json:"active"`
}

type deliveryResponse struct {
	ID            platform.ID               `json:"id"`
	Event         string                    `json:"event"`
	Status        string                    `json:"status"`
	Error         *string                   `json:"error"`
	Attempts      int64                     `json:"attempts"`
	NextAttemptAt *platform.TimestampMillis `json:"next_attempt_at"`
	CreatedAt     platform.TimestampMillis  `json:"created_at"`
}

type channelResponse struct {
	ID          platform.ID        `json:"id"`
	Name        string             `json:"name"`
	Provider    string             `json:"provider"`
	Config      map[string]any     `json:"config"`
	Enabled     bool               `json:"enabled"`
	ErrorIssues bool               `json:"error_issues"`
	MonitorIDs  []platform.ID      `json:"monitor_ids"`
	Deliveries  []deliveryResponse `json:"deliveries"`
}

func presentChannel(channel *Channel, monitorIDs []platform.ID, deliveries []Delivery) channelResponse {
	if monitorIDs == nil {
		monitorIDs = []platform.ID{}
	}
	response := channelResponse{
		ID:          channel.ID,
		Name:        channel.Name,
		Provider:    channel.Provider,
		Config:      maskedConfig(channel),
		Enabled:     channel.Enabled,
		ErrorIssues: channel.ErrorIssues,
		MonitorIDs:  monitorIDs,
		Deliveries:  make([]deliveryResponse, 0, len(deliveries)),
	}
	for _, delivery := range deliveries {
		response.Deliveries = append(response.Deliveries, deliveryResponse{
			ID: delivery.ID, Event: delivery.Event, Status: delivery.Status, Error: delivery.Error,
			Attempts: delivery.Attempts, NextAttemptAt: delivery.NextAttemptAt, CreatedAt: delivery.CreatedAt,
		})
	}
	return response
}

// maskedConfig shows editors the recipient, the URL's origin, the Telegram
// chat, the ntfy server and topic, and whether a secret or token is set.
// Webhook URLs, signing secrets, and bot and access tokens are credentials.
func maskedConfig(channel *Channel) map[string]any {
	if channel.Config == nil {
		return map[string]any{"unreadable": true}
	}
	text := func(key string) string {
		value, _ := channel.configText(key)
		return value
	}
	switch channel.Provider {
	case "email":
		return map[string]any{"to": text("to")}
	case "webhook":
		return map[string]any{"url_preview": urlPreview(text("url")), "has_secret": text("secret") != ""}
	case "telegram":
		return map[string]any{"chat_id": text("chat_id"), "thread_id": text("thread_id"), "has_token": text("token") != ""}
	case "ntfy":
		return map[string]any{"server_url": text("server_url"), "topic": text("topic"), "has_token": text("token") != ""}
	default:
		return map[string]any{"url_preview": urlPreview(text("url"))}
	}
}

// urlPreview turns `https://hooks.slack.com/services/T0/B0/x` into `https://hooks.slack.com/…`.
func urlPreview(raw string) string {
	parsed, err := app.ParseURL(raw)
	if err != nil || parsed.Hostname() == "" {
		return "…"
	}
	if port := parsed.Port(); port != "" {
		return parsed.Scheme() + "://" + parsed.Hostname() + ":" + port + "/…"
	}
	return parsed.Scheme() + "://" + parsed.Hostname() + "/…"
}

type auditResponse struct {
	ID           platform.ID              `json:"id"`
	Action       string                   `json:"action"`
	ResourceType string                   `json:"resource_type"`
	ResourceID   *string                  `json:"resource_id"`
	OccurredAt   platform.TimestampMillis `json:"occurred_at"`
}

type publicComponent struct {
	ID          platform.ID   `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	State       MonitorState  `json:"state"`
	Uptime90d   *ratioJSON    `json:"uptime_90d"`
	Bars        []barResponse `json:"bars"`
}

type publicPage struct {
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Slug        string            `json:"slug"`
	HomepageURL *string           `json:"homepage_url"`
	Banner      Banner            `json:"banner"`
	Components  []publicComponent `json:"components"`
	// Every unresolved incident, however old.
	OpenIncidents []publicIncident `json:"open_incidents"`
	// The newest page of the incident history, open or not. `/incidents` serves the rest.
	Incidents           []publicIncident    `json:"incidents"`
	IncidentsNextCursor *string             `json:"incidents_next_cursor"`
	Maintenances        []publicMaintenance `json:"maintenances"`
}

// An agent counts as online when it sent a heartbeat within this window. Agents send one every 15 s.
const agentOnlineMs = 30_000

type agentResponse struct {
	ID           platform.ID               `json:"id"`
	ProjectID    platform.ID               `json:"project_id"`
	Name         string                    `json:"name"`
	LastSeenAt   *platform.TimestampMillis `json:"last_seen_at"`
	Online       bool                      `json:"online"`
	MonitorCount int64                     `json:"monitor_count"`
	CreatedAt    platform.TimestampMillis  `json:"created_at"`
}

func presentAgent(agent *Agent) agentResponse {
	return agentResponse{
		ID:           agent.ID,
		ProjectID:    agent.ProjectID,
		Name:         agent.Name,
		LastSeenAt:   agent.LastSeenAt,
		Online:       agent.LastSeenAt != nil && platform.Now().Millis()-agent.LastSeenAt.Millis() < agentOnlineMs,
		MonitorCount: agent.MonitorCount,
		CreatedAt:    agent.CreatedAt,
	}
}

// revealRequest adds what an editor sees of the saved request: header names and whether a body is set.
func revealRequest(response *monitorResponse, key platform.AppKey, monitor *Monitor) {
	request, ok := monitor.Request.open(key, monitor.ID)
	if !ok {
		response.RequestUnreadable = true
		return
	}
	for _, header := range request.Headers {
		response.Headers = append(response.Headers, savedHeader{Name: header.Name, HasValue: header.Value != ""})
	}
	response.HasBody = request.Body != ""
}

// WithoutSecrets is the URL without credentials and query string, which often
// carry API tokens. Everything except the editor's monitor view shows monitor
// URLs this way. Text that is no URL, such as a TCP `host:port`, stays as it is.
func WithoutSecrets(raw string) string {
	parsed, err := app.ParseURL(raw)
	if err != nil {
		return raw
	}
	// The serialized user info and host cannot hold a `?`.
	hasQuery := strings.Contains(parsed.Href(true), "?")
	if parsed.Username() == "" && parsed.Password() == "" && !hasQuery {
		return raw
	}
	parsed.SetUsername("")
	parsed.SetPassword("")
	parsed.SetSearch("")
	return parsed.Href(false)
}

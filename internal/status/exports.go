package status

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// The events a notification channel hears.
const (
	EventMonitorDown      = "monitor.down"
	EventMonitorRecovered = "monitor.recovered"
	EventIncidentUpdated  = "incident.updated"
	EventIssueNew         = "issue.new"
	EventIssueRegressed   = "issue.regressed"
	EventTest             = "notification.test"
)

// NotificationPayload is the body of a webhook, and what the other
// providers print as text. Absent parts are left out of the JSON.
type NotificationPayload struct {
	Event    string           `json:"event"`
	SentAt   string           `json:"sent_at"`
	Monitor  *PayloadMonitor  `json:"monitor,omitempty"`
	Check    *PayloadCheck    `json:"check,omitempty"`
	Incident *PayloadIncident `json:"incident,omitempty"`
	Issue    *PayloadIssue    `json:"issue,omitempty"`
	Message  *string          `json:"message,omitempty"`
}

type PayloadMonitor struct {
	ID    string       `json:"id"`
	Name  string       `json:"name"`
	URL   string       `json:"url"`
	State MonitorState `json:"state"`
}

type PayloadCheck struct {
	Status     CheckStatus `json:"status"`
	StatusCode *int64      `json:"status_code"`
	LatencyMs  int64       `json:"latency_ms"`
	Error      *string     `json:"error"`
}

type PayloadIncident struct {
	ID     string         `json:"id"`
	Title  string         `json:"title"`
	Status IncidentStatus `json:"status"`
	Impact IncidentImpact `json:"impact"`
}

// PayloadIssue is an error-tracking issue. It carries the title and culprit, never event data.
type PayloadIssue struct {
	ID      string  `json:"id"`
	ShortID string  `json:"short_id"`
	Title   string  `json:"title"`
	Culprit *string `json:"culprit"`
	Project string  `json:"project"`
	URL     string  `json:"url"`
}

// Deliver records the delivery, then makes the first attempt before it
// returns. A failure that may pass, such as a timeout or HTTP 503, is retried
// from the scheduler. Failures are logged and recorded, not returned.
// (notify::deliver)
func Deliver(ctx context.Context, a *app.App, channel *Channel, payload *NotificationPayload, monitorID, incidentID *platform.ID) {
	id := platform.NewID()
	now := platform.Now()
	body, err := app.MarshalJSON(payload)
	if err == nil {
		err = insertPendingDelivery(ctx, a.DB, id, channel.ID, monitorID, incidentID, payload.Event, string(body),
			now, platform.FromMillis(now.Millis()+leaseMs))
	}
	if err != nil {
		logError("recording notification delivery", err)
		return
	}
	attempt(ctx, a, channel, payload, id, 1, now)
}

// The longest send is a mail, which may take the 60 s of the SMTP timeout.
const deliveryLimit = 2 * time.Minute

// DeliverDetached is Deliver for an alert that must go out after its caller
// ended. Each delivery has its own limit, so a slow channel takes no time
// from the next one.
func DeliverDetached(ctx context.Context, a *app.App, channel *Channel, payload *NotificationPayload, monitorID, incidentID *platform.ID) {
	ctx, cancel := app.Detached(ctx, deliveryLimit)
	defer cancel()
	Deliver(ctx, a, channel, payload, monitorID, incidentID)
}

// ChannelsForIssues lists the enabled channels of the project's workspace
// that take error-tracking issues. Monitor links do not narrow them.
// (repo::channels_for_issues)
func ChannelsForIssues(ctx context.Context, db platform.Querier, key platform.AppKey, projectID platform.ID) ([]Channel, error) {
	rows, err := db.QueryContext(ctx,
		"SELECT "+channelColumns+" FROM notifications n "+
			"WHERE n.enabled = 1 AND n.error_issues = 1 "+
			"AND n.workspace_id = (SELECT workspace_id FROM projects WHERE id = $1)", projectID.String())
	return collect(rows, err, scanChannel(key))
}

// ProjectLabel is the project's name and workspace. found is false when no
// such project exists. (repo::project_label)
func ProjectLabel(ctx context.Context, db platform.Querier, projectID platform.ID) (name string, workspaceID platform.ID, found bool, err error) {
	err = db.QueryRowContext(ctx, "SELECT name, workspace_id FROM projects WHERE id = $1", projectID.String()).Scan(&name, &workspaceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", platform.ID{}, false, nil
	}
	return name, workspaceID, err == nil, err
}

// PageBanner is the single banner of a public status page, from the worst
// signal among its monitors' states and the impacts of its open incidents:
// `operational`, `degraded`, `partial_outage`, or `major_outage`.
// (page_banner of crates/status/src/banner.rs)
func PageBanner(states []MonitorState, impacts []IncidentImpact) string {
	return string(BannerOf(states, impacts))
}

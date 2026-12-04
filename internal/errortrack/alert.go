package errortrack

import (
	"context"
	"log/slog"
	"strings"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/status"
)

// sendIssueAlert tells the project's channels about a new or regressed issue.
// The alert leaves the ingest request at once, and each project gets a capped
// number per hour.
func sendIssueAlert(ctx context.Context, a *app.App, target *errorApp, alert issueAlert) {
	projectID := target.ProjectID
	if !a.Limits.IssueAlert.Check(projectID.String()).Allowed {
		slog.Warn("issue alert dropped: the project reached its alerts for this hour",
			"project", projectID.String(), "issue", alert.shortID, "per_hour", app.IssueAlertsPerHour)
		return
	}
	app.Go("issue alert", func() {
		if err := fanout(ctx, a, projectID, alert); err != nil {
			slog.Error("sending an issue alert", "error", err)
		}
	})
}

// fanout runs after the ingest request ended, so it does not end with ctx.
func fanout(parent context.Context, a *app.App, projectID platform.ID, alert issueAlert) error {
	ctx, cancel := app.Detached(parent, app.DetachedQueries)
	defer cancel()
	channels, err := status.ChannelsForIssues(ctx, a.DB, a.Config.AppKey, projectID)
	if err != nil || len(channels) == 0 {
		return err
	}
	project, workspaceID, found, err := status.ProjectLabel(ctx, a.DB, projectID)
	if err != nil || !found {
		return err
	}
	origin := strings.TrimRight(a.Config.PublicOrigin, "/")
	payload := &status.NotificationPayload{
		Event:  alert.event,
		SentAt: platform.Now().String(),
		Issue: &status.PayloadIssue{
			ID:      alert.issueID,
			ShortID: alert.shortID,
			Title:   alert.title,
			Culprit: alert.culprit,
			Project: project,
			URL:     origin + "/errors/" + alert.issueID + "?workspace=" + workspaceID.String(),
		},
	}
	for i := range channels {
		status.DeliverDetached(parent, a, &channels[i], payload, nil, nil)
	}
	return nil
}

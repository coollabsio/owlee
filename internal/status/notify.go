package status

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coollabsio/owlee/internal/accounts"
	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

func logError(message string, err error) {
	slog.Error(message, "error", err)
}

// fanout sends to the channels of the workspace that owns projectID. Each
// delivery has its own limit and does not end with ctx.
func fanout(ctx context.Context, a *app.App, payload *NotificationPayload, projectID platform.ID, monitorID, incidentID *platform.ID) {
	channels, err := channelsForMonitor(ctx, a.DB, a.Config.AppKey, projectID, monitorID)
	if err != nil {
		logError("loading notification channels", err)
		return
	}
	for index := range channels {
		DeliverDetached(ctx, a, &channels[index], payload, monitorID, incidentID)
	}
}

// A started attempt holds its delivery this long. A process that dies
// mid-send leaves the delivery for a retry after it.
const leaseMs = 120_000

// After attempt n fails, attempt n + 1 waits retryDelaysMs[n - 1]. The
// attempt after the last delay is final, so a delivery gets four.
var retryDelaysMs = [3]int64{60_000, 300_000, 1_800_000}

// How many deliveries one process sends at a time. A delivery that finds no
// free slot stays due for the next run.
const deliverySlots = 10

type senders struct{ slots chan struct{} }

func sendersOf(a *app.App) *senders {
	return app.State(a, func(*app.App) *senders { return &senders{slots: make(chan struct{}, deliverySlots)} })
}

// sendDue sends the deliveries that are due at now, apart from the caller. The
// scheduler calls it on every tick, and an alert calls it after it queued its
// deliveries, so they go out at once.
func sendDue(ctx context.Context, a *app.App, now platform.TimestampMillis) {
	app.Go("notification send", func() {
		if _, err := retryDue(ctx, a, now); err != nil {
			logError("notification send failed", err)
		}
	})
}

// retryDue sends the pending deliveries that are due at now, side by side,
// and waits for them. Each one is claimed first, so two runs never send the
// same attempt.
//
// The work does not end with ctx: a send that is cut off would be recorded as
// failed. The list and each delivery have their own limit.
func retryDue(ctx context.Context, a *app.App, now platform.TimestampMillis) (int, error) {
	list, cancel := app.Detached(ctx, app.DetachedQueries)
	due, err := dueDeliveries(list, a.DB, now.Millis(), 20)
	cancel()
	if err != nil {
		return 0, err
	}
	slots := sendersOf(a).slots
	var sends sync.WaitGroup
	var sent atomic.Int64
	var failed error
	var mu sync.Mutex
claiming:
	for index := range due {
		select {
		case slots <- struct{}{}:
		default:
			break claiming
		}
		delivery := &due[index]
		sends.Add(1)
		app.Go("notification send", func() {
			defer sends.Done()
			defer func() { <-slots }()
			retried, err := retryOne(ctx, a, delivery, now)
			if retried {
				sent.Add(1)
			}
			if err != nil {
				mu.Lock()
				failed = errors.Join(failed, err)
				mu.Unlock()
			}
		})
	}
	sends.Wait()
	return int(sent.Load()), failed
}

func retryOne(ctx context.Context, a *app.App, delivery *dueDelivery, now platform.TimestampMillis) (bool, error) {
	ctx, cancel := app.Detached(ctx, deliveryLimit)
	defer cancel()
	claimed, err := claimDelivery(ctx, a.DB, delivery.ID, delivery.NextAttemptAt, now.Millis()+leaseMs)
	if err != nil || !claimed {
		return false, err
	}
	channel, err := channelByID(ctx, a.DB, a.Config.AppKey, delivery.NotificationID)
	if err != nil || channel == nil {
		return false, err
	}
	if !channel.Enabled {
		reason := "the channel was turned off before the retry"
		return false, settleDelivery(ctx, a.DB, delivery.ID, "skipped", &reason, nil)
	}
	payload, err := parsePayload(delivery.PayloadJSON)
	if err != nil {
		reason := "the stored payload does not parse: " + err.Error()
		return false, settleDelivery(ctx, a.DB, delivery.ID, "failed", &reason, nil)
	}
	attempt(ctx, a, channel, payload, delivery.ID, delivery.Attempts+1, now)
	return true, nil
}

func parsePayload(text string) (*NotificationPayload, error) {
	var required struct {
		Event  *string `json:"event"`
		SentAt *string `json:"sent_at"`
	}
	if err := json.Unmarshal([]byte(text), &required); err != nil {
		return nil, err
	}
	if required.Event == nil {
		return nil, errors.New("missing field `event`")
	}
	if required.SentAt == nil {
		return nil, errors.New("missing field `sent_at`")
	}
	var payload NotificationPayload
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return nil, err
	}
	return &payload, nil
}

// attempt makes one send and records how it ended. number counts from 1.
func attempt(ctx context.Context, a *app.App, channel *Channel, payload *NotificationPayload, id platform.ID, number int64, now platform.TimestampMillis) {
	status, reason, next := "sent", (*string)(nil), (*platform.TimestampMillis)(nil)
	skipped, failed := send(ctx, a, channel, payload)
	if failed != nil && errors.Is(ctx.Err(), context.Canceled) {
		// The caller's request ended during the send. The delivery stays pending
		// and the retry takes it when its lease ends.
		return
	}
	switch {
	case failed != nil:
		status, reason = "failed", &failed.reason
		if failed.transient && payload.Event != EventTest && number >= 1 && number <= int64(len(retryDelaysMs)) {
			retryAt := platform.FromMillis(now.Millis() + retryDelaysMs[number-1])
			status, next = "pending", &retryAt
		}
	case skipped != "":
		status, reason = "skipped", &skipped
	}
	// The outcome of a send that happened must be recorded even when the
	// caller's request ended meanwhile, or the retry would send it again.
	settle, cancel := app.Detached(ctx, app.DetachedQueries)
	defer cancel()
	if err := settleDelivery(settle, a.DB, id, status, reason, next); err != nil {
		logError("recording notification delivery", err)
	}
}

// failure is a send that did not work. Transient failures may pass on a later
// attempt. The rest, such as a bad URL or HTTP 404, fail the same way every time.
type failure struct {
	reason    string
	transient bool
	// The HTTP status of the response, 0 when no response came.
	status int
}

func permanent(reason string) *failure { return &failure{reason: reason} }

func httpFailure(status int, what string) *failure {
	return &failure{
		reason:    fmt.Sprintf("%s returned HTTP %s", what, statusLine(status)),
		transient: status >= 500 && status <= 599 || status == http.StatusTooManyRequests || status == http.StatusRequestTimeout,
		status:    status,
	}
}

// statusLine prints a status with its reason phrase, as `503 Service Unavailable`.
func statusLine(status int) string {
	reason := http.StatusText(status)
	if reason == "" {
		reason = "<unknown status code>"
	}
	return fmt.Sprintf("%d %s", status, reason)
}

// send returns the reason of a skip, or the failure. Both empty means sent.
func send(ctx context.Context, a *app.App, channel *Channel, payload *NotificationPayload) (skipped string, failed *failure) {
	if channel.Config == nil {
		return "", permanent("the channel settings do not open with OWLEE_APP_KEY. Edit the channel and enter its URL again.")
	}
	subject, text := plain(payload)
	switch channel.Provider {
	case "email":
		to, hasRecipient := channel.configText("to")
		// A missing mail server skips the delivery before the recipient is
		// read, and only SendMail knows whether one is configured. With no
		// recipient it fails on the empty address before it connects.
		err := accounts.SendMail(ctx, a, to, subject, text)
		var mailError *accounts.MailError
		switch {
		case err == nil:
			return "", nil
		case errors.Is(err, accounts.ErrNoSMTP):
			return accounts.ErrNoSMTP.Error(), nil
		case !hasRecipient:
			return "", permanent("email channel is missing a recipient")
		case errors.As(err, &mailError):
			return "", &failure{reason: mailError.Reason, transient: mailError.Transient}
		default:
			return "", permanent(trimChars(err.Error(), 500))
		}
	case "webhook":
		target, problem := webhookURL(a, channel)
		if problem != nil {
			return "", problem
		}
		body, err := app.MarshalJSON(payload)
		if err != nil {
			return "", permanent(err.Error())
		}
		header := http.Header{"Content-Type": {"application/json"}}
		if secret, _ := channel.configText("secret"); secret != "" {
			header.Set("X-Owlee-Signature", "sha256="+SignBody(secret, body))
		}
		return "", post(ctx, a, target, header, body, "webhook")
	case "slack":
		target, problem := webhookURL(a, channel)
		if problem != nil {
			return "", problem
		}
		return "", post(ctx, a, target, http.Header{"Content-Type": {"application/json"}}, slackBody(text), "endpoint")
	case "discord":
		target, problem := webhookURL(a, channel)
		if problem != nil {
			return "", problem
		}
		return "", post(ctx, a, target, http.Header{"Content-Type": {"application/json"}}, discordBody(text), "endpoint")
	case "telegram":
		token, _ := channel.configText("token")
		chatID, _ := channel.configText("chat_id")
		threadID, _ := channel.configText("thread_id")
		target := "https://api.telegram.org/bot" + token + "/sendMessage"
		failed := post(ctx, a, target, http.Header{"Content-Type": {"application/json"}}, telegramBody(chatID, threadID, text), "Telegram")
		return "", telegramFailure(failed, token)
	case "ntfy":
		server, _ := channel.configText("server_url")
		if problem := outboundURL(a, server); problem != nil {
			return "", problem
		}
		topic, _ := channel.configText("topic")
		header := http.Header{"Content-Type": {"application/json"}}
		if token, _ := channel.configText("token"); token != "" {
			header.Set("Authorization", "Bearer "+token)
		}
		click := ""
		if payload.Issue != nil {
			click = payload.Issue.URL
		} else if payload.Monitor != nil && a.Config.PublicOrigin != "" {
			click = strings.TrimRight(a.Config.PublicOrigin, "/") + "/monitors/" + payload.Monitor.ID + "?workspace=" + channel.WorkspaceID.String()
		}
		return "", ntfyFailure(post(ctx, a, server+"/", header, ntfyBody(topic, click, payload), "ntfy"))
	default:
		return "", permanent("unknown provider " + channel.Provider)
	}
}

func post(ctx context.Context, a *app.App, target string, header http.Header, body []byte, what string) *failure {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := app.NewRequest(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return &failure{reason: trimChars(err.Error(), 500), transient: true}
	}
	request.Header.Set("Accept", "*/*")
	for name, values := range header {
		request.Header[name] = values
	}
	// A member chose this URL. Host names resolve through a client that dials
	// public addresses only, or with private webhooks allowed, no link-local or
	// cloud metadata address.
	client := a.HTTP.Webhook
	if a.Config.AllowPrivateWebhooks {
		client = a.HTTP.PrivateWebhook
	}
	response, err := client.Do(request)
	if err != nil {
		return requestError(err)
	}
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return httpFailure(response.StatusCode, what)
	}
	return nil
}

// slackBody escapes what Slack parses: names, titles, and culprits come from
// users and from public error ingest, and Slack reads `<!channel>` and `<@U1>`
// as mentions.
func slackBody(text string) []byte {
	escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)
	body, _ := app.MarshalJSON(map[string]string{"text": escaped})
	return body
}

// discordBody has an empty `parse` list, which turns off `@everyone`, `@here`, and role and user pings.
func discordBody(text string) []byte {
	body, _ := app.MarshalJSON(map[string]any{
		"content":          trimChars(text, 1900),
		"allowed_mentions": map[string]any{"parse": []string{}},
	})
	return body
}

// telegramBody sends plain text, with no parse_mode, so names and error
// messages need no escaping. Telegram takes up to 4096 characters.
func telegramBody(chatID, threadID, text string) []byte {
	body := map[string]any{"chat_id": chatID, "text": trimChars(text, 4000)}
	if thread, err := strconv.ParseInt(threadID, 10, 64); err == nil {
		body["message_thread_id"] = thread
	}
	encoded, _ := app.MarshalJSON(body)
	return encoded
}

// telegramFailure removes the bot token, which is in the request path, from
// the reason, and names what to check after the errors of a wrong setup.
func telegramFailure(failed *failure, token string) *failure {
	if failed == nil {
		return nil
	}
	if token != "" {
		failed.reason = strings.ReplaceAll(failed.reason, token, "<token>")
	}
	switch failed.status {
	case http.StatusUnauthorized, http.StatusNotFound:
		failed.reason += ". Check the bot token."
	case http.StatusBadRequest:
		failed.reason += ". Check the chat ID and the message thread ID."
	case http.StatusForbidden:
		failed.reason += ". Add the bot to the chat."
	}
	return failed
}

// ntfyBody publishes to the JSON endpoint of the server root, so UTF-8 titles
// need no header encoding. The subject is the title, which ntfy rejects over
// 1024 bytes, and ntfy sends a message over 4096 bytes as an attachment.
func ntfyBody(topic, click string, payload *NotificationPayload) []byte {
	subject, text := plain(payload)
	message := strings.TrimLeft(strings.TrimPrefix(text, subject), "\n")
	if message == "" {
		message = subject
	}
	if len(message) > 4000 {
		message = strings.ToValidUTF8(message[:4000], "")
	}
	title := subject
	if len(title) > 1024 {
		title = strings.ToValidUTF8(title[:1024], "")
	}
	body := map[string]any{"topic": topic, "title": title, "message": message, "priority": 3}
	switch payload.Event {
	case EventMonitorDown:
		body["priority"], body["tags"] = 5, []string{"rotating_light"}
	case EventIssueNew, EventIssueRegressed:
		body["priority"], body["tags"] = 4, []string{"rotating_light"}
	case EventIncidentUpdated:
		body["priority"] = 4
	case EventMonitorRecovered:
		body["tags"] = []string{"white_check_mark"}
	}
	if click != "" {
		body["click"] = click
	}
	encoded, _ := app.MarshalJSON(body)
	return encoded
}

// ntfyFailure names what to check after the errors of a wrong setup. The
// access token is in a header, which no failure reason carries.
func ntfyFailure(failed *failure) *failure {
	if failed == nil {
		return nil
	}
	switch failed.status {
	case http.StatusUnauthorized, http.StatusForbidden:
		failed.reason += ". Check the access token and the access rules of the topic."
	case http.StatusNotFound:
		failed.reason += ". Check the server URL."
	}
	return failed
}

func webhookURL(a *app.App, channel *Channel) (string, *failure) {
	target, _ := channel.configText("url")
	return target, outboundURL(a, target)
}

// outboundURL checks a URL that a member chose, again at each send.
func outboundURL(a *app.App, target string) *failure {
	if !(strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://")) {
		return permanent("notification URL must start with http:// or https://")
	}
	if !a.Config.AllowPrivateWebhooks {
		if err := app.CheckWebhookURL(target); err != nil {
			return permanent(err.Error())
		}
	}
	return nil
}

// plain is the subject and the text of a payload for mail, Slack, Discord, Telegram, and ntfy.
func plain(payload *NotificationPayload) (subject, text string) {
	name := "Owlee"
	if payload.Monitor != nil {
		name = payload.Monitor.Name
	} else if payload.Issue != nil {
		name = payload.Issue.ShortID + " " + payload.Issue.Title
	}
	switch payload.Event {
	case EventMonitorDown:
		subject = "[Owlee] " + name + " is down"
	case EventMonitorRecovered:
		subject = "[Owlee] " + name + " recovered"
	case EventIncidentUpdated:
		subject = "[Owlee] Incident update: " + name
	case EventIssueNew:
		subject = "[Owlee] New error: " + name
	case EventIssueRegressed:
		subject = "[Owlee] Regressed error: " + name
	case EventTest:
		subject = "[Owlee] Test notification for " + name
	default:
		subject = "[Owlee] " + name
	}
	lines := []string{subject, ""}
	if monitor := payload.Monitor; monitor != nil {
		lines = append(lines, fmt.Sprintf("Monitor: %s (%s)", monitor.Name, monitor.URL), "State: "+string(monitor.State))
	}
	if check := payload.Check; check != nil {
		lines = append(lines, fmt.Sprintf("Check: %s in %dms", check.Status, check.LatencyMs))
		if check.Error != nil {
			lines = append(lines, "Error: "+*check.Error)
		}
	}
	if incident := payload.Incident; incident != nil {
		lines = append(lines, fmt.Sprintf("Incident: %s (%s, %s)", incident.Title, incident.Status, incident.Impact))
	}
	if issue := payload.Issue; issue != nil {
		lines = append(lines, "Project: "+issue.Project, fmt.Sprintf("Issue: %s %s", issue.ShortID, issue.Title))
		if issue.Culprit != nil && *issue.Culprit != "" {
			lines = append(lines, "Culprit: "+*issue.Culprit)
		}
		lines = append(lines, issue.URL)
	}
	if payload.Message != nil {
		lines = append(lines, "", *payload.Message)
	}
	return subject, strings.Join(lines, "\n")
}

// requestError drops the URL: a Slack or Discord path is the credential.
func requestError(err error) *failure {
	return &failure{reason: trimChars(errorChain(err), 500), transient: true}
}

// payloadMonitor carries the monitor URL without its credentials and query
// string, because alerts go to third parties.
func payloadMonitor(monitor *Monitor, state MonitorState) *PayloadMonitor {
	return &PayloadMonitor{ID: monitor.ID.String(), Name: monitor.Name, URL: WithoutSecrets(monitor.URL), State: state}
}

func trimChars(value string, limit int) string {
	count := 0
	for index := range value {
		if count == limit {
			return value[:index]
		}
		count++
	}
	return value
}

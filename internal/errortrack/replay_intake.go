package errortrack

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/quota"
)

// Session replay intake. The envelope route calls replayIntake once for an
// envelope with replay items. A refusal drops only the replay items: it adds
// the `replay` category to `X-Sentry-Rate-Limits` and never changes the
// status that the `event` item gets.

// replayLimit is one `X-Sentry-Rate-Limits` entry for the `replay` category.
type replayLimit struct {
	retryAfterSecs uint64
	scope          string
	reason         string
}

func (l replayLimit) headerEntry() string {
	entry := strconv.FormatUint(max(l.retryAfterSecs, 1), 10) + ":replay:" + l.scope
	if l.reason != "" {
		entry += ":" + l.reason
	}
	return entry
}

// replayItems is the replay items of one envelope. One segment is one
// `replay_event` and one `replay_recording`.
type replayItems struct {
	event     []byte
	recording []byte
	hasEvent  bool
	hasRecord bool
	// A second pair: one envelope carries one segment.
	extra int
	// `replay_video`, sent by the mobile SDKs.
	video bool
}

func replayItemsOf(parsed *envelope) replayItems {
	var items replayItems
	for _, item := range parsed.items {
		switch item.itemType {
		case "replay_event":
			if items.hasEvent {
				items.extra++
			} else {
				items.event, items.hasEvent = item.payload, true
			}
		case "replay_recording":
			if items.hasRecord {
				items.extra++
			} else {
				items.recording, items.hasRecord = item.payload, true
			}
		case "replay_video":
			items.video = true
		}
	}
	return items
}

func (i replayItems) empty() bool {
	return !i.hasEvent && !i.hasRecord && !i.video
}

// replayIntake stores the replay items or says why not. ipKey is the client's
// rate-limit key. errorTokenSpent is whether the envelope also carries an `event`
// or a `check_in`: then the error IP token already paid for the request.
func (h *handlers) replayIntake(ctx context.Context, target *errorApp, items replayItems, errorTokenSpent bool, ipKey string) *replayLimit {
	intake, limits := h.a.ErrorIntake, &h.a.Limits
	for range items.extra {
		intake.Dropped(target.ID, app.DropMalformed)
	}
	if !errorTokenSpent {
		limits.ErrorIP.Refund("error-ip:" + ipKey)
		if ip := limits.ReplayIP.Check("replay-ip:" + ipKey); !ip.Allowed {
			intake.Dropped(target.ID, app.DropClientRateLimit)
			return &replayLimit{retryAfterSecs: ip.RetryAfterSecs, scope: "ip"}
		}
	}
	if bucket := limits.ReplayApp.Check("replay-app:" + target.ID); !bucket.Allowed {
		intake.Dropped(target.ID, app.DropSourceRateLimit)
		return &replayLimit{retryAfterSecs: bucket.RetryAfterSecs, scope: "key"}
	}
	if !target.ReplaysEnabled {
		intake.Dropped(target.ID, app.DropReplaysDisabled)
		return &replayLimit{retryAfterSecs: 86_400, scope: "project", reason: "replays_disabled"}
	}
	if items.video {
		intake.Dropped(target.ID, app.DropUnsupported)
		return nil
	}
	if !items.hasEvent || !items.hasRecord {
		intake.Dropped(target.ID, app.DropMalformed)
		slog.Warn("dropped a replay segment without its event or recording")
		return nil
	}
	segment, err := parseReplay(items.event, items.recording, h.a.Config.Ingest.ReplayMaxSegmentBytes)
	if err != nil {
		intake.Dropped(target.ID, app.DropMalformed)
		slog.Warn("dropped malformed replay segment", "error", err)
		return nil
	}
	if replayFiltered(target, segment) {
		intake.Dropped(target.ID, app.DropFiltered)
		return nil
	}
	caps := replayCaps{hourlyLimit: target.ReplayHourlyLimit, dailyBytes: target.ReplayDailyBytes}
	stored, err := storeSegment(ctx, h.a.DB, h.a.Config.AppKey, target.ID, caps, segment, time.Now().UnixMilli())
	switch {
	case err != nil:
		intake.Dropped(target.ID, app.DropStorageFailed)
		slog.Error("failed to store replay segment", "error", err)
	case stored == segmentHourlyLimit:
		intake.Dropped(target.ID, app.DropReplayHourlyLimit)
		return &replayLimit{retryAfterSecs: quota.SecsUntilNextHour(), scope: "project", reason: "replay_hourly_limit"}
	case stored == segmentDailyBytes:
		intake.Dropped(target.ID, app.DropReplayQuota)
		return &replayLimit{retryAfterSecs: quota.SecsUntilUTCMidnight(), scope: "organization", reason: "quota_exceeded"}
	}
	return nil
}

// replayFiltered runs the filters that read `request.url`, `request.headers`,
// and `user.ip_address` of the `replay_event`. A replay has no stack, so the
// extension filter does not apply.
func replayFiltered(target *errorApp, segment *replaySegment) bool {
	event := normalizeEvent(segment.event)
	for _, filter := range target.InboundFilters {
		if filter != filterBrowserExtensions && filter.matches(event) {
			return true
		}
	}
	return false
}

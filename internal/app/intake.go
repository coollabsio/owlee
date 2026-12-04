package app

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"

	"github.com/coollabsio/owlee/internal/platform"
)

// What the ingest routes (analytics, PostHog, Sentry, OTLP) share: reading a
// capped request body, and the stored and dropped counts. Each route still
// answers in its own protocol.

// ErrBodyUnreadable is a body that could not be read or decoded.
var ErrBodyUnreadable = errors.New("body could not be read or decompressed")

// ReadIngestBody reads at most max bytes, before and after a gzip or deflate
// Content-Encoding is undone. A gzip body without the header is found by its
// magic bytes, as posthog-js sends it. It fails with ErrBodyTooLarge or
// ErrBodyUnreadable. (intake::read_body)
func ReadIngestBody(r *http.Request, max int) ([]byte, error) {
	if declared, ok := HeaderText(r.Header, "Content-Length"); ok {
		if length, err := strconv.ParseUint(declared, 10, 64); err == nil && length > uint64(max) {
			return nil, ErrBodyTooLarge
		}
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, int64(max)+1))
	if len(raw) > max {
		return nil, ErrBodyTooLarge
	}
	if err != nil {
		return nil, ErrBodyUnreadable
	}
	encoding, _ := HeaderText(r.Header, "Content-Encoding")
	body, err := DecodeBody(encoding, raw, max)
	if errors.Is(err, ErrBodyTooLarge) {
		return nil, ErrBodyTooLarge
	}
	if err != nil {
		return nil, errors.Join(ErrBodyUnreadable, err)
	}
	return body, nil
}

// DropReason says why an ingest item was refused. The JSON form is the string.
type DropReason string

const (
	DropClientRateLimit   DropReason = "client_rate_limit"
	DropSourceRateLimit   DropReason = "source_rate_limit"
	DropDailyQuota        DropReason = "daily_quota"
	DropMalformed         DropReason = "malformed"
	DropOriginNotAllowed  DropReason = "origin_not_allowed"
	DropUnverifiedDomain  DropReason = "unverified_domain"
	DropFiltered          DropReason = "filtered"
	DropSpikeProtection   DropReason = "spike_protection"
	DropStorageFailed     DropReason = "storage_failed"
	DropReplaysDisabled   DropReason = "replays_disabled"
	DropReplayHourlyLimit DropReason = "replay_hourly_limit"
	DropReplayQuota       DropReason = "replay_quota"
	// An item type Owlee does not store, such as replay_video.
	DropUnsupported DropReason = "unsupported"
)

// IntakeCounts keeps snake_case keys on every API surface, also the camelCase ones.
type IntakeCounts struct {
	Stored   uint64    `json:"stored"`
	Dropped  uint64    `json:"dropped"`
	LastDrop *LastDrop `json:"last_drop"`
}

type LastDrop struct {
	At     platform.TimestampMillis `json:"at"`
	Reason DropReason               `json:"reason"`
}

// IntakeStats counts stored and dropped items per error project, analytics
// site, or telemetry source, so a refused sender is visible in the UI. The
// counts live in memory and start at zero when the server starts. Only ids
// that exist are recorded, so the map grows with the number of projects.
type IntakeStats struct {
	mu     sync.Mutex
	counts map[string]IntakeCounts
}

func (s *IntakeStats) Stored(id string) { s.StoredMany(id, 1) }

func (s *IntakeStats) StoredMany(id string, count uint64) {
	s.update(id, func(counts *IntakeCounts) { counts.Stored += count })
}

func (s *IntakeStats) Dropped(id string, reason DropReason) { s.DroppedMany(id, 1, reason) }

func (s *IntakeStats) DroppedMany(id string, count uint64, reason DropReason) {
	s.update(id, func(counts *IntakeCounts) {
		counts.Dropped += count
		counts.LastDrop = &LastDrop{At: platform.Now(), Reason: reason}
	})
}

// DroppedIfKnown is for a refusal made before the sender's key is checked,
// when the id is only a claim from the URL. It counts against an id that is
// already tracked, so made-up ids cannot grow the map.
func (s *IntakeStats) DroppedIfKnown(id string, reason DropReason) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if counts, ok := s.counts[id]; ok {
		counts.Dropped++
		counts.LastDrop = &LastDrop{At: platform.Now(), Reason: reason}
		s.counts[id] = counts
	}
}

func (s *IntakeStats) Get(id string) IntakeCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[id]
}

func (s *IntakeStats) update(id string, change func(*IntakeCounts)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.counts == nil {
		s.counts = make(map[string]IntakeCounts)
	}
	counts := s.counts[id]
	change(&counts)
	s.counts[id] = counts
}

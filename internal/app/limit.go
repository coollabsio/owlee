package app

import (
	"math"
	"sort"
	"sync"
	"time"
)

const maxBucketKeys = 10_000

type RateDecision struct {
	Allowed        bool
	RetryAfterSecs uint64
}

type bucket struct {
	updated time.Time
	tokens  float64
}

// TokenBucket is an in-memory rate limit for one Owlee process. A second node
// does not share it, and a restart resets it.
type TokenBucket struct {
	perSec  float64
	burst   float64
	mu      sync.Mutex
	buckets map[string]bucket
}

func PerMinute(perMinute, burst uint32) *TokenBucket {
	return newTokenBucket(float64(max(perMinute, 1))/60.0, burst)
}

func PerHour(perHour, burst uint32) *TokenBucket {
	return newTokenBucket(float64(max(perHour, 1))/3600.0, burst)
}

func newTokenBucket(perSec float64, burst uint32) *TokenBucket {
	return &TokenBucket{perSec: perSec, burst: float64(max(burst, 1)), buckets: make(map[string]bucket)}
}

// Forget drops the bucket, for example after a successful login.
func (t *TokenBucket) Forget(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.buckets, key)
}

// Refund gives back one token that Check took.
func (t *TokenBucket) Refund(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if entry, ok := t.buckets[key]; ok {
		entry.tokens = min(entry.tokens+1, t.burst)
		t.buckets[key] = entry
	}
}

// Check takes one token when the bucket holds at least one.
func (t *TokenBucket) Check(key string) RateDecision {
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, exists := t.buckets[key]
	if !exists {
		if len(t.buckets) >= maxBucketKeys {
			t.evict(now)
		}
		entry = bucket{updated: now, tokens: t.burst}
	}
	level := t.level(entry, now)
	entry = bucket{updated: now, tokens: level}
	decision := RateDecision{Allowed: true}
	if level >= 1 {
		entry.tokens--
	} else {
		decision = RateDecision{RetryAfterSecs: uint64(max(math.Ceil((1-level)/t.perSec), 1))}
	}
	t.buckets[key] = entry
	return decision
}

func (t *TokenBucket) level(entry bucket, now time.Time) float64 {
	return min(entry.tokens+now.Sub(entry.updated).Seconds()*t.perSec, t.burst)
}

// evict frees room without resetting a client that is at its limit, so many
// new keys cannot clear the buckets of the keys being limited.
func (t *TokenBucket) evict(now time.Time) {
	// A bucket that has refilled is the same as a new one.
	for key, entry := range t.buckets {
		if t.level(entry, now) >= t.burst {
			delete(t.buckets, key)
		}
	}
	if len(t.buckets) < maxBucketKeys {
		return
	}
	// Still full: drop the half used least recently. A client that keeps
	// sending while it is limited stays recent, so it stays limited.
	keys := make([]string, 0, len(t.buckets))
	for key := range t.buckets {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return t.buckets[keys[i]].updated.Before(t.buckets[keys[j]].updated) })
	for _, key := range keys[:maxBucketKeys/2] {
		delete(t.buckets, key)
	}
}

package status

import (
	"context"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/coollabsio/owlee/internal/app"
)

const (
	connectivityTimeout = 3 * time.Second
	connectivityCache   = 10 * time.Second
)

// connectivity tells a down target apart from an Owlee host that has lost its network.
type connectivity struct {
	targets []string
	mu      sync.Mutex
	checked bool
	at      time.Time
	last    bool
}

func connectivityOf(a *app.App) *connectivity {
	return app.State(a, func(a *app.App) *connectivity {
		return &connectivity{targets: a.Config.ConnectivityTargets}
	})
}

// online is true when any target accepts a TCP connection, or when no targets
// are configured. Concurrent callers wait on the lock and share one result.
func (c *connectivity) online(ctx context.Context) bool {
	if len(c.targets) == 0 {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.checked && time.Since(c.at) < connectivityCache {
		return c.last
	}
	online := reachAny(ctx, c.targets)
	if !online && !(c.checked && !c.last) {
		slog.Warn("Status host has no network; failed checks are not counted", "targets", c.targets)
	} else if online && c.checked && !c.last {
		slog.Info("Status host network is back")
	}
	c.checked, c.at, c.last = true, time.Now(), online
	return online
}

func reachAny(ctx context.Context, targets []string) bool {
	ctx, cancel := context.WithTimeout(ctx, connectivityTimeout)
	defer cancel()
	results := make(chan bool, len(targets))
	for _, target := range targets {
		app.Go("connectivity check", func() {
			reached := false
			// The reader counts one result per target, also after a panic.
			defer func() { results <- reached }()
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
			if err == nil {
				conn.Close()
			}
			reached = err == nil
		})
	}
	for range targets {
		if <-results {
			return true
		}
	}
	return false
}

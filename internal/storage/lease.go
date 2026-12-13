package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/coollabsio/owlee/internal/app"
	"github.com/coollabsio/owlee/internal/platform"
)

// The mover lease lets one pass or sweep at a time, on any server, move or
// delete objects. Between its checks of a row and its S3 requests no other
// run changes the same keys.
var (
	leaseMs int64 = 60_000
	// A renewal that fails or takes longer than this ends the run, so the run
	// stops before its lease can run out.
	leaseRenewEvery = 15 * time.Second
)

var (
	errLeaseLost = errors.New("the S3 mover lost its lease")
	// errMoverBusy is a run that did not start because another run holds the lease.
	errMoverBusy = errors.New("another S3 mover run holds the lease")
)

// withLease runs work while this run holds the mover lease, and returns
// errMoverBusy without running it while another run holds the lease. The
// context of work ends when a renewal fails, and withLease then returns
// errLeaseLost.
func withLease(ctx context.Context, db *platform.Database, work func(context.Context) error) error {
	owner := platform.NewID().String()
	held, err := takeLease(ctx, db, owner)
	if err != nil {
		return err
	}
	if !held {
		return errMoverBusy
	}
	leased, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop, stopped := make(chan struct{}), make(chan struct{})
	app.Go("S3 mover lease", func() {
		defer close(stopped)
		ticker := time.NewTicker(leaseRenewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if err := renewLease(leased, db, owner); err != nil {
					cancel(fmt.Errorf("%w: %w", errLeaseLost, err))
					return
				}
			}
		}
	})
	err = work(leased)
	close(stop)
	<-stopped
	release, cancelRelease := app.Detached(ctx, app.DetachedQueries)
	defer cancelRelease()
	if _, releaseErr := db.ExecContext(release, "DELETE FROM mover_lock WHERE id = 1 AND owner = $1", owner); releaseErr != nil {
		slog.Warn("the S3 mover lease was not released; it runs out by itself", "error", releaseErr)
	}
	if cause := context.Cause(leased); errors.Is(cause, errLeaseLost) {
		return cause
	}
	return err
}

func takeLease(ctx context.Context, db *platform.Database, owner string) (bool, error) {
	now := platform.Now().Millis()
	var winner string
	err := db.QueryRowContext(ctx,
		"INSERT INTO mover_lock (id, owner, expires_at) VALUES (1, $1, $2) "+
			"ON CONFLICT (id) DO UPDATE SET owner = EXCLUDED.owner, expires_at = EXCLUDED.expires_at "+
			"WHERE mover_lock.expires_at < $3 "+
			"RETURNING owner", owner, now+leaseMs, now).Scan(&winner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// renewLease fails unless owner still holds a lease that has not run out.
func renewLease(ctx context.Context, db *platform.Database, owner string) error {
	ctx, cancel := context.WithTimeout(ctx, leaseRenewEvery)
	defer cancel()
	now := platform.Now().Millis()
	renewed, err := exec(ctx, db,
		"UPDATE mover_lock SET expires_at = $2 WHERE id = 1 AND owner = $1 AND expires_at >= $3",
		owner, now+leaseMs, now)
	if err == nil && renewed == 0 {
		err = errors.New("another run holds it or it ran out")
	}
	return err
}

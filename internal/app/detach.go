package app

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"
)

// Recover ends a panic in the calling goroutine and logs it with its stack.
// Use it as `defer app.Recover(name)`. A panic that reaches the top of a
// goroutine ends the whole process, where the Rust server lost one task.
func Recover(name string) {
	if value := recover(); value != nil {
		slog.Error("background work panicked", "task", name, "panic", fmt.Sprint(value), "stack", string(debug.Stack()))
	}
}

// Go runs fn in a goroutine that survives a panic of fn. Every goroutine of
// the server starts here.
func Go(name string, fn func()) {
	go func() {
		defer Recover(name)
		fn()
	}()
}

// DetachedQueries is the limit of detached work that only talks to the
// database. The Rust server gave up on a connection after 10 s.
const DetachedQueries = time.Minute

// Detached is a context for work that outlives its caller: it does not end
// with ctx, and it ends after limit. The limit is what keeps the work from
// waiting forever for a database connection, which database/sql hands out
// with no timeout of its own.
func Detached(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), limit)
}

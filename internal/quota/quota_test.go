package quota_test

import (
	"context"
	"testing"

	"github.com/coollabsio/owlee/internal/apptest"
	"github.com/coollabsio/owlee/internal/platform"
	"github.com/coollabsio/owlee/internal/quota"
)

func TestReserveStopsAtTheQuota(t *testing.T) {
	apptest.Each(t, func(t *testing.T, env *apptest.Env) {
		ctx := context.Background()
		editor := env.EditorSession(t)
		member := env.MemberSession(t, editor.WorkspaceID)
		if member.ProjectID != editor.ProjectID {
			t.Fatalf("the member sees project %s, the editor made %s", member.ProjectID, editor.ProjectID)
		}
		subject := platform.NewID().String()
		for i, want := range []bool{true, true, false} {
			got, err := quota.Reserve(ctx, env.App.DB, quota.Error, subject, 2)
			if err != nil || got != want {
				t.Fatalf("reserve %d: %v, %v, want %v", i, got, err, want)
			}
		}
		if used, err := quota.Used(ctx, env.App.DB, quota.Error, subject); err != nil || used != 2 {
			t.Fatalf("used = %d, %v", used, err)
		}
		if used, err := quota.Used(ctx, env.App.DB, quota.Analytics, subject); err != nil || used != 0 {
			t.Fatalf("another kind: used = %d, %v", used, err)
		}
	})
	if got := quota.SpikeLimit(0, 0, 240); got != 10 {
		t.Fatalf("an app without history gets a 24th of the daily cap, got %d", got)
	}
	if got := quota.SpikeLimit(168*100, 168*100*100, 240); got != 300 {
		t.Fatalf("a steady 100 per hour allows 300, got %d", got)
	}
}

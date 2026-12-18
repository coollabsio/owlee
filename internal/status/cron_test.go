package status

import (
	"testing"
	"time"
)

func TestNextCronHourly(t *testing.T) {
	after := time.Date(2026, 12, 18, 10, 15, 0, 0, time.UTC)
	next, err := nextCron("0 * * * *", "UTC", after)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("next = %s, want %s", next, want)
	}
}

func TestValidCrontabRejectsAShortExpression(t *testing.T) {
	if err := validCrontab("0 * *"); err == nil {
		t.Fatal("expected an error")
	}
}

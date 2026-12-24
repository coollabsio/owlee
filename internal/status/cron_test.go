package status

import (
	"testing"
	"time"
)

func TestNextCron(t *testing.T) {
	for _, test := range []struct{ name, expr, zone, after, want string }{
		{"hourly", "0 * * * *", "UTC", "2026-12-18T10:15:00Z", "2026-12-18T11:00:00Z"},
		{"strictly after", "0 * * * *", "UTC", "2026-12-18T11:00:00Z", "2026-12-18T12:00:00Z"},
		{"list and range", "0,30 9-10 * * *", "UTC", "2026-12-18T10:30:00Z", "2026-12-19T09:00:00Z"},
		{"step from a value runs to the end", "5/15 * * * *", "UTC", "2026-12-18T10:15:00Z", "2026-12-18T10:20:00Z"},
		{"step past the end keeps the start", "1/255 * * * *", "UTC", "2026-12-18T10:15:00Z", "2026-12-18T11:01:00Z"},
		{"step over a range", "0 8-18/5 * * *", "UTC", "2026-12-18T08:00:00Z", "2026-12-18T13:00:00Z"},
		{"names", "0 3 * JAN mon-Fri", "UTC", "2026-12-18T10:15:00Z", "2027-01-01T03:00:00Z"},
		{"7 is Sunday", "0 0 * * 7", "UTC", "2026-12-18T10:15:00Z", "2026-12-20T00:00:00Z"},
		{"either day field when both are set", "0 0 1 * 1", "UTC", "2026-12-18T10:15:00Z", "2026-12-21T00:00:00Z"},
		{"both day fields when one starts with a star", "0 0 */2 * 1", "UTC", "2026-12-18T10:15:00Z", "2026-12-21T00:00:00Z"},
		{"daily", "@daily", "UTC", "2026-12-18T10:15:00Z", "2026-12-19T00:00:00Z"},
		{"weekly", "@weekly", "UTC", "2026-12-18T10:15:00Z", "2026-12-20T00:00:00Z"},
		{"29 February", "0 0 29 2 *", "UTC", "2026-12-18T10:15:00Z", "2028-02-29T00:00:00Z"},
		{"29 February around 2100", "0 0 29 2 *", "UTC", "2096-03-01T00:00:00Z", "2104-02-29T00:00:00Z"},
		{"29 February on a Sunday", "0 0 29 2 */7", "UTC", "2088-03-01T00:00:00Z", "2128-02-29T00:00:00Z"},
		{"time zone", "0 3 * * *", "Europe/Berlin", "2026-12-18T10:15:00Z", "2026-12-19T02:00:00Z"},
		{"skipped local time", "30 2 * * *", "Europe/Berlin", "2027-03-27T12:00:00Z", "2027-03-29T00:30:00Z"},
		{"repeated local time, before", "30 2 * * *", "Europe/Berlin", "2027-10-30T12:00:00Z", "2027-10-31T00:30:00Z"},
		{"repeated local time, after", "30 2 * * *", "Europe/Berlin", "2027-10-31T00:30:00Z", "2027-11-01T01:30:00Z"},
	} {
		t.Run(test.name, func(t *testing.T) {
			after, err := time.Parse(time.RFC3339, test.after)
			if err != nil {
				t.Fatal(err)
			}
			next, err := nextCron(test.expr, test.zone, after)
			if err != nil {
				t.Fatal(err)
			}
			if got := next.UTC().Format(time.RFC3339); got != test.want {
				t.Fatalf("next = %s, want %s", got, test.want)
			}
		})
	}
}

func TestNextCronRefuses(t *testing.T) {
	for _, expr := range []string{
		"", "0 * *", "60 * * * *", "0 24 * * *", "0 0 0 * *", "0 0 * 13 *", "0 0 * * 8", "*/0 * * * *",
		"5-1 * * * *", "+5 * * * *", "0 0 * * mon/x", ", * * * *", "@reboot", "0 0 30 2 *",
		"1/9223372036854775807 * * * *",
	} {
		if next, err := nextCron(expr, "UTC", time.Unix(0, 0)); err == nil {
			t.Errorf("%q gives %s", expr, next)
		}
	}
	for _, zone := range []string{"Mars/Base", "Local", "../etc/passwd"} {
		if _, err := nextCron("0 * * * *", zone, time.Unix(0, 0)); err == nil {
			t.Errorf("time zone %q is accepted", zone)
		}
	}
}

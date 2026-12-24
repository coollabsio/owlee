package status

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	// Crontab time zones must load on hosts without /usr/share/zoneinfo.
	_ "time/tzdata"
)

func loadTimezone(name string) (*time.Location, error) {
	if name == "" {
		return time.UTC, nil
	}
	// "Local" is the zone of the server, which no user can know.
	if name == "Local" {
		return nil, errors.New("unknown time zone Local")
	}
	return time.LoadLocation(name)
}

var (
	errCrontab         = errors.New("not a 5 field crontab")
	errCrontabNoMatch  = errors.New("the crontab never matches")
	crontabMonths      = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	crontabWeekdays    = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	crontabDescriptors = map[string]string{
		"@hourly":   "0 * * * *",
		"@daily":    "0 0 * * *",
		"@midnight": "0 0 * * *",
		"@weekly":   "0 0 * * 0",
		"@monthly":  "0 0 1 * *",
		"@yearly":   "0 0 1 1 *",
		"@annually": "0 0 1 1 *",
	}
)

// crontab holds one bit per allowed value of each field.
type crontab struct {
	minute, hour, day, month, weekday uint64
	// Both day fields are restricted, so a day that matches either one counts.
	eitherDay bool
}

func parseCrontab(expr string) (*crontab, error) {
	expr = strings.ToLower(strings.TrimSpace(expr))
	if full, ok := crontabDescriptors[expr]; ok {
		expr = full
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, errCrontab
	}
	var c crontab
	for index, field := range []struct {
		bits      *uint64
		low, high int
		names     []string
	}{
		{&c.minute, 0, 59, nil},
		{&c.hour, 0, 23, nil},
		{&c.day, 1, 31, nil},
		{&c.month, 1, 12, crontabMonths},
		{&c.weekday, 0, 7, crontabWeekdays},
	} {
		bits, ok := parseCronField(fields[index], field.low, field.high, field.names)
		if !ok {
			return nil, errCrontab
		}
		*field.bits = bits
	}
	// 7 is Sunday too.
	c.weekday |= c.weekday >> 7 & 1
	c.eitherDay = !strings.HasPrefix(fields[2], "*") && !strings.HasPrefix(fields[4], "*")
	return &c, nil
}

func parseCronField(text string, low, high int, names []string) (bits uint64, ok bool) {
	number := func(text string) (int, bool) {
		if index := slices.Index(names, text); index >= 0 {
			return index + low, true
		}
		value, err := strconv.ParseUint(text, 10, 8)
		return int(value), err == nil && int(value) >= low && int(value) <= high
	}
	for part := range strings.SplitSeq(text, ",") {
		span, stepText, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			value, err := strconv.ParseUint(stepText, 10, 8)
			if err != nil || value == 0 {
				return 0, false
			}
			step = int(value)
		}
		start, end := low, high
		if span != "*" {
			from, to, ranged := strings.Cut(span, "-")
			if start, ok = number(from); !ok {
				return 0, false
			}
			switch {
			case ranged:
				if end, ok = number(to); !ok || end < start {
					return 0, false
				}
			case !stepped:
				end = start
			}
		}
		for value := start; value <= end; value += step {
			bits |= 1 << value
		}
	}
	return bits, true
}

func (c *crontab) onDay(day time.Time) bool {
	if c.month>>int(day.Month())&1 == 0 {
		return false
	}
	date, weekday := c.day>>day.Day()&1 == 1, c.weekday>>int(day.Weekday())&1 == 1
	if c.eitherDay {
		return date || weekday
	}
	return date && weekday
}

// next is the first matching minute after `after`, in loc. A local time that a
// clock change skips does not count, and one that it repeats counts once.
func (c *crontab) next(after time.Time, loc *time.Location) (time.Time, error) {
	local := after.In(loc)
	// 29 February on a given weekday is the rarest date: up to 40 years apart,
	// around 2100.
	for offset := range 40*366 + 1 {
		// Noon exists on each day of each zone.
		day := time.Date(local.Year(), local.Month(), local.Day()+offset, 12, 0, 0, 0, loc)
		if !c.onDay(day) {
			continue
		}
		for hour := range 24 {
			if c.hour>>hour&1 == 0 {
				continue
			}
			for minute := range 60 {
				if c.minute>>minute&1 == 0 {
					continue
				}
				at := firstOccurrence(time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, loc))
				if at.After(after) && at.Hour() == hour && at.Minute() == minute {
					return at, nil
				}
			}
		}
	}
	return time.Time{}, errCrontabNoMatch
}

// firstOccurrence is the earlier of the two instants with the local time of
// `at` when the clock was set back. time.Date gives either one.
func firstOccurrence(at time.Time) time.Time {
	start, _ := at.ZoneBounds()
	if start.IsZero() {
		return at
	}
	_, now := at.Zone()
	_, before := start.Add(-time.Second).Zone()
	if earlier := at.Add(time.Duration(now-before) * time.Second); before > now && earlier.Before(start) {
		return earlier
	}
	return at
}

func nextCron(expr, timezone string, after time.Time) (time.Time, error) {
	parsed, err := parseCrontab(expr)
	if err != nil {
		return time.Time{}, err
	}
	loc, err := loadTimezone(timezone)
	if err != nil {
		return time.Time{}, err
	}
	return parsed.next(after, loc)
}

package status

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	// Crontab time zones must load on hosts without /usr/share/zoneinfo.
	_ "time/tzdata"
)

func loadTimezone(name string) (*time.Location, error) {
	if name == "" || name == "UTC" {
		return time.UTC, nil
	}
	return time.LoadLocation(name)
}

func validCrontab(expr string) error {
	_, err := parseCrontab(expr)
	return err
}

type cronField struct {
	min, max int
	allowed  []bool
}

type crontab struct {
	minute, hour, day, month, weekday cronField
}

func parseCrontab(expr string) (*crontab, error) {
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return nil, fmt.Errorf("crontab needs 5 fields")
	}
	minute, err := parseCronField(parts[0], 0, 59)
	if err != nil {
		return nil, err
	}
	hour, err := parseCronField(parts[1], 0, 23)
	if err != nil {
		return nil, err
	}
	day, err := parseCronField(parts[2], 1, 31)
	if err != nil {
		return nil, err
	}
	month, err := parseCronField(parts[3], 1, 12)
	if err != nil {
		return nil, err
	}
	weekday, err := parseCronField(parts[4], 0, 7)
	if err != nil {
		return nil, err
	}
	if weekday.allowed[7] {
		weekday.allowed[0] = true
	}
	return &crontab{minute: minute, hour: hour, day: day, month: month, weekday: weekday}, nil
}

func parseCronField(text string, min, max int) (cronField, error) {
	field := cronField{min: min, max: max, allowed: make([]bool, max+1)}
	if text == "" {
		return field, fmt.Errorf("empty cron field")
	}
	for _, part := range strings.Split(text, ",") {
		step := 1
		rangeText := part
		if left, right, ok := strings.Cut(part, "/"); ok {
			rangeText = left
			parsed, err := strconv.Atoi(right)
			if err != nil || parsed < 1 {
				return field, fmt.Errorf("bad cron step")
			}
			step = parsed
		}
		start, end := min, max
		switch {
		case rangeText == "*":
		case strings.Contains(rangeText, "-"):
			left, right, _ := strings.Cut(rangeText, "-")
			var err error
			start, err = strconv.Atoi(left)
			if err != nil {
				return field, fmt.Errorf("bad cron range")
			}
			end, err = strconv.Atoi(right)
			if err != nil {
				return field, fmt.Errorf("bad cron range")
			}
		default:
			parsed, err := strconv.Atoi(rangeText)
			if err != nil {
				return field, fmt.Errorf("bad cron value")
			}
			start, end = parsed, parsed
		}
		if start < min || end > max || start > end {
			return field, fmt.Errorf("cron value out of range")
		}
		for value := start; value <= end; value += step {
			field.allowed[value] = true
		}
	}
	any := false
	for value := min; value <= max; value++ {
		if field.allowed[value] {
			any = true
			break
		}
	}
	if !any {
		return field, fmt.Errorf("cron field matches nothing")
	}
	return field, nil
}

func (c *crontab) matches(at time.Time) bool {
	return c.minute.allowed[at.Minute()] &&
		c.hour.allowed[at.Hour()] &&
		c.day.allowed[at.Day()] &&
		c.month.allowed[int(at.Month())] &&
		c.weekday.allowed[int(at.Weekday())]
}

// nextCron is the first matching minute strictly after `after`.
func nextCron(expr, timezone string, after time.Time) (time.Time, error) {
	parsed, err := parseCrontab(expr)
	if err != nil {
		return time.Time{}, err
	}
	loc, err := loadTimezone(timezone)
	if err != nil {
		return time.Time{}, err
	}
	cursor := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	limit := cursor.Add(366 * 24 * time.Hour)
	for cursor.Before(limit) {
		if parsed.matches(cursor) {
			return cursor, nil
		}
		cursor = cursor.Add(time.Minute)
	}
	return time.Time{}, fmt.Errorf("crontab has no occurrence in the next year")
}

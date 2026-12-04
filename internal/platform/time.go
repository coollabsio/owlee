package platform

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TimestampMillis is a UTC timestamp stored as Unix milliseconds. In JSON it
// is RFC 3339 with exactly three fraction digits and a Z suffix.
type TimestampMillis int64

const rfc3339Millis = "2006-01-02T15:04:05.000Z"

func Now() TimestampMillis { return TimestampMillis(time.Now().UnixMilli()) }

func FromMillis(milliseconds int64) TimestampMillis { return TimestampMillis(milliseconds) }

func (t TimestampMillis) Millis() int64 { return int64(t) }

func (t TimestampMillis) Time() time.Time { return time.UnixMilli(int64(t)).UTC() }

// UnixDay is the Unix day number, floored for times before 1970.
func (t TimestampMillis) UnixDay() int64 {
	const day = 86_400_000
	quotient := int64(t) / day
	if int64(t)%day < 0 {
		quotient--
	}
	return quotient
}

func (t TimestampMillis) inRange() bool {
	year := t.Time().Year()
	return year >= 0 && year <= 9999
}

func (t TimestampMillis) String() string {
	if !t.inRange() {
		return fmt.Sprintf("%dms since Unix epoch", int64(t))
	}
	return t.Time().Format(rfc3339Millis)
}

func (t TimestampMillis) MarshalJSON() ([]byte, error) {
	if !t.inRange() {
		return nil, errors.New("timestamp is outside the RFC 3339 range")
	}
	return json.Marshal(t.Time().Format(rfc3339Millis))
}

// The texts of chrono's ParseError, which a Rust API answered with.
var (
	errTimeInvalid    = errors.New("input contains invalid characters")
	errTimeTooShort   = errors.New("premature end of input")
	errTimeTooLong    = errors.New("trailing input")
	errTimeOutOfRange = errors.New("input is out of range")
)

// ParseRFC3339 reads an RFC 3339 time as chrono's `parse_from_rfc3339` does,
// with its errors: the date and the time may also be separated by a
// lowercase `t` or a space, UTC may also be a lowercase `z`, an offset may
// use U+2212 as its minus sign, fraction digits past the ninth are dropped,
// and second 60 is the next second.
func ParseRFC3339(text string) (time.Time, error) {
	if len(text) < 19 {
		return time.Time{}, errTimeTooShort
	}
	number := func(from, to int) (int, error) {
		n := 0
		for i := from; i < to; i++ {
			if text[i] < '0' || text[i] > '9' {
				return 0, errTimeInvalid
			}
			n = n*10 + int(text[i]-'0')
		}
		return n, nil
	}
	expect := func(i int, allowed string) error {
		if !strings.ContainsRune(allowed, rune(text[i])) {
			return errTimeInvalid
		}
		return nil
	}
	year, err := number(0, 4)
	if err != nil {
		return time.Time{}, err
	}
	if err := expect(4, "-"); err != nil {
		return time.Time{}, err
	}
	month, err := number(5, 7)
	if err != nil {
		return time.Time{}, err
	}
	if err := expect(7, "-"); err != nil {
		return time.Time{}, err
	}
	day, err := number(8, 10)
	if err != nil {
		return time.Time{}, err
	}
	if month < 1 || month > 12 || day < 1 || day > time.Date(year, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day() {
		return time.Time{}, errTimeOutOfRange
	}
	if err := expect(10, "tT "); err != nil {
		return time.Time{}, err
	}
	hour, err := number(11, 13)
	if err != nil {
		return time.Time{}, err
	}
	if err := expect(13, ":"); err != nil {
		return time.Time{}, err
	}
	minute, err := number(14, 16)
	if err != nil {
		return time.Time{}, err
	}
	if err := expect(16, ":"); err != nil {
		return time.Time{}, err
	}
	second, err := number(17, 19)
	if err != nil {
		return time.Time{}, err
	}
	nanos := 0
	if second == 60 {
		second, nanos = 59, 1_000_000_000
	}
	rest := text[19:]
	if strings.HasPrefix(rest, ".") {
		rest = rest[1:]
		digits := 0
		fraction := 0
		for digits < len(rest) && digits < 9 && rest[digits] >= '0' && rest[digits] <= '9' {
			fraction = fraction*10 + int(rest[digits]-'0')
			digits++
		}
		switch {
		case rest == "":
			return time.Time{}, errTimeTooShort
		case digits == 0:
			return time.Time{}, errTimeInvalid
		}
		for i := digits; i < 9; i++ {
			fraction *= 10
		}
		nanos += fraction
		rest = strings.TrimLeft(rest[digits:], "0123456789")
	}
	if hour >= 24 || minute >= 60 || second >= 60 || (nanos >= 1_000_000_000 && second != 59) || nanos >= 2_000_000_000 {
		return time.Time{}, errTimeOutOfRange
	}
	offset, err := parseOffset(rest)
	if err != nil {
		return time.Time{}, err
	}
	if offset <= -86_400 || offset >= 86_400 {
		return time.Time{}, errTimeOutOfRange
	}
	return time.Date(year, time.Month(month), day, hour, minute, second, nanos, time.FixedZone("", offset)), nil
}

// parseOffset is chrono's timezone_offset for RFC 3339: Z, or a sign, two
// hour digits, a colon, and two minute digits, with nothing after.
func parseOffset(text string) (int, error) {
	if strings.HasPrefix(text, "Z") || strings.HasPrefix(text, "z") {
		if len(text) > 1 {
			return 0, errTimeTooLong
		}
		return 0, nil
	}
	sign := 1
	switch {
	case text == "":
		return 0, errTimeTooShort
	case text[0] == '+':
		text = text[1:]
	case text[0] == '-':
		sign, text = -1, text[1:]
	case strings.HasPrefix(text, "\u2212"):
		sign, text = -1, text[len("\u2212"):]
	default:
		return 0, errTimeInvalid
	}
	if len(text) < 2 {
		return 0, errTimeTooShort
	}
	if text[0] < '0' || text[0] > '9' || text[1] < '0' || text[1] > '9' {
		return 0, errTimeInvalid
	}
	hours := int(text[0]-'0')*10 + int(text[1]-'0')
	text = text[2:]
	switch {
	case text == "":
		return 0, errTimeTooShort
	case text[0] != ':':
		return 0, errTimeInvalid
	}
	text = text[1:]
	if len(text) < 2 {
		return 0, errTimeTooShort
	}
	switch {
	case text[0] >= '0' && text[0] <= '5' && text[1] >= '0' && text[1] <= '9':
	case text[0] >= '6' && text[0] <= '9' && text[1] >= '0' && text[1] <= '9':
		return 0, errTimeOutOfRange
	default:
		return 0, errTimeInvalid
	}
	minutes := int(text[0]-'0')*10 + int(text[1]-'0')
	if len(text) > 2 {
		return 0, errTimeTooLong
	}
	return sign * (hours*3600 + minutes*60), nil
}

func (t *TimestampMillis) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	parsed, err := ParseRFC3339(text)
	if err != nil {
		return err
	}
	if parsed.Nanosecond()%1_000_000 != 0 {
		return errors.New("timestamp has precision finer than milliseconds")
	}
	*t = TimestampMillis(parsed.UnixMilli())
	return nil
}

// Value binds the timestamp as BIGINT.
func (t TimestampMillis) Value() (driver.Value, error) { return int64(t), nil }

func (t *TimestampMillis) Scan(source any) error {
	value, ok := source.(int64)
	if !ok {
		return fmt.Errorf("cannot scan %T into a TimestampMillis", source)
	}
	*t = TimestampMillis(value)
	return nil
}

// NullTimestamp scans a nullable BIGINT timestamp column.
type NullTimestamp struct {
	Time  TimestampMillis
	Valid bool
}

func (n *NullTimestamp) Scan(source any) error {
	if source == nil {
		*n = NullTimestamp{}
		return nil
	}
	n.Valid = true
	return n.Time.Scan(source)
}

func (n NullTimestamp) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return int64(n.Time), nil
}

// Ptr is nil for NULL, so a JSON field of type *TimestampMillis prints null.
func (n NullTimestamp) Ptr() *TimestampMillis {
	if !n.Valid {
		return nil
	}
	return &n.Time
}

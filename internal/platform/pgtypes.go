package platform

import (
	"database/sql/driver"
	"reflect"
	"strconv"
	"strings"
)

// typed gives each `$N` of a Postgres query the type of its Go argument, as
// `$N::bigint`. sqlx declared parameter types this way, from the Rust value.
// Without it Postgres infers the type from the SQL around the placeholder, so
// `$1 - 1000` is INT4 and a millisecond timestamp overflows it. A nil argument
// gets no cast, so a NULL takes the type of its column. SQLite binds `$N` by
// number and needs no change.
func (b Backend) typed(query string, args []any) string {
	if b != Postgres || len(args) == 0 {
		return query
	}
	casts := make([]string, len(args))
	found := false
	for i, arg := range args {
		casts[i] = postgresCast(arg)
		found = found || casts[i] != ""
	}
	if !found {
		return query
	}
	var out strings.Builder
	out.Grow(len(query) + 12*len(args))
	for i := 0; i < len(query); {
		c := query[i]
		switch {
		case c == '\'' || c == '"':
			end := i + 1
			for end < len(query) {
				if query[end] == c {
					end++
					if end < len(query) && query[end] == c {
						end++
						continue
					}
					break
				}
				end++
			}
			out.WriteString(query[i:end])
			i = end
		case c == '-' && strings.HasPrefix(query[i:], "--"):
			end := strings.IndexByte(query[i:], '\n')
			if end < 0 {
				end = len(query) - i
			}
			out.WriteString(query[i : i+end])
			i += end
		case c == '/' && strings.HasPrefix(query[i:], "/*"):
			end := strings.Index(query[i+2:], "*/")
			if end < 0 {
				end = len(query) - i - 4
			}
			out.WriteString(query[i : i+end+4])
			i += end + 4
		case c == '$' && i+1 < len(query) && query[i+1] >= '0' && query[i+1] <= '9':
			end := i + 1
			for end < len(query) && query[end] >= '0' && query[end] <= '9' {
				end++
			}
			out.WriteString(query[i:end])
			if number, err := strconv.Atoi(query[i+1 : end]); err == nil && number >= 1 && number <= len(casts) && casts[number-1] != "" {
				out.WriteString("::")
				out.WriteString(casts[number-1])
			}
			i = end
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}

func postgresCast(arg any) string {
	if valuer, ok := arg.(driver.Valuer); ok {
		value := reflect.ValueOf(arg)
		if value.Kind() == reflect.Pointer && value.IsNil() {
			return ""
		}
		resolved, err := valuer.Value()
		if err != nil {
			return ""
		}
		arg = resolved
	}
	value := reflect.ValueOf(arg)
	for value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return ""
		}
		value = value.Elem()
	}
	switch value.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "bigint"
	case reflect.Float32, reflect.Float64:
		return "double precision"
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "boolean"
	case reflect.Slice:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return "bytea"
		}
	}
	return ""
}

// Bit is the BIGINT form of a flag column. Never bind a Go bool: Postgres
// refuses a boolean for a BIGINT column.
func Bit(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

// Flag reads a BIGINT flag column.
func Flag(value int64) bool { return value != 0 }

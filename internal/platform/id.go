package platform

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// ID is a time-ordered UUIDv7, stored as canonical lowercase text.
type ID struct{ uuid uuid.UUID }

var (
	ErrIDNotCanonical = errors.New("ID must use the canonical lowercase UUID representation")
	ErrIDNotVersion7  = errors.New("ID must be a UUIDv7")
)

func NewID() ID {
	id, err := uuid.NewV7()
	if err != nil {
		panic("platform: the system random source failed: " + err.Error())
	}
	return ID{id}
}

// ParseID accepts only what ID.String prints: lowercase, hyphenated, version 7.
func ParseID(value string) (ID, error) {
	if message := uuidParseError(value); message != "" {
		return ID{}, errors.New("invalid UUID: " + message)
	}
	parsed, err := uuid.Parse(value)
	if err != nil {
		return ID{}, fmt.Errorf("invalid UUID: %w", err)
	}
	if parsed.String() != value {
		return ID{}, ErrIDNotCanonical
	}
	if parsed.Version() != 7 || parsed.Variant() != uuid.RFC4122 {
		return ID{}, ErrIDNotVersion7
	}
	return ID{parsed}, nil
}

func (id ID) String() string { return id.uuid.String() }

// IsZero reports whether the ID is the zero value, which ParseID never returns.
func (id ID) IsZero() bool { return id.uuid == uuid.Nil }

func (id ID) MarshalJSON() ([]byte, error) { return json.Marshal(id.String()) }

func (id *ID) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	parsed, err := ParseID(text)
	if err != nil {
		return err
	}
	*id = parsed
	return nil
}

func (id ID) MarshalText() ([]byte, error) { return []byte(id.String()), nil }

func (id *ID) UnmarshalText(text []byte) error {
	parsed, err := ParseID(string(text))
	if err != nil {
		return err
	}
	*id = parsed
	return nil
}

// Value binds the ID as TEXT, the type of every id column.
func (id ID) Value() (driver.Value, error) { return id.String(), nil }

// Scan reads a TEXT id column. A value that is not a canonical UUIDv7 is an error.
func (id *ID) Scan(source any) error {
	var text string
	switch value := source.(type) {
	case string:
		text = value
	case []byte:
		text = string(value)
	default:
		return fmt.Errorf("cannot scan %T into an ID", source)
	}
	parsed, err := ParseID(text)
	if err != nil {
		return err
	}
	*id = parsed
	return nil
}

// NullID scans a nullable id column.
type NullID struct {
	ID    ID
	Valid bool
}

func (n *NullID) Scan(source any) error {
	if source == nil {
		*n = NullID{}
		return nil
	}
	n.Valid = true
	return n.ID.Scan(source)
}

func (n NullID) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.ID.String(), nil
}

// Ptr is nil for NULL.
func (n NullID) Ptr() *ID {
	if !n.Valid {
		return nil
	}
	return &n.ID
}

// uuidParseError is the error text of the uuid crate's Uuid::parse_str, which
// the Rust server's ID parsing reported, or "" for a text it reads: 32 hex
// digits, the hyphenated form, braced, or with a urn:uuid: prefix.
func uuidParseError(input string) string {
	hyphenated := func(s string) bool {
		if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
			return false
		}
		return allHex(s[:8] + s[9:13] + s[14:18] + s[19:23] + s[24:])
	}
	switch {
	case len(input) == 32:
		if allHex(input) {
			return ""
		}
	case len(input) == 36:
		if hyphenated(input) {
			return ""
		}
		return uuidErrorText(input, true)
	case len(input) == 38 && input[0] == '{' && input[37] == '}':
		if hyphenated(input[1:37]) {
			return ""
		}
		return uuidErrorText(input[1:37], true)
	case len(input) == 45 && strings.EqualFold(input[:9], "urn:uuid:"):
		if hyphenated(input[9:]) {
			return ""
		}
		return uuidErrorText(input[9:], true)
	}
	return uuidErrorText(input, false)
}

// uuidErrorText is the uuid crate's InvalidUuid::into_err and its Display.
func uuidErrorText(input string, hyphenated bool) string {
	if input == "" || len(input) > 45 {
		return "invalid length: found " + strconv.Itoa(len(input))
	}
	start, end := 0, len(input)
	shaped := hyphenated
	switch {
	case !hyphenated && len(input) >= 2 && input[0] == '{' && input[len(input)-1] == '}':
		start, end, shaped = 1, len(input)-1, true
	case !hyphenated && len(input) >= 9 && strings.EqualFold(input[:9], "urn:uuid:"):
		start, shaped = 9, true
	}
	var groupEnds []int
	hyphens := 0
	for index, character := range input[start:end] {
		switch {
		case character < 0x80 && allHex(string(character)):
		case character == '-':
			shaped = true
			if hyphens < 4 {
				groupEnds = append(groupEnds, index)
			}
			hyphens++
		default:
			return "invalid character: found `" + string(character) + "` at " + strconv.Itoa(index+start)
		}
	}
	if !shaped {
		return "invalid length: found " + strconv.Itoa(len(input))
	}
	if hyphens != 4 {
		return "invalid group count: expected 5, found " + strconv.Itoa(hyphens+1)
	}
	blockStarts := [5]int{0, 9, 14, 19, 24}
	expected := [5]int{8, 4, 4, 4, 12}
	for i := range 4 {
		if groupEnds[i] != blockStarts[i+1]-1 {
			return fmt.Sprintf("invalid group length in group %d: expected %d, found %d", i, expected[i], groupEnds[i]-blockStarts[i])
		}
	}
	return fmt.Sprintf("invalid group length in group 4: expected 12, found %d", end-start-blockStarts[4])
}

func allHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

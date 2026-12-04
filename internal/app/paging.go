package app

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
)

// Cursor is the sort value and id of the last row a page returned. A list
// orders by (key, id) and hands the pair back as an opaque cursor, so rows
// inserted while a reader pages never shift or repeat the rows that follow.
// Cursors are client input: they reach SQL only as bound values.
//
// Exactly one of Int and Text is set. The JSON form is {"k":<int or string>,"id":"…"}.
type Cursor struct {
	Int  *int64
	Text *string
	ID   string
}

func IntCursor(key int64, id string) Cursor   { return Cursor{Int: &key, ID: id} }
func TextCursor(key string, id string) Cursor { return Cursor{Text: &key, ID: id} }

// Ids and sort keys are short. Anything longer was not minted here.
const maxCursorLen = 512

// Encode is unpadded base64url of the JSON form.
func (c Cursor) Encode() string {
	var key any
	if c.Int != nil {
		key = *c.Int
	} else if c.Text != nil {
		key = *c.Text
	}
	encoded, _ := MarshalJSON(struct {
		K  any    `json:"k"`
		ID string `json:"id"`
	}{key, c.ID})
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func decodeCursor(raw string) (Cursor, bool) {
	if len(raw) > maxCursorLen {
		return Cursor{}, false
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil {
		return Cursor{}, false
	}
	var wire struct {
		K  json.RawMessage `json:"k"`
		ID *string         `json:"id"`
	}
	if err := json.Unmarshal(data, &wire); err != nil || wire.ID == nil || len(wire.K) == 0 {
		return Cursor{}, false
	}
	cursor := Cursor{ID: *wire.ID}
	if wire.K[0] == '"' {
		var text string
		if err := json.Unmarshal(wire.K, &text); err != nil {
			return Cursor{}, false
		}
		cursor.Text = &text
	} else {
		number, err := strconv.ParseInt(string(wire.K), 10, 64)
		if err != nil {
			return Cursor{}, false
		}
		cursor.Int = &number
	}
	if cursor.ID == "" {
		return Cursor{}, false
	}
	for _, c := range []byte(cursor.ID) {
		alphanumeric := c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if !alphanumeric && c != '-' && c != '_' {
			return Cursor{}, false
		}
	}
	return cursor, true
}

func badCursor() *Error { return BadRequest("The cursor is not valid for this list") }

// Paging is a parsed page request. Limit is within 1..max.
type Paging struct {
	After *Cursor
	Limit int64
}

// FirstPage is the first page at the list's largest size.
func FirstPage(max int64) Paging { return Paging{Limit: max} }

// PageParams is `?cursor=&limit=` as sent, the route's Query<PageParams>.
type PageParams struct {
	cursor *string
	limit  *int64
}

// QueryPage decodes the PageParams.
func QueryPage(q Query) (PageParams, error) {
	var params PageParams
	return params, q.Decode(OptionalString("cursor", &params.cursor), IntField("limit", &params.limit))
}

// Parse is the page request. An empty cursor is the first page. The limit
// defaults to max and is clamped to 1..max.
func (params PageParams) Parse(max int64) (Paging, error) {
	paging := Paging{Limit: max}
	if params.limit != nil {
		paging.Limit = min(max, *params.limit)
		if paging.Limit < 1 {
			paging.Limit = 1
		}
	}
	if params.cursor != nil && *params.cursor != "" {
		cursor, ok := decodeCursor(*params.cursor)
		if !ok {
			return Paging{}, badCursor()
		}
		paging.After = &cursor
	}
	return paging, nil
}

// ParsePaging decodes the PageParams and parses them at once, for a handler
// whose body parses the page before any other check.
func ParsePaging(q Query, max int64) (Paging, error) {
	params, err := QueryPage(q)
	if err != nil {
		return Paging{}, err
	}
	return params.Parse(max)
}

// IntAfter is the cursor of a list sorted by a number. ok is false on the
// first page. A cursor minted by a text-sorted list is 400.
func (p Paging) IntAfter() (key int64, id string, ok bool, err error) {
	if p.After == nil {
		return 0, "", false, nil
	}
	if p.After.Int == nil {
		return 0, "", false, badCursor()
	}
	return *p.After.Int, p.After.ID, true, nil
}

func (p Paging) TextAfter() (key string, id string, ok bool, err error) {
	if p.After == nil {
		return "", "", false, nil
	}
	if p.After.Text == nil {
		return "", "", false, badCursor()
	}
	return *p.After.Text, p.After.ID, true, nil
}

// Fetch asks the database for one extra row to learn whether another page follows.
func (p Paging) Fetch() int64 { return p.Limit + 1 }

// Paged prints {"items":[…],"next_cursor":…}. next_cursor is null on the last page.
type Paged[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// Finish drops the probe row and names the cursor of the page that follows.
func Finish[T any](p Paging, rows []T, cursor func(T) Cursor) Paged[T] {
	more := int64(len(rows)) > p.Limit
	if more {
		rows = rows[:p.Limit]
	}
	if rows == nil {
		rows = []T{}
	}
	paged := Paged[T]{Items: rows}
	if more && len(rows) > 0 {
		next := cursor(rows[len(rows)-1]).Encode()
		paged.NextCursor = &next
	}
	return paged
}

package app

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/platform"
)

// DefaultBodyLimit is the limit of a JSON body on a route group without its own.
const DefaultBodyLimit = 2 * 1024 * 1024

// WriteJSON writes value with Content-Type application/json, in the bytes of
// MarshalJSON.
func WriteJSON(w http.ResponseWriter, status int, value any) {
	encoded, err := MarshalJSON(value)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		status = http.StatusInternalServerError
		encoded, _ = json.Marshal(platform.ProblemInternal())
	}
	// Above net/http's buffer the body would go chunked; axum sends the length.
	w.Header().Set("Content-Length", strconv.Itoa(len(encoded)))
	w.WriteHeader(status)
	w.Write(encoded)
}

// MarshalJSON prints value as serde_json does: compact, no trailing newline,
// <, >, and & unescaped, and U+2028 and U+2029 raw. encoding/json escapes the
// last two in every string, also inside a json.RawMessage.
func MarshalJSON(value any) (json.RawMessage, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return rawLineSeparators(bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))), nil
}

// rawLineSeparators turns the escapes \u2028 and \u2029 back into the
// characters. It steps over every escape pair, so the text \\u2028 that a
// user wrote stays as it is.
func rawLineSeparators(encoded []byte) []byte {
	if !bytes.Contains(encoded, []byte(`\u202`)) {
		return encoded
	}
	out := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		if encoded[i] != '\\' || i+1 >= len(encoded) {
			out = append(out, encoded[i])
			continue
		}
		switch {
		case bytes.HasPrefix(encoded[i:], []byte(`\u2028`)):
			out = append(out, "\u2028"...)
			i += 5
		case bytes.HasPrefix(encoded[i:], []byte(`\u2029`)):
			out = append(out, "\u2029"...)
			i += 5
		default:
			out = append(out, encoded[i], encoded[i+1])
			i++
		}
	}
	return out
}

// DecodeJSON reads a JSON body into target with the status codes and texts of
// axum's Json extractor, as plain text: 415 without a JSON Content-Type, 413
// over the route's body limit, 400 for text that is not JSON, 422 for JSON of
// the wrong shape. checkSerde words the 400 and 422 as serde_json does; see
// serde.go for how a Go type stands for the Rust type. Keys match field names
// exactly, as serde matches them; encoding/json alone would also take `Name`
// for `name`.
func DecodeJSON(r *http.Request, target any) error {
	if !jsonContentType(r.Header.Get("Content-Type")) {
		return Plain(http.StatusUnsupportedMediaType, "Expected request with `Content-Type: application/json`")
	}
	body, err := ReadBody(r)
	if err != nil {
		return err
	}
	status, text, body := checkSerde(body, reflect.TypeOf(target).Elem())
	if status != 0 {
		return Plain(status, text)
	}
	if err := jsonv2.Unmarshal(body, target, json.DefaultOptionsV1(), jsonv2.MatchCaseInsensitiveNames(false)); err != nil {
		return Plain(http.StatusUnprocessableEntity, "Failed to deserialize the JSON body into the target type: "+err.Error())
	}
	return nil
}

// ReadBody reads the whole body within the route's limit. Over the limit is 413.
func ReadBody(r *http.Request) ([]byte, error) {
	limit := int64(DefaultBodyLimit)
	if route := routeOf(r); route != nil && route.bodyLimit > 0 {
		limit = route.bodyLimit
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, Plain(http.StatusBadRequest, "Failed to buffer the request body: "+err.Error())
	}
	if int64(len(body)) > limit {
		return nil, Plain(http.StatusRequestEntityTooLarge, "Failed to buffer the request body: length limit exceeded")
	}
	return body, nil
}

func jsonContentType(header string) bool {
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return false
	}
	return mediaType == "application/json" || (strings.HasPrefix(mediaType, "application/") && strings.HasSuffix(mediaType, "+json"))
}

// PathID parses the path value as an ID. A value that is not a canonical
// UUIDv7 is 400 in plain text, as axum's Path<Id> rejects it.
func PathID(r *http.Request, name string) (platform.ID, error) {
	id, err := platform.ParseID(r.PathValue(name))
	if err != nil {
		return platform.ID{}, Plain(http.StatusBadRequest, "Invalid URL: "+err.Error())
	}
	return id, nil
}

// BadQuery is the 400 of a query string that does not parse, as axum's Query rejects it.
func BadQuery(detail string) *Error {
	return Plain(http.StatusBadRequest, "Failed to deserialize query string: "+detail)
}

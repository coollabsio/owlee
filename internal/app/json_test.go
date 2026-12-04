package app_test

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/app"
)

func TestWriteJSONPrintsLineSeparatorsRawLikeSerde(t *testing.T) {
	value := struct {
		Raw     string          `json:"raw"`
		Literal string          `json:"literal"`
		Nested  json.RawMessage `json:"nested"`
		HTML    string          `json:"html"`
	}{
		Raw:     "a\u2028b\u2029c",
		Literal: `\u2028 \\u2029`,
		Nested:  json.RawMessage(`{"x":"\u2029"}`),
		HTML:    "<a&b>",
	}
	recorder := httptest.NewRecorder()
	app.WriteJSON(recorder, 201, value)
	want := `{"raw":"a` + "\u2028" + `b` + "\u2029" + `c","literal":"\\u2028 \\\\u2029","nested":{"x":"` + "\u2029" + `"},"html":"<a&b>"}`
	if got := recorder.Body.String(); got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
	if recorder.Code != 201 || recorder.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status %d, content type %q", recorder.Code, recorder.Header().Get("Content-Type"))
	}
}

func TestDecodeJSONMatchesKeysExactlyLikeSerde(t *testing.T) {
	type body struct {
		Name string  `json:"name"`
		Nick *string `json:"nick"`
	}
	decode := func(text string) (body, *httptest.ResponseRecorder) {
		request := httptest.NewRequest("POST", "/api/x", strings.NewReader(text))
		request.Header.Set("Content-Type", "application/json")
		var target body
		recorder := httptest.NewRecorder()
		if err := app.DecodeJSON(request, &target); err != nil {
			app.WriteError(recorder, request, err)
		}
		return target, recorder
	}

	_, recorder := decode(`{"Name":"x"}`)
	if recorder.Code != 422 || recorder.Body.String() != "Failed to deserialize the JSON body into the target type: missing field `name` at line 1 column 12" {
		t.Fatalf("Name for name: %d %q", recorder.Code, recorder.Body.String())
	}

	got, recorder := decode(`{"name":"x","NICK":"y"}`)
	if recorder.Code != 200 || got.Name != "x" || got.Nick != nil {
		t.Fatalf("NICK for nick: %d %q, decoded %+v", recorder.Code, recorder.Body.String(), got)
	}
}

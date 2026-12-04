package app

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/coollabsio/owlee/internal/platform"
)

// The types below mirror the Rust types of the serde oracle that produced the
// expected texts in serde_cases_test.go.

type testRole string

func (testRole) SerdeVariants() []string { return []string{"owner", "admin", "member"} }

type testSingle string

func (testSingle) SerdeVariants() []string { return []string{"only"} }

type numCompare string

func (numCompare) SerdeVariants() []string { return []string{"eq", "not_eq", "gt", "gte", "lt", "lte"} }

type strCompare string

func (strCompare) SerdeVariants() []string {
	return []string{"contains", "not_contains", "eq", "not_eq", "empty", "not_empty"}
}

type assertion struct{}

func (assertion) SerdeTag() (string, []TaggedVariant) {
	type number struct {
		Compare numCompare `json:"compare"`
		Target  int64      `json:"target"`
	}
	type text struct {
		Compare strCompare `json:"compare"`
		Target  string     `json:"target"`
	}
	type header struct {
		Key     string     `json:"key"`
		Compare strCompare `json:"compare"`
		Target  string     `json:"target"`
	}
	return "type", []TaggedVariant{{"status", number{}}, {"body", text{}}, {"header", header{}}, {"latency", number{}}}
}

type projectBody struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

type inner struct {
	A uint32  `json:"a"`
	B *string `json:"b"`
}

type everything struct {
	S          *string                   `json:"s"`
	B          *bool                     `json:"b"`
	U8v        *uint8                    `json:"u8v"`
	U16v       *uint16                   `json:"u16v"`
	U          *uint32                   `json:"u"`
	U64v       *uint64                   `json:"u64v"`
	I32v       *int32                    `json:"i32v"`
	I          *int64                    `json:"i"`
	F          *float64                  `json:"f"`
	Def        uint32                    `json:"def,omitempty"`
	Defs       string                    `json:"defs,omitzero"`
	Role       *testRole                 `json:"role"`
	Single     *testSingle               `json:"single"`
	List       *[]string                 `json:"list"`
	Ints       *[]int64                  `json:"ints"`
	Map        *map[string]uint32        `json:"map"`
	Inner      *inner                    `json:"inner"`
	Inners     *[]inner                  `json:"inners"`
	ID         *platform.ID              `json:"id"`
	IDs        *[]platform.ID            `json:"ids"`
	At         *platform.TimestampMillis `json:"at"`
	Any        *any                      `json:"any"`
	Assertions *[]assertion              `json:"assertions"`
	Req        string                    `json:"req"`
}

type siteBody struct {
	Name   string  `json:"name"`
	Domain string  `json:"domain"`
	Color  *string `json:"color"`
}

type create struct {
	ProjectID string `json:"project_id"`
	siteBody
}

type sourcePatch struct {
	Name       *string        `json:"name"`
	DailyQuota Present[int64] `json:"dailyQuota,omitzero"`
}

var serdeTestTypes = map[string]reflect.Type{
	"ProjectBody": reflect.TypeFor[projectBody](),
	"Everything":  reflect.TypeFor[everything](),
	"Create":      reflect.TypeFor[create](),
	"SourcePatch": reflect.TypeFor[sourcePatch](),
}

func TestCheckSerdeMatchesSerdeJSON(t *testing.T) {
	for _, c := range serdeCases {
		status, text, _ := checkSerde([]byte(c.body), serdeTestTypes[c.typ])
		if status == 0 {
			status, text = 200, "ok"
		}
		if status != c.status || text != c.text {
			t.Errorf("%s %q\n got %d %s\nwant %d %s", c.typ, c.body, status, text, c.status, c.text)
		}
	}
}

func decode[T any](t *testing.T, body string) (T, error) {
	t.Helper()
	request := httptest.NewRequest("POST", "/api/x", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	var target T
	err := DecodeJSON(request, &target)
	return target, err
}

// serde_json also takes a struct as the array of its fields in order, and a
// unit variant as a map from its name to null.
func TestDecodeJSONTakesSerdeSpellings(t *testing.T) {
	type body struct {
		Name  string     `json:"name"`
		Color *string    `json:"color"`
		Role  testRole   `json:"role"`
		Def   int64      `json:"def,omitempty"`
		Roles []testRole `json:"roles"`
	}
	for _, text := range []string{
		`{"name":"a","color":null,"role":"admin","roles":["member","owner"]}`,
		`["a",null,"admin",0,["member","owner"]]`,
		`{"name":"a","color":null,"role":{"admin":null},"roles":[{"member":null},"owner"]}`,
		`["a",null,{"admin":null},0,[{"member":null},{"owner":null}]]`,
	} {
		got, err := decode[body](t, text)
		if err != nil || got.Name != "a" || got.Color != nil || got.Role != "admin" || !reflect.DeepEqual(got.Roles, []testRole{"member", "owner"}) {
			t.Errorf("%s: %+v, %v", text, got, err)
		}
	}
}

func TestPresentTellsAbsentFromNull(t *testing.T) {
	for _, c := range []struct {
		body  string
		set   bool
		value *int64
	}{
		{`{}`, false, nil},
		{`{"dailyQuota":null}`, true, nil},
		{`{"dailyQuota":7}`, true, ptr(int64(7))},
	} {
		got, err := decode[sourcePatch](t, c.body)
		if err != nil || got.DailyQuota.Set != c.set || !reflect.DeepEqual(got.DailyQuota.Value, c.value) {
			t.Errorf("%s: %+v, %v", c.body, got.DailyQuota, err)
		}
	}
}

func ptr[T any](v T) *T { return &v }

package ops

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/coollabsio/owlee/apps/server/openapi"
	"github.com/coollabsio/owlee/internal/app"
)

// openAPIDocument is v1.json with `servers` naming this instance. Rust parses
// it into a serde_json Value, so it prints compact with sorted keys.
type openAPIDocument struct {
	once sync.Once
	body json.RawMessage
	err  error
}

func newOpenAPIDocument(*app.App) *openAPIDocument { return &openAPIDocument{} }

func (d *openAPIDocument) load(publicOrigin string) (json.RawMessage, error) {
	d.once.Do(func() {
		decoder := json.NewDecoder(bytes.NewReader(openapi.V1))
		decoder.UseNumber()
		var document map[string]any
		if d.err = decoder.Decode(&document); d.err != nil {
			return
		}
		origin := strings.TrimRight(publicOrigin, "/")
		document["servers"] = []any{map[string]any{"url": origin + "/api"}}
		d.body, d.err = app.MarshalJSON(document)
	})
	return d.body, d.err
}

// serveOpenAPI answers both `/v1/openapi.json` and `/openapi.json`, which is
// the newest version and moves to v2 when v2 exists.
func serveOpenAPI(a *app.App) app.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		body, err := app.State(a, newOpenAPIDocument).load(a.Config.PublicOrigin)
		if err != nil {
			return err
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cache-Control", "public, max-age=300")
		app.WriteJSON(w, http.StatusOK, body)
		return nil
	}
}

// marshalPretty prints like serde_json::to_string_pretty of a Value.
func marshalPretty(value any) string {
	compact, err := app.MarshalJSON(value)
	if err != nil {
		return ""
	}
	var buffer bytes.Buffer
	json.Indent(&buffer, compact, "", "  ")
	return buffer.String()
}

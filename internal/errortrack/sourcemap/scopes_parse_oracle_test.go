package sourcemap

import (
	"bufio"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

// TestScopesOracle compares extractScopeNames with the output of a build of
// js-source-scopes, the oracle, over a set of files. It runs only when
// SCOPES_ORACLE names a file of oracle output: one JSON line per file,
// {"file","error"} or {"file","scopes":[[start,end,null|[[text,start|null,
// end|null],...]],...]} with the scopes sorted by range.
func TestScopesOracle(t *testing.T) {
	path := os.Getenv("SCOPES_ORACLE")
	if path == "" {
		t.Skip("SCOPES_ORACLE is not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<30)
	compared, differing := 0, 0
	for sc.Scan() {
		var want map[string]any
		if err := json.Unmarshal(sc.Bytes(), &want); err != nil {
			t.Fatal(err)
		}
		file := want["file"].(string)
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		compared++
		got := oracleJSON(t, file, string(src))
		_, wantErr := want["error"]
		_, gotErr := got["error"]
		if wantErr != gotErr || !wantErr && !reflect.DeepEqual(got["scopes"], want["scopes"]) {
			differing++
			t.Errorf("%s: %s", file, firstDifference(got, want))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d files compared, %d differing", compared, differing)
}

// oracleJSON is the oracle output for src, decoded as encoding/json decodes
// the oracle's line.
func oracleJSON(t *testing.T, file, src string) map[string]any {
	scopes, err := extractScopeNames(src)
	out := map[string]any{"file": file}
	if err != nil {
		out["error"] = err.Error()
	} else {
		slices.SortStableFunc(scopes, func(a, b scope) int {
			if a.start != b.start {
				return int(a.start) - int(b.start)
			}
			return int(a.end) - int(b.end)
		})
		list := []any{}
		for _, s := range scopes {
			var name any
			if s.name != nil {
				comps := []any{}
				for _, c := range s.name.components {
					if c.hasRange {
						comps = append(comps, []any{c.text, c.start, c.end})
					} else {
						comps = append(comps, []any{c.text, nil, nil})
					}
				}
				name = comps
			}
			list = append(list, []any{s.start, s.end, name})
		}
		out["scopes"] = list
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func firstDifference(got, want map[string]any) string {
	if e, ok := want["error"]; ok {
		return "oracle error " + e.(string) + ", got scopes"
	}
	if _, ok := got["error"]; ok {
		return "got error, oracle has scopes"
	}
	g, w := got["scopes"].([]any), want["scopes"].([]any)
	for i := 0; i < len(g) || i < len(w); i++ {
		var gi, wi any
		if i < len(g) {
			gi = g[i]
		}
		if i < len(w) {
			wi = w[i]
		}
		if !reflect.DeepEqual(gi, wi) {
			gb, _ := json.Marshal(gi)
			wb, _ := json.Marshal(wi)
			return "scope " + strconv.Itoa(i) + ": got " + string(gb) + ", want " + string(wb)
		}
	}
	return ""
}

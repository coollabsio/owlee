package errortrack

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"testing"

	"github.com/coollabsio/owlee/internal/strictjson"
)

// referenceDecode is decodeValue as it was when it read every document twice:
// strictjson.Parse for the strict checks, then encoding/json for the value.
func referenceDecode(data []byte) (any, error) {
	if _, err := strictjson.Parse(data); err != nil {
		return nil, errNotJSON
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, errNotJSON
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errNotJSON
	}
	return referenceCanonical(value)
}

func referenceCanonical(value any) (any, error) {
	switch value := value.(type) {
	case json.Number:
		return canonicalNumber(string(value))
	case []any:
		for i, item := range value {
			item, err := referenceCanonical(item)
			if err != nil {
				return nil, err
			}
			value[i] = item
		}
	case map[string]any:
		for key, item := range value {
			item, err := referenceCanonical(item)
			if err != nil {
				return nil, err
			}
			value[key] = item
		}
	}
	return value, nil
}

type intakeOutcome struct{ refused, unchanged, changed int }

// checkIntake compares what the intake makes of one body with what it makes
// of the reference decode: the refusal, the decoded value, and the bytes of
// `events.payload`.
func checkIntake(t *testing.T, input string, outcome *intakeOutcome) {
	t.Helper()
	want, wantErr := referenceDecode([]byte(input))
	got, err := decodeValue([]byte(input))
	if err != wantErr {
		t.Errorf("%.80q: decodeValue error %v, reference %v", input, err, wantErr)
		return
	}
	if err != nil {
		outcome.refused++
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%.80q: decodeValue is %s\nreference %s", input, marshalValue(got), marshalValue(want))
		return
	}
	decoded := marshalValue(got)
	wantPayload, payload := storedPayload(normalizeEvent(want).Raw), storedPayload(normalizeEvent(got).Raw)
	if payload != wantPayload {
		t.Errorf("%.80q: stored payload\n got %s\nwant %s", input, payload, wantPayload)
	}
	if after := marshalValue(got); after != decoded {
		t.Errorf("%.80q: storedPayload changed the event it was given", input)
	}
	if payload == decoded {
		outcome.unchanged++
	} else {
		outcome.changed++
	}
}

func TestIntakeMatchesReference(t *testing.T) {
	var outcome intakeOutcome
	count := 3000
	if testing.Short() {
		count = 300
	}
	for _, input := range intakeCorpus(count) {
		checkIntake(t, input, &outcome)
	}
	// Each kind of body has to be there for the comparison to mean anything.
	if outcome.refused < 50 || outcome.unchanged < 20 || outcome.changed < 20 {
		t.Fatalf("corpus: %+v", outcome)
	}
}

func FuzzIntakeMatchesReference(f *testing.F) {
	for _, seed := range intakeSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) { checkIntake(t, input, &intakeOutcome{}) })
}

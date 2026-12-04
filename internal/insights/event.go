package insights

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/coollabsio/owlee/internal/strictjson"
)

// Kinds of insight_event_data.data_type.
const (
	typeString  int64 = 1
	typeNumber  int64 = 2
	typeBoolean int64 = 3
	typeArray   int64 = 5
)

type vitals struct {
	LCP  *float64 `json:"lcp"`
	INP  *float64 `json:"inp"`
	CLS  *float64 `json:"cls"`
	FCP  *float64 `json:"fcp"`
	TTFB *float64 `json:"ttfb"`
}

type dataValue struct {
	key         string
	stringValue string
	numberValue *float64
	dataType    int64
}

// incoming is one event to record: a page event of a site or a click of a link.
type incoming struct {
	siteID, linkID *string
	timestamp      int64
	eventType      string
	sessionID      *string
	pathname       *string
	urlQuery       *string
	title          *string
	hostname       *string
	utm            [5]*string
	referrer       *string
	country        *string
	region         *string
	city           *string
	browser        *string
	os             *string
	device         *string
	screen         *string
	language       *string
	metadata       *string
	vitals         vitals
	data           []dataValue
	// uuid is the PostHog event's uuid, so a resent event is stored once.
	uuid *string
}

// eventPayload is the tracker body. `data` keeps its decoded JSON value.
type eventPayload struct {
	site     string
	kind     string
	url      *string
	referrer *string
	title    *string
	hostname *string
	screen   *string
	language *string
	vitals   *vitals
	data     any
	uuid     *string
}

var errPayload = errors.New("event JSON is invalid")

var payloadFields = []string{"site", "type", "url", "referrer", "title", "hostname", "screen", "language", "vitals", "data"}

// payloadShape is EventPayload for strictjson.CheckStruct. The values of
// unknown keys are skipped without checking their UTF-8, escapes or depth.
var payloadShape = strictjson.Fields{
	"site": nil, "type": nil, "url": nil, "referrer": nil, "title": nil, "hostname": nil, "screen": nil,
	"language": nil, "data": nil,
	"vitals": {"lcp": nil, "inp": nil, "cls": nil, "fcp": nil, "ttfb": nil},
}

// parsePayload reads the body strictly: keys match
// exactly, `site` and `type` are required strings, the rest may be missing or
// null, a known key given twice is an error, and unknown keys are ignored.
func parsePayload(body []byte) (eventPayload, error) {
	if strictjson.CheckStruct(body, payloadShape) != nil {
		return eventPayload{}, errPayload
	}
	fields, err := objectFields(body, payloadFields)
	if err != nil {
		return eventPayload{}, err
	}
	var payload eventPayload
	if !requiredString(fields["site"], &payload.site) || !requiredString(fields["type"], &payload.kind) {
		return eventPayload{}, errPayload
	}
	for name, target := range map[string]**string{
		"url": &payload.url, "referrer": &payload.referrer, "title": &payload.title,
		"hostname": &payload.hostname, "screen": &payload.screen, "language": &payload.language,
	} {
		if !optionalString(fields[name], target) {
			return eventPayload{}, errPayload
		}
	}
	if raw, ok := fields["vitals"]; ok && !isNull(raw) {
		parsed, err := parseVitals(raw)
		if err != nil {
			return eventPayload{}, err
		}
		payload.vitals = &parsed
	}
	if raw, ok := fields["data"]; ok && !isNull(raw) {
		value, err := decodeValue(raw)
		if err != nil {
			return eventPayload{}, errPayload
		}
		payload.data = value
	}
	return payload, nil
}

var vitalFields = []string{"lcp", "inp", "cls", "fcp", "ttfb"}

func parseVitals(raw json.RawMessage) (vitals, error) {
	fields, err := objectFields(raw, vitalFields)
	if err != nil {
		return vitals{}, err
	}
	var out vitals
	for name, target := range map[string]**float64{"lcp": &out.LCP, "inp": &out.INP, "cls": &out.CLS, "fcp": &out.FCP, "ttfb": &out.TTFB} {
		value, ok := fields[name]
		if !ok || isNull(value) {
			continue
		}
		literal := strings.TrimSpace(string(value))
		if literal == "" || !(literal[0] == '-' || literal[0] >= '0' && literal[0] <= '9') {
			return vitals{}, errPayload
		}
		_, parsed, err := jsonNumber(literal)
		if err != nil {
			return vitals{}, errPayload
		}
		*target = &parsed
	}
	return out, nil
}

// objectFields splits a JSON object into its values. A key of known given twice is an error.
func objectFields(raw []byte, known []string) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, errPayload
	}
	fields := map[string]json.RawMessage{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, errPayload
		}
		key, _ := token.(string)
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, errPayload
		}
		if !slices.Contains(known, key) {
			continue
		}
		if _, seen := fields[key]; seen {
			return nil, errPayload
		}
		fields[key] = value
	}
	return fields, nil
}

func isNull(raw json.RawMessage) bool { return strings.TrimSpace(string(raw)) == "null" }

func requiredString(raw json.RawMessage, target *string) bool {
	if raw == nil || isNull(raw) {
		return false
	}
	return json.Unmarshal(raw, target) == nil
}

func optionalString(raw json.RawMessage, target **string) bool {
	if raw == nil || isNull(raw) {
		return true
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	*target = &value
	return true
}

func cleanVitals(in vitals) vitals {
	within := func(value *float64, max float64) *float64 {
		if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 || *value > max {
			return nil
		}
		return value
	}
	return vitals{
		LCP:  within(in.LCP, 60_000),
		INP:  within(in.INP, 60_000),
		CLS:  within(in.CLS, 100),
		FCP:  within(in.FCP, 60_000),
		TTFB: within(in.TTFB, 60_000),
	}
}

const (
	maxDataKeys = 50
	maxDataLen  = 500
)

// flatten turns the `data` object into key paths like `plan.name`, at most 50.
func flatten(value any) []dataValue {
	var out []dataValue
	if object, ok := value.(map[string]any); ok {
		walk(object, "", &out)
	}
	return out
}

func walk(object map[string]any, prefix string, out *[]dataValue) {
	for _, key := range sortedKeys(object) {
		if len(*out) >= maxDataKeys {
			return
		}
		value := object[key]
		if prefix != "" {
			key = prefix + "." + key
		}
		item := dataValue{}
		switch value := value.(type) {
		case map[string]any:
			walk(value, key, out)
			continue
		case nil:
			continue
		case bool:
			item.stringValue, item.dataType = strconv.FormatBool(value), typeBoolean
		case json.Number:
			text, number, _ := jsonNumber(string(value))
			item.stringValue, item.numberValue, item.dataType = text, &number, typeNumber
		case string:
			item.stringValue, item.dataType = value, typeString
		case []any:
			text := jsonString(value)
			if len(text) > maxDataLen {
				continue
			}
			item.stringValue, item.dataType = text, typeArray
		}
		item.key = clip(key, maxDataLen)
		item.stringValue = clip(item.stringValue, maxDataLen)
		*out = append(*out, item)
	}
}

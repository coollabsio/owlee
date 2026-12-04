package errortrack

import "errors"

var (
	errEnvelopeHeader     = errors.New("envelope header is not valid JSON")
	errEnvelopeItemHeader = errors.New("envelope item header is not valid JSON")
	errEnvelopeTruncated  = errors.New("envelope item length exceeds the body")
)

type envelope struct {
	header any
	items  []envelopeItem
}

type envelopeItem struct {
	itemType string
	header   any
	payload  []byte
}

// parseEnvelope parses a Sentry envelope. Unknown item types are returned so
// the caller can ignore them.
func parseEnvelope(data []byte) (*envelope, error) {
	index := 0
	parsed := &envelope{header: map[string]any{}}
	if line := readLine(data, &index); len(line) > 0 {
		header, err := decodeValue(line)
		if err != nil {
			return nil, errEnvelopeHeader
		}
		parsed.header = header
	}
	for index < len(data) {
		if data[index] == '\n' || data[index] == '\r' {
			index++
			continue
		}
		line := readLine(data, &index)
		if len(line) == 0 {
			continue
		}
		header, err := decodeValue(line)
		if err != nil {
			return nil, errEnvelopeItemHeader
		}
		itemType, _ := getString(header, "type")
		var payload []byte
		if length, ok := itemLength(get(header, "length")); ok {
			if length > uint64(len(data)-index) {
				return nil, errEnvelopeTruncated
			}
			end := index + int(length)
			payload = data[index:end]
			index = end
			if index < len(data) && (data[index] == '\n' || data[index] == '\r') {
				if data[index] == '\r' && index+1 < len(data) && data[index+1] == '\n' {
					index += 2
				} else {
					index++
				}
			}
		} else {
			payload = readLine(data, &index)
		}
		parsed.items = append(parsed.items, envelopeItem{itemType: itemType, header: header, payload: payload})
	}
	return parsed, nil
}

func itemLength(value any) (uint64, bool) {
	if length, ok := asU64(value); ok {
		return length, true
	}
	if length, ok := asI64(value); ok && length >= 0 {
		return uint64(length), true
	}
	return 0, false
}

func readLine(data []byte, index *int) []byte {
	if *index >= len(data) {
		return nil
	}
	start := *index
	for *index < len(data) && data[*index] != '\n' {
		*index++
	}
	end := *index
	if *index < len(data) {
		*index++
	}
	if end > start && data[end-1] == '\r' {
		end--
	}
	return data[start:end]
}

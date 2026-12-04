package errortrack

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"math"
	"strings"
)

// The SDK ends a replay after 60 minutes, about 720 segments of 5 seconds.
const maxSegmentID = 999

// nextSegment is the segment id of a PostHog recording: one past the last
// segment the store holds.
const nextSegment = -1

// replayError is a replay item the store refuses. It prints as
// `malformed replay: <reason>`.
type replayError string

func (e replayError) Error() string { return "malformed replay: " + string(e) }

// How the recording bytes are stored and served, as an HTTP `Content-Encoding`.
const (
	// zlib (RFC 1950), which HTTP calls `deflate`.
	encodingDeflate  = "deflate"
	encodingIdentity = "identity"
)

type replaySegment struct {
	// 32 lowercase hex characters.
	replayID string
	// nextSegment for a PostHog recording.
	segmentID  int64
	replayType string
	// Client clock in Unix milliseconds, not clamped.
	timestampMs *int64
	startMs     *int64
	urls        []string
	release     *string
	environment *string
	userAgent   *string
	// The whole `replay_event`, for inbound filters and user hashes. Never stored.
	event    any
	encoding string
	// The recording as the SDK sent it.
	data []byte
}

// userLabel is `user.username`, else `user.email`, else `user.id`.
func (s *replaySegment) userLabel() *string {
	user, ok := lookup(s.event, "user")
	if !ok {
		return nil
	}
	for _, key := range []string{"username", "email", "id"} {
		if label := trimmedText(get(user, key)); label != nil {
			return label
		}
	}
	return nil
}

// parseReplay parses one segment. maxInflated bounds the recording's JSON
// size after inflating.
func parseReplay(eventBytes, recording []byte, maxInflated int) (*replaySegment, error) {
	event, err := decodeValue(eventBytes)
	if err != nil {
		return nil, replayError("replay_event is not JSON")
	}
	replayID, ok := getString(event, "replay_id")
	if !ok || !isReplayID(replayID) {
		return nil, replayError("replay_id is not 32 lowercase hex characters")
	}
	segmentID, ok := segmentIDOf(get(event, "segment_id"))
	if !ok {
		return nil, replayError("segment_id is not an integer from 0 to 999")
	}
	replayType, _ := getString(event, "replay_type")
	if replayType != "session" && replayType != "buffer" {
		return nil, replayError("replay_type is not session or buffer")
	}
	newline := bytes.IndexByte(recording, '\n')
	if newline < 0 {
		return nil, replayError("replay_recording has no header line")
	}
	header, err := decodeValue(recording[:newline])
	if err != nil {
		return nil, replayError("replay_recording header is not JSON")
	}
	if headerSegment, ok := segmentIDOf(get(header, "segment_id")); !ok || headerSegment != segmentID {
		return nil, replayError("segment ids of the two items differ")
	}
	data := recording[newline+1:]
	encoding, err := checkRecording(data, maxInflated)
	if err != nil {
		return nil, err
	}
	segment := &replaySegment{
		replayID:    replayID,
		segmentID:   segmentID,
		replayType:  replayType,
		timestampMs: secondsToMs(get(event, "timestamp")),
		startMs:     secondsToMs(get(event, "replay_start_timestamp")),
		urls:        []string{},
		release:     trimmedText(get(event, "release")),
		environment: trimmedText(get(event, "environment")),
		event:       event,
		encoding:    encoding,
		data:        data,
	}
	if headers, ok := get(get(event, "request"), "headers").(map[string]any); ok {
		for _, name := range sortedKeys(headers) {
			if asciiLower(name) == "user-agent" {
				if agent := trimmedText(headers[name]); agent != nil {
					segment.userAgent = agent
					break
				}
			}
		}
	}
	if urls, ok := getArray(event, "urls"); ok {
		for _, url := range urls {
			if text := trimmedText(url); text != nil {
				segment.urls = append(segment.urls, *text)
			}
		}
	}
	return segment, nil
}

func isReplayID(id string) bool {
	return len(id) == 32 && isLowerHex(id)
}

func segmentIDOf(value any) (int64, bool) {
	id, ok := asU64(value)
	if !ok || id > maxSegmentID {
		return 0, false
	}
	return int64(id), true
}

func secondsToMs(value any) *int64 {
	seconds, ok := asF64(value)
	if !ok || math.IsNaN(seconds) || seconds <= 0 || seconds >= 1e11 {
		return nil
	}
	ms := int64(seconds * 1000)
	return &ms
}

func trimmedText(value any) *string {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	if text = strings.TrimSpace(text); text == "" {
		return nil
	}
	return &text
}

// checkRecording accepts zlib or a plain JSON array. Gzip and raw deflate are
// refused, and the zlib stream must end at the end of the item.
func checkRecording(data []byte, max int) (string, error) {
	switch {
	case len(data) > 0 && data[0] == '[':
		if len(data) > max {
			return "", replayError("recording exceeds the size limit")
		}
		if err := scanArray(bytes.NewReader(data), max); err != nil {
			return "", err
		}
		return encodingIdentity, nil
	case len(data) > 1 && data[0] == 0x78:
		// FDICT: a preset dictionary that no browser has.
		if (uint16(data[0])*256+uint16(data[1]))%31 != 0 || data[1]&0x20 != 0 {
			return "", replayError("recording has a bad zlib header")
		}
		// A bytes.Reader is an io.ByteReader, so the inflater takes no byte
		// past the end of the stream.
		input := bytes.NewReader(data)
		inflater, err := zlib.NewReader(input)
		if err != nil {
			return "", replayError("recording is not a valid zlib stream")
		}
		if err := scanArray(inflater, max); err != nil {
			return "", err
		}
		if input.Len() != 0 {
			return "", replayError("recording has bytes after the zlib stream")
		}
		return encodingDeflate, nil
	}
	return "", replayError("recording is neither zlib nor a JSON array")
}

// sourceReader counts the bytes it hands out and keeps the error of the
// source, so a failed inflate is told from JSON that ends early.
type sourceReader struct {
	source io.Reader
	left   int64
	failed bool
}

func (r *sourceReader) Read(buffer []byte) (int, error) {
	if r.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(buffer)) > r.left {
		buffer = buffer[:r.left]
	}
	n, err := r.source.Read(buffer)
	r.left -= int64(n)
	if err != nil && err != io.EOF {
		r.failed = true
	}
	return n, err
}

// scanArray reads the whole input as one JSON array without building it.
func scanArray(reader io.Reader, max int) error {
	limited := &sourceReader{source: reader, left: int64(max) + 1}
	scan := jsonScanner{reader: bufio.NewReaderSize(limited, 64*1024)}
	parsed := scan.arrayOnly()
	switch {
	case limited.left == 0:
		return replayError("recording exceeds the size limit")
	case limited.failed:
		return replayError("recording is not a valid zlib stream")
	case parsed != nil:
		return replayError("recording is not a JSON array")
	}
	return nil
}

var errNotArray = errors.New("not a JSON array")

// jsonScanner checks JSON syntax from a stream and keeps nothing, so a
// recording of many megabytes costs one read buffer.
type jsonScanner struct {
	reader *bufio.Reader
}

func (s *jsonScanner) arrayOnly() error {
	first, err := s.skipSpace()
	if err != nil {
		return err
	}
	if first != '[' {
		return errNotArray
	}
	if err := s.array(1); err != nil {
		return err
	}
	if _, err := s.skipSpace(); err != io.EOF {
		return errNotArray
	}
	return nil
}

// skipSpace consumes whitespace and returns the byte after it, consumed too.
func (s *jsonScanner) skipSpace() (byte, error) {
	for {
		b, err := s.reader.ReadByte()
		if err != nil {
			return 0, err
		}
		if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
			return b, nil
		}
	}
}

func (s *jsonScanner) value(first byte, depth int) error {
	switch {
	case first == '[':
		return s.array(depth + 1)
	case first == '{':
		return s.object(depth + 1)
	case first == '"':
		return s.text()
	case first == '-' || '0' <= first && first <= '9':
		return s.number(first)
	case first == 't':
		return s.literal("rue")
	case first == 'f':
		return s.literal("alse")
	case first == 'n':
		return s.literal("ull")
	}
	return errNotArray
}

func (s *jsonScanner) array(depth int) error {
	if depth >= maxJSONDepth {
		return errNotArray
	}
	b, err := s.skipSpace()
	if err != nil {
		return err
	}
	if b == ']' {
		return nil
	}
	for {
		if err := s.value(b, depth); err != nil {
			return err
		}
		if b, err = s.skipSpace(); err != nil {
			return err
		}
		if b == ']' {
			return nil
		}
		if b != ',' {
			return errNotArray
		}
		if b, err = s.skipSpace(); err != nil {
			return err
		}
	}
}

func (s *jsonScanner) object(depth int) error {
	if depth >= maxJSONDepth {
		return errNotArray
	}
	b, err := s.skipSpace()
	if err != nil {
		return err
	}
	if b == '}' {
		return nil
	}
	for {
		if b != '"' {
			return errNotArray
		}
		if err := s.text(); err != nil {
			return err
		}
		if b, err = s.skipSpace(); err != nil {
			return err
		}
		if b != ':' {
			return errNotArray
		}
		if b, err = s.skipSpace(); err != nil {
			return err
		}
		if err := s.value(b, depth); err != nil {
			return err
		}
		if b, err = s.skipSpace(); err != nil {
			return err
		}
		if b == '}' {
			return nil
		}
		if b != ',' {
			return errNotArray
		}
		if b, err = s.skipSpace(); err != nil {
			return err
		}
	}
}

// text reads a string after its opening quote.
func (s *jsonScanner) text() error {
	for {
		b, err := s.reader.ReadByte()
		if err != nil {
			return err
		}
		switch {
		case b == '"':
			return nil
		case b < 0x20:
			return errNotArray
		case b == '\\':
			escape, err := s.reader.ReadByte()
			if err != nil {
				return err
			}
			switch escape {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				for range 4 {
					digit, err := s.reader.ReadByte()
					if err != nil {
						return err
					}
					if !('0' <= digit && digit <= '9' || 'a' <= digit && digit <= 'f' || 'A' <= digit && digit <= 'F') {
						return errNotArray
					}
				}
			default:
				return errNotArray
			}
		}
	}
}

func (s *jsonScanner) literal(rest string) error {
	for i := 0; i < len(rest); i++ {
		b, err := s.reader.ReadByte()
		if err != nil {
			return err
		}
		if b != rest[i] {
			return errNotArray
		}
	}
	return nil
}

// number reads a number after its first byte and leaves the byte that ends it
// unread.
func (s *jsonScanner) number(first byte) error {
	digits := func(required bool) error {
		count := 0
		for {
			b, err := s.reader.ReadByte()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if b < '0' || b > '9' {
				s.reader.UnreadByte()
				break
			}
			count++
		}
		if required && count == 0 {
			return errNotArray
		}
		return nil
	}
	peek := func() byte {
		next, err := s.reader.Peek(1)
		if err != nil {
			return 0
		}
		return next[0]
	}
	if first == '-' {
		b, err := s.reader.ReadByte()
		if err != nil {
			return err
		}
		if b < '0' || b > '9' {
			return errNotArray
		}
		first = b
	}
	if first == '0' {
		if next := peek(); '0' <= next && next <= '9' {
			return errNotArray
		}
	} else if err := digits(false); err != nil {
		return err
	}
	if peek() == '.' {
		s.reader.ReadByte()
		if err := digits(true); err != nil {
			return err
		}
	}
	if next := peek(); next == 'e' || next == 'E' {
		s.reader.ReadByte()
		if sign := peek(); sign == '+' || sign == '-' {
			s.reader.ReadByte()
		}
		if err := digits(true); err != nil {
			return err
		}
	}
	return nil
}

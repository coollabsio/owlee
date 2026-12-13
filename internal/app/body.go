package app

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/andybalholm/brotli"
)

// ErrBodyTooLarge is a body that is, or inflates to, more than the limit.
var ErrBodyTooLarge = errors.New("decoded body exceeds the size limit")

// BodyEncodingError is a Content-Encoding the ingest routes do not read.
type BodyEncodingError struct{ Encoding string }

func (e *BodyEncodingError) Error() string { return "unsupported content encoding: " + e.Encoding }

// BodyDecompressError is a body that does not inflate.
type BodyDecompressError struct{ Cause string }

func (e *BodyDecompressError) Error() string { return "failed to decompress body: " + e.Cause }

// DecodeBody decodes an ingest body to at most max bytes. A body that
// inflates past max is refused without being buffered. Without an encoding, a
// body that starts with the gzip magic is gunzipped. `deflate` is zlib, or raw
// deflate when the zlib header is missing. `br` is brotli, which sentry-python
// sends when the brotli module is installed.
func DecodeBody(contentEncoding string, body []byte, max int) ([]byte, error) {
	first, _, _ := strings.Cut(contentEncoding, ",")
	encoding := strings.ToLower(strings.TrimSpace(first))
	switch encoding {
	case "":
		if bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
			return gunzip(body, max)
		}
		if len(body) > max {
			return nil, ErrBodyTooLarge
		}
		return bytes.Clone(body), nil
	case "gzip", "x-gzip":
		return gunzip(body, max)
	case "deflate":
		reader, err := zlib.NewReader(bytes.NewReader(body))
		if err == nil {
			out, err := readLimited(reader, max)
			var decompress *BodyDecompressError
			if !errors.As(err, &decompress) {
				return out, err
			}
		}
		return readLimited(flate.NewReader(bytes.NewReader(body)), max)
	case "br":
		return readLimited(brotli.NewReader(bytes.NewReader(body)), max)
	}
	return nil, &BodyEncodingError{Encoding: encoding}
}

func gunzip(body []byte, max int) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, &BodyDecompressError{Cause: err.Error()}
	}
	// One member, as flate2's GzDecoder reads.
	reader.Multistream(false)
	return readLimited(reader, max)
}

func readLimited(reader io.Reader, max int) ([]byte, error) {
	output, err := io.ReadAll(io.LimitReader(reader, int64(max)+1))
	if len(output) > max {
		return nil, ErrBodyTooLarge
	}
	if err != nil {
		return nil, &BodyDecompressError{Cause: fmt.Sprint(err)}
	}
	return output, nil
}

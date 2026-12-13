package scrub

import (
	"bytes"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// quadraticText, quadraticPrivateKey, and quadraticJWT are Text as it was
// before it remembered its searches. They are the reference for its output.
func quadraticText(text string) string {
	data := []byte(text)
	var out strings.Builder
	copied := 0
	for i := 0; i < len(data); {
		start, end, found := i, 0, false
		if end, found = quadraticPrivateKey(data, i); !found && i > 0 && (data[i] == '=' || data[i] == ':') {
			start, end, found = keyValue(data, i, copied)
		} else if !found && (i == 0 || !alphanumeric(data[i-1])) {
			if end, found = quadraticJWT(data, i); !found {
				if end, found = awsKey(data, i); !found {
					if end, found = card(data, i); !found {
						if end, found = prefixedToken(data, i); !found {
							start, end, found = authScheme(data, i)
						}
					}
				}
			}
		}
		if !found {
			i++
			continue
		}
		out.WriteString(text[copied:start])
		out.WriteString(filtered)
		copied = end
		i = end
	}
	if copied == 0 {
		return text
	}
	out.WriteString(text[copied:])
	return out.String()
}

func quadraticPrivateKey(data []byte, at int) (int, bool) {
	begin := []byte("-----BEGIN ")
	if !bytes.HasPrefix(data[at:], begin) {
		return 0, false
	}
	offset := bytes.Index(data[at+len(begin):], []byte("-----"))
	if offset < 0 {
		return 0, false
	}
	lineEnd := at + len(begin) + offset
	if !bytes.HasSuffix(data[at:lineEnd], []byte("PRIVATE KEY")) {
		return 0, false
	}
	offset = bytes.Index(data[lineEnd:], []byte("-----END "))
	if offset < 0 {
		return 0, false
	}
	endMarker := lineEnd + offset
	offset = bytes.Index(data[endMarker+9:], []byte("-----"))
	if offset < 0 {
		return 0, false
	}
	return endMarker + 9 + offset + 5, true
}

func quadraticJWT(data []byte, at int) (int, bool) {
	if !bytes.HasPrefix(data[at:], []byte("eyJ")) {
		return 0, false
	}
	base64url := func(b byte) bool { return alphanumeric(b) || b == '-' || b == '_' }
	end := at
	for segment := range 3 {
		next := run(data, end, base64url)
		if next-end < 4 {
			return 0, false
		}
		end = next
		if segment < 2 {
			if end >= len(data) || data[end] != '.' {
				return 0, false
			}
			end++
		}
	}
	return end, true
}

var secretPieces = []string{
	"-----BEGIN PRIVATE KEY-----", "-----BEGIN RSA PRIVATE KEY-----", "-----BEGIN CERTIFICATE-----", "-----BEGIN ",
	"-----END PRIVATE KEY-----", "-----END ", "-----", "----", "PRIVATE KEY", "MIIEvQIBADANBg",
	"eyJ", "eyJhbGciOi", "abcd", "ab", ".", "-", "_", "-eyJ", ".eyJabcd",
	"Bearer ", "basic ", "bearer", "AbCdEf123456", "lowercase",
	"AKIAIOSFODNN7EXAMPLE", "ASIA", "4242 4242 4242 4242", "4242-4242-4242-4242", "4242424242424241", "1763726400123",
	" ", "\n", "=", "/", "é", "x",
	// The first two bytes of each shape, alone and in the other case.
	"BEARER ", "Basic ", "bE", "Ba", "b", "e", "ey", "A", "AK", "AKIA", "ASIAIOSFODNN7EXAMPLE", "baſic ", "K",
	"4", "5 ", "6-", "2", "7", "5500 0000 0000 0004", "30569309025904", "4242 4242 4242 424",
	// Keys, values, URLs, and token prefixes.
	"password", "Token", "pass", "bypass", "=", ":", ": ", "://", "@", "&", "\"", "'", "\\", "\\\"", "?", "hunter2", "word",
	"Authorization", "Token ", "_tokens", "max_tokens", "session", "_key", "ghp_", "github_pat_", "sk_live_", "xoxb-", "gh", "sk", "xo", "0123456789", "[Filtered]",
}

func TestTextGivesTheOutputOfTheQuadraticAlgorithm(t *testing.T) {
	corpus := []string{
		"", "plain text", "Authorization: Bearer abc.DEF-123456",
		"-----BEGIN PRIVATE KEY-----\nMIIE\n-----END PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY----- -----END ",
		"-----BEGIN PRIVATE KEY----- -----END x",
		"-----BEGIN PRIVATE KEY----- -----END x-----BEGIN PRIVATE KEY----- -----END y----- tail",
		"token eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl end",
		strings.Repeat("-----BEGIN PRIVATE KEY-----", 40),
		strings.Repeat("-----BEGIN PRIVATE KEY-----", 40) + "-----END ",
		strings.Repeat("-----BEGIN PRIVATE KEY-----", 40) + "-----END " + strings.Repeat("x", 100),
		strings.Repeat("-----BEGIN PRIVATE KEY-----", 40) + "-----END KEY-----" + strings.Repeat("-----BEGIN PRIVATE KEY-----", 40),
		strings.Repeat("-eyJ", 60), strings.Repeat("-eyJ", 60) + ".abcd.efgh", strings.Repeat("-eyJa.", 60),
		strings.Repeat("eyJabcd-", 30) + ".x" + strings.Repeat("-eyJabcd", 30) + ".abcd.abcd",
	}
	random := rand.New(rand.NewPCG(20261125, 1))
	for range 30_000 {
		var text strings.Builder
		for range 1 + random.IntN(24) {
			text.WriteString(secretPieces[random.IntN(len(secretPieces))])
		}
		corpus = append(corpus, text.String())
	}
	changed := 0
	for _, text := range corpus {
		want := quadraticText(text)
		if got := Text(text); got != want {
			t.Fatalf("Text(%q)\n got %q\nwant %q", text, got, want)
		}
		if want != text {
			changed++
		}
	}
	// The corpus is no proof when it holds nothing to filter.
	if changed < len(corpus)/10 {
		t.Fatalf("only %d of %d texts held a secret", changed, len(corpus))
	}
}

func TestTextTakesOnePassOverUnfinishedSecrets(t *testing.T) {
	const size = 1 << 20
	for _, unit := range []string{
		"-----BEGIN PRIVATE KEY-----",
		"-eyJ",
		"-eyJabcd.",
		"password=",
		"password='",
		"x://a:",
		"\\\"token\\\":",
		"ghp_",
	} {
		text := strings.Repeat(unit, size/len(unit))
		for _, tail := range []string{"", "-----END ", "-----END " + strings.Repeat("x", size/4)} {
			started := time.Now()
			Text(text + tail)
			// The quadratic algorithm needed 3.5 s for the first unit at this
			// size and over a minute for the second. One pass takes milliseconds.
			if took := time.Since(started); took > 2*time.Second {
				t.Fatalf("%d MiB of %q with a tail of %d bytes took %v", size>>20, unit, len(tail), took)
			}
		}
	}
}

func TestKeepsItsOutputWhenSecretsAreUnfinishedNestedOrAtTheTextEnd(t *testing.T) {
	begin := "-----BEGIN PRIVATE KEY-----"
	jwt := "eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl"
	for _, tc := range []struct{ text, want string }{
		{"a " + begin + "\nMIIE\n-----END PRIVATE KEY----- b", "a [Filtered] b"},
		{begin + "\nMIIE", "-----BEGIN PRIVATE KEY-----\nMIIE"},
		{begin + " -----END x", "-----BEGIN PRIVATE KEY----- -----END x"},
		{begin + "A-----BEGIN RSA PRIVATE KEY-----B-----END RSA PRIVATE KEY-----C-----END PRIVATE KEY-----", "[Filtered]C-----END PRIVATE KEY-----"},
		{"-----BEGIN CERTIFICATE-----x" + begin + "y-----END PRIVATE KEY-----z-----END CERTIFICATE-----", "-----BEGIN CERTIFICATE-----x[Filtered]z-----END CERTIFICATE-----"},
		{begin + " -----END x" + begin + " -----END y----- tail", "[Filtered]BEGIN PRIVATE KEY----- -----END y----- tail"},
		{begin + begin + begin + "-----END KEY-----" + begin + begin, "[Filtered]-----BEGIN PRIVATE KEY----------BEGIN PRIVATE KEY-----"},
		{begin + " " + jwt + " -----END ", "-----BEGIN PRIVATE KEY----- [Filtered] -----END "},
		{"token " + jwt, "token [Filtered]"},
		{"token eyJhbGciOi.eyJzdWIiOi.", "token eyJhbGciOi.eyJzdWIiOi."},
		{"token eyJhbGciOi.eyJzdWIiOi.abc", "token eyJhbGciOi.eyJzdWIiOi.abc"},
		{"-eyJ-eyJ-eyJ", "-eyJ-eyJ-eyJ"},
		{"-eyJ-eyJ-eyJ.abcd.efgh", "-[Filtered]"},
		{"eyJabcd-eyJabcd.x eyJabcd-eyJabcd.abcd.abcd", "eyJabcd-eyJabcd.x [Filtered]"},
		{"eyJa-eyJa.abc eyJa-eyJa.abcd-eyJa.x", "eyJa-eyJa.abc eyJa-eyJa.abcd-eyJa.x"},
		{"Bearer abc.DEF-123456 " + begin + " " + jwt + " 4242 4242 4242 4242 -----END PRIVATE KEY----- AKIAIOSFODNN7EXAMPLE " + begin,
			"Bearer [Filtered] [Filtered] [Filtered] -----BEGIN PRIVATE KEY-----"},
	} {
		if got := Text(tc.text); got != tc.want {
			t.Errorf("Text(%q)\n got %q\nwant %q", tc.text, got, tc.want)
		}
	}
}

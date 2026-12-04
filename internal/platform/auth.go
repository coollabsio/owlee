package platform

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
	"golang.org/x/crypto/argon2"
)

//go:embed common-passwords-2026-09-04.v1.txt
var commonPasswordList string

var commonPasswords = func() map[string]struct{} {
	set := make(map[string]struct{})
	for line := range strings.Lines(commonPasswordList) {
		line = strings.TrimRight(line, "\r\n")
		set[asciiLower(line)] = struct{}{}
	}
	return set
}()

var (
	ErrPasswordLength  = errors.New("password must contain between 12 and 128 characters")
	ErrPasswordCommon  = errors.New("password is too common")
	ErrPasswordHash    = errors.New("stored password hash is invalid")
	ErrPasswordHashing = errors.New("password hashing failed")
)

const (
	argonTime        = 2
	argonParallelism = 1
	argonSaltLen     = 16
	argonKeyLen      = 32
	argonVersion     = 0x13
)

// PasswordService hashes with Argon2id and prints the PHC string format that
// the Rust `argon2` crate prints: `$argon2id$v=19$m=…,t=…,p=…$salt$hash`,
// base64 without padding.
type PasswordService struct {
	memoryKiB uint32
	time      uint32
}

func NewPasswordService(memoryKiB uint32) (PasswordService, error) {
	if memoryKiB < 8*argonParallelism {
		return PasswordService{}, ErrPasswordHashing
	}
	return PasswordService{memoryKiB: memoryKiB, time: argonTime}, nil
}

// TestingPasswordService uses fast parameters. Not for production data.
func TestingPasswordService() PasswordService {
	return PasswordService{memoryKiB: 32, time: 1}
}

// Hash does not check the password policy. Call Validate first for user input.
func (s PasswordService) Hash(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", ErrPasswordHashing
	}
	key := argon2.IDKey([]byte(password), salt, s.time, s.memoryKiB, argonParallelism, argonKeyLen)
	encode := base64.RawStdEncoding.EncodeToString
	return "$argon2id$v=19$m=" + strconv.FormatUint(uint64(s.memoryKiB), 10) +
		",t=" + strconv.FormatUint(uint64(s.time), 10) +
		",p=" + strconv.Itoa(argonParallelism) +
		"$" + encode(salt) + "$" + encode(key), nil
}

func (s PasswordService) Validate(password string) error {
	length := uniseg.GraphemeClusterCount(password)
	if length < 12 || length > 128 {
		return ErrPasswordLength
	}
	if _, common := commonPasswords[asciiLower(password)]; common {
		return ErrPasswordCommon
	}
	return nil
}

// Verify reads the parameters from the stored hash, so a hash made with other
// memory or time settings still verifies. A string that is not a PHC hash is
// ErrPasswordHash. A well-formed hash this build cannot compute is false.
func (s PasswordService) Verify(password, encoded string) (bool, error) {
	parsed, err := parsePHC(encoded)
	if err != nil {
		return false, ErrPasswordHash
	}
	if parsed.version != argonVersion || len(parsed.hash) < 4 || len(parsed.salt) < 8 ||
		parsed.parallelism < 1 || parsed.parallelism > 255 || parsed.time < 1 ||
		parsed.memory < 8*parsed.parallelism {
		return false, nil
	}
	keyLen := uint32(len(parsed.hash))
	var key []byte
	switch parsed.algorithm {
	case "argon2id":
		key = argon2.IDKey([]byte(password), parsed.salt, parsed.time, parsed.memory, uint8(parsed.parallelism), keyLen)
	case "argon2i":
		key = argon2.Key([]byte(password), parsed.salt, parsed.time, parsed.memory, uint8(parsed.parallelism), keyLen)
	default:
		return false, nil
	}
	return subtle.ConstantTimeCompare(key, parsed.hash) == 1, nil
}

type phcHash struct {
	algorithm   string
	version     uint32
	memory      uint32
	time        uint32
	parallelism uint32
	salt        []byte
	hash        []byte
}

// parsePHC reads `$id[$v=N]$k=v,…$salt$hash`. Without a version field the
// version is 0x10, as in the PHC specification of Argon2.
func parsePHC(encoded string) (phcHash, error) {
	invalid := errors.New("not a PHC hash")
	fields := strings.Split(encoded, "$")
	if len(fields) < 5 || len(fields) > 6 || fields[0] != "" {
		return phcHash{}, invalid
	}
	parsed := phcHash{algorithm: fields[1], version: 0x10}
	rest := fields[2:]
	if text, ok := strings.CutPrefix(rest[0], "v="); ok {
		version, err := parseDecimal(text)
		if err != nil {
			return phcHash{}, invalid
		}
		parsed.version = version
		rest = rest[1:]
	}
	if len(rest) != 3 {
		return phcHash{}, invalid
	}
	seen := map[string]bool{}
	for _, pair := range strings.Split(rest[0], ",") {
		name, value, ok := strings.Cut(pair, "=")
		if !ok || seen[name] {
			return phcHash{}, invalid
		}
		seen[name] = true
		var target *uint32
		switch name {
		case "m":
			target = &parsed.memory
		case "t":
			target = &parsed.time
		case "p":
			target = &parsed.parallelism
		case "keyid", "data":
			continue
		default:
			return phcHash{}, invalid
		}
		number, err := parseDecimal(value)
		if err != nil {
			return phcHash{}, invalid
		}
		*target = number
	}
	if !seen["m"] || !seen["t"] || !seen["p"] {
		return phcHash{}, invalid
	}
	var err error
	if parsed.salt, err = base64.RawStdEncoding.Strict().DecodeString(rest[1]); err != nil {
		return phcHash{}, invalid
	}
	if parsed.hash, err = base64.RawStdEncoding.Strict().DecodeString(rest[2]); err != nil {
		return phcHash{}, invalid
	}
	return parsed, nil
}

func parseDecimal(text string) (uint32, error) {
	if text == "" || (len(text) > 1 && text[0] == '0') {
		return 0, errors.New("not a decimal")
	}
	for _, c := range []byte(text) {
		if c < '0' || c > '9' {
			return 0, errors.New("not a decimal")
		}
	}
	value, err := strconv.ParseUint(text, 10, 32)
	return uint32(value), err
}

// GenerateToken is 32 random bytes as unpadded URL-safe base64 (43 characters).
func GenerateToken() string {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		panic("platform: the system random source failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(bytes)
}

// HashToken is the lowercase hex SHA-256 of the token. Sessions, API tokens,
// agent tokens, and setup tokens are stored as this hash.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NormalizeEmail trims Unicode white space and lowercases like Rust's
// str::to_lowercase, so the stored normalized_email matches the Rust server.
func NormalizeEmail(email string) string {
	return RustLowercase(strings.TrimSpace(email))
}

// RustLowercase is Rust's str::to_lowercase: the simple lowercase mapping,
// plus the two SpecialCasing rules it applies. U+0130 becomes "i\u0307", and
// U+03A3 becomes final sigma at the end of a word (Final_Sigma), else σ.
func RustLowercase(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for i, r := range text {
		switch r {
		case '\u0130':
			out.WriteString("i\u0307")
		case 'Σ':
			if casedBeforeIgnorable(text[:i]) && !casedAfterIgnorable(text[i+len("Σ"):]) {
				out.WriteRune('ς')
			} else {
				out.WriteRune('σ')
			}
		default:
			out.WriteRune(unicode.ToLower(r))
		}
	}
	return out.String()
}

// casedBeforeIgnorable reports whether the last rune of text that is not
// Case_Ignorable is Cased.
func casedBeforeIgnorable(text string) bool {
	for text != "" {
		r, size := utf8.DecodeLastRuneInString(text)
		if !caseIgnorable(r) {
			return cased(r)
		}
		text = text[:len(text)-size]
	}
	return false
}

func casedAfterIgnorable(text string) bool {
	for _, r := range text {
		if !caseIgnorable(r) {
			return cased(r)
		}
	}
	return false
}

func cased(r rune) bool {
	return unicode.In(r, unicode.Lu, unicode.Ll, unicode.Lt, unicode.Other_Lowercase, unicode.Other_Uppercase)
}

// caseIgnorable is the Unicode Case_Ignorable property: Mn, Me, Cf, Lm, Sk,
// and Word_Break MidLetter, MidNumLet, and Single_Quote.
func caseIgnorable(r rune) bool {
	switch r {
	case '\'', '.', ':', '\u00B7', '\u0387', '\u055F', '\u05F4', '\u2018', '\u2019', '\u2024',
		'\u2027', '\uFE13', '\uFE52', '\uFE55', '\uFF07', '\uFF0E', '\uFF1A':
		return true
	}
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf, unicode.Lm, unicode.Sk)
}

func asciiLower(text string) string {
	bytes := []byte(text)
	for i, c := range bytes {
		if c >= 'A' && c <= 'Z' {
			bytes[i] = c + ('a' - 'A')
		}
	}
	return string(bytes)
}

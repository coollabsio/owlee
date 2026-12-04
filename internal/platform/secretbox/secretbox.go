// Package secretbox seals secrets at rest with ChaCha20-Poly1305 under
// OWLEE_APP_KEY. A stored value is `v1:` + base64(nonce || ciphertext || tag),
// standard alphabet with padding. The associated data names the column, so a
// sealed value cannot be moved to another one.
package secretbox

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/coollabsio/owlee/internal/platform"
)

const prefix = "v1:"

func Seal(key platform.AppKey, aad []byte, plaintext string) string {
	cipher, err := chacha20poly1305.New(key[:])
	if err != nil {
		panic("secretbox: " + err.Error())
	}
	nonce := make([]byte, chacha20poly1305.NonceSize, chacha20poly1305.NonceSize+len(plaintext)+chacha20poly1305.Overhead)
	if _, err := rand.Read(nonce); err != nil {
		panic("secretbox: the system random source failed: " + err.Error())
	}
	sealed := cipher.Seal(nonce, nonce, []byte(plaintext), aad)
	return prefix + base64.StdEncoding.EncodeToString(sealed)
}

// Open is false for another key, other associated data, altered bytes, or a
// value that was never sealed.
func Open(key platform.AppKey, aad []byte, stored string) (string, bool) {
	encoded, ok := strings.CutPrefix(stored, prefix)
	if !ok || strings.ContainsAny(encoded, "\r\n") {
		return "", false
	}
	sealed, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(sealed) < chacha20poly1305.NonceSize+chacha20poly1305.Overhead {
		return "", false
	}
	cipher, err := chacha20poly1305.New(key[:])
	if err != nil {
		return "", false
	}
	nonce, ciphertext := sealed[:chacha20poly1305.NonceSize], sealed[chacha20poly1305.NonceSize:]
	plaintext, err := cipher.Open(nil, nonce, ciphertext, aad)
	if err != nil || !utf8.Valid(plaintext) {
		return "", false
	}
	return string(plaintext), true
}

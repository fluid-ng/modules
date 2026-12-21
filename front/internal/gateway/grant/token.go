// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// Prefix starts every token, so that secret scanners can be told what one looks like.
const Prefix = "zcsng_mcp_"

const (
	idBytes     = 16
	idLen       = 2 * idBytes // lowercase hexadecimal
	secretBytes = 32          // 256 bits
)

var (
	secretEncoding = base64.RawURLEncoding.Strict()
	secretLen      = base64.RawURLEncoding.EncodedLen(secretBytes)
	tokenLen       = len(Prefix) + idLen + 1 + secretLen
)

// ErrMalformed says a string is not a token. Callers answer it like any other refusal.
var ErrMalformed = errors.New("grant: malformed token")

// Token is what a client presents: zcsng_mcp_<id>_<secret>. The identifier names the grant's file;
// the secret is the client's alone. Printing a Token shows its identifier only: Reveal is the one
// way to the secret, for the single time the token is shown to the person who asked for it.
type Token struct {
	ID     string
	secret []byte
}

// NewToken draws a new identifier and a new secret.
func NewToken() Token {
	var id [idBytes]byte
	rand.Read(id[:])
	secret := make([]byte, secretBytes)
	rand.Read(secret)
	return Token{ID: hex.EncodeToString(id[:]), secret: secret}
}

// ParseToken reads a token. Only the exact shape NewToken writes is accepted: a fixed length, a
// lowercase hexadecimal identifier, and a secret in canonical base64url without padding.
func ParseToken(s string) (Token, error) {
	if len(s) != tokenLen || !strings.HasPrefix(s, Prefix) {
		return Token{}, ErrMalformed
	}
	rest := s[len(Prefix):]
	id, sep, enc := rest[:idLen], rest[idLen], rest[idLen+1:]
	if sep != '_' || !validID(id) {
		return Token{}, ErrMalformed
	}
	secret, err := secretEncoding.DecodeString(enc)
	if err != nil || len(secret) != secretBytes {
		return Token{}, ErrMalformed
	}
	return Token{ID: id, secret: secret}, nil
}

// ValidID says whether id is written as a grant's identifier is: exactly 32 lowercase hexadecimal
// digits. Nothing more: such an identifier may name no grant.
func ValidID(id string) bool { return validID(id) }

// validID: exactly idLen lowercase hexadecimal digits. It is also a file name.
func validID(id string) bool {
	if len(id) != idLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Reveal writes the whole token, secret included.
func (t Token) Reveal() string {
	return Prefix + t.ID + "_" + secretEncoding.EncodeToString(t.secret)
}

// String and GoString keep the secret out of logs, errors and %v.
func (t Token) String() string   { return "token " + t.ID }
func (t Token) GoString() string { return t.String() }

// Clear wipes the secret. The token is unusable afterwards.
func (t Token) Clear() { clear(t.secret) }

// sum is what the grant keeps of the secret.
func (t Token) sum() [sha256.Size]byte { return sha256.Sum256(t.secret) }

// sealInfo names the key that seals the application password, and the version of the sealing.
// It keeps the name the module had before the renaming to Fluid-NG, on purpose: it is the label the key is
// derived from, so another label is another key, and the application passwords already sealed in the
// grants of the users would no longer open. A change takes a new version of the label (v2), with the
// old one read.
const sealInfo = "zcs-ng-mcp asp v1"

// sealKey derives the key that seals the grant's application password: HKDF-SHA256 of the secret,
// salted with the identifier. The caller clears it.
func (t Token) sealKey() []byte {
	key, err := hkdf.Key(sha256.New, t.secret, []byte(t.ID), sealInfo, 32)
	if err != nil { // only a key length HKDF cannot give, and 32 is not one
		panic(err)
	}
	return key
}

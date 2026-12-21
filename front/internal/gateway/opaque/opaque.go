// SPDX-License-Identifier: AGPL-3.0-or-later

// Package opaque turns the core's identifiers into the ones a client sees, and back.
//
// An opaque identifier is a type prefix ("msg_", "fld_"...) and the core's identifier, sealed with a
// key of the installation. The seal is deterministic, so that a message keeps its identifier from
// one call to the next, and authenticated, with the account and the type as associated data:
//   - a client cannot read, forge or enumerate an identifier;
//   - an identifier of one account, presented for another, does not open: the tools answer
//     not_found;
//   - an identifier of one type does not open as another;
//   - the core can change its identifiers without a client noticing.
//
// The construction is a synthetic IV: the nonce is HMAC-SHA256 of the type, the account and the
// identifier, cut to 12 bytes, then AES-256-GCM seals the identifier with that nonce. Opening checks
// the tag, then that the nonce is the one the content gives, so a sealed value has exactly one
// valid form. Both keys are drawn by HKDF-SHA256 from one 32-byte installation key.
package opaque

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// Kind is the type of an identifier, and its prefix.
type Kind string

const (
	Message Kind = "msg"
	Thread  Kind = "thr"
	Folder  Kind = "fld"
	Cursor  Kind = "cur"
	// The modules' kinds: a contact's card, an entry of the directory, and the account of a mandate,
	// as /v1/me names it.
	Contact Kind = "ctc"
	Entry   Kind = "dir"
	Account Kind = "acc"
)

// Kinds are those a sealer seals.
var Kinds = []Kind{Message, Thread, Folder, Cursor, Contact, Entry, Account}

// ErrInvalid is every reason an identifier does not open: wrong prefix, bad encoding, another
// account, another key, a forged or truncated value. Callers answer not_found and never say which.
var ErrInvalid = errors.New("opaque: invalid identifier")

// KeySize is the size of the installation key.
const KeySize = 32

const (
	version   = 1
	nonceSize = 12
	// MaxCoreID bounds what a core identifier may be: Zimbra's longest, "zid:id" with a UUID, is far
	// below. It keeps an opaque identifier short and a forged one cheap to refuse.
	MaxCoreID = 256
)

// maxEncoded is the longest opaque value Open will decode.
var maxEncoded = base64.RawURLEncoding.EncodedLen(1 + nonceSize + MaxCoreID + 16)

// MaxLen is the length of the longest identifier of a kind that Open takes, its prefix included: a
// caller may refuse a longer one before anything else.
func MaxLen(kind Kind) int { return len(kind) + 1 + maxEncoded }

// Sealer seals and opens identifiers with one installation key.
type Sealer struct {
	aead cipher.AEAD
	mac  []byte
}

// New derives the sealing keys from the installation key. The two labels keep the name the module had
// before the renaming to Fluid-NG, on purpose: they are what the keys are derived from, so other labels
// are other keys, and the identifiers sealed before, which the MCP clients hold, would no longer open.
// A change takes a new version of each label (v2), with v1 read.
func New(key []byte) (*Sealer, error) {
	if len(key) != KeySize {
		return nil, errors.New("opaque: the installation key must be 32 bytes")
	}
	enc, err := hkdf.Key(sha256.New, key, nil, "zcs-ng-gateway opaque enc v1", 32)
	if err != nil {
		return nil, err
	}
	mac, err := hkdf.Key(sha256.New, key, nil, "zcs-ng-gateway opaque mac v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(enc)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead, mac: mac}, nil
}

// Seal returns the opaque identifier of a core identifier, for one account.
func (s *Sealer) Seal(kind Kind, account, id string) string {
	if id == "" || len(id) > MaxCoreID {
		// A core never hands out such an identifier; sealing it would make one that never opens.
		panic("opaque: core identifier empty or too long")
	}
	ad := associated(kind, account)
	nonce := s.nonce(ad, id)
	out := make([]byte, 1, 1+nonceSize+len(id)+s.aead.Overhead())
	out[0] = version
	out = append(out, nonce...)
	out = s.aead.Seal(out, nonce, []byte(id), ad)
	return string(kind) + "_" + base64.RawURLEncoding.EncodeToString(out)
}

// Open returns the core identifier behind an opaque one, if it was sealed for this kind and this
// account with this key.
func (s *Sealer) Open(kind Kind, account, opaque string) (string, error) {
	enc, ok := strings.CutPrefix(opaque, string(kind)+"_")
	if !ok || len(enc) > maxEncoded || !urlAlphabet(enc) {
		return "", ErrInvalid
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(enc)
	if err != nil || len(raw) < 1+nonceSize+s.aead.Overhead()+1 || raw[0] != version {
		return "", ErrInvalid
	}
	nonce := raw[1 : 1+nonceSize]
	ad := associated(kind, account)
	plain, err := s.aead.Open(nil, nonce, raw[1+nonceSize:], ad)
	if err != nil {
		return "", ErrInvalid
	}
	// The nonce must be the one the content gives: otherwise the same identifier would have more
	// than one valid form, and a client could mint variants.
	if !hmac.Equal(nonce, s.nonce(ad, string(plain))) {
		return "", ErrInvalid
	}
	return string(plain), nil
}

// urlAlphabet says whether s holds only base64url characters. The decoder skips \r and \n even in
// strict mode, which would give a sealed value more than one valid form: they are refused first.
func urlAlphabet(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (s *Sealer) nonce(ad []byte, id string) []byte {
	m := hmac.New(sha256.New, s.mac)
	m.Write(ad)
	m.Write([]byte(id))
	return m.Sum(nil)[:nonceSize]
}

// associated binds the kind and the account, each length-prefixed so that no two pairs collide.
func associated(kind Kind, account string) []byte {
	ad := make([]byte, 0, 4+len(kind)+len(account))
	ad = appendField(ad, string(kind))
	return appendField(ad, account)
}

func appendField(b []byte, s string) []byte {
	b = append(b, byte(len(s)>>8), byte(len(s)))
	return append(b, s...)
}

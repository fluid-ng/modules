// SPDX-License-Identifier: AGPL-3.0-or-later

package httpsec

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

// Seal encrypts and authenticates what the front gives a browser to keep, so that the browser can
// only give back what the front gave: AES-256-GCM, under keys drawn at random and derived from
// nothing else. A sealed value is a version byte, a random 12-byte nonce, then the ciphertext and
// its tag, the whole in unpadded base64url. The version and the cookie's name are its associated
// data: a seal made for one cookie is worth nothing in another. Two keys open: the current one,
// which also seals, and the previous one, so that a rotation logs no one out.
type Seal struct {
	aeads []cipher.AEAD // the current one first
}

const (
	// KeySize is the size of a key: AES-256.
	KeySize     = 32
	sealVersion = 1
	nonceSize   = 12
	// maxSealed bounds what is decoded at all: a session's seal is a few hundred bytes.
	maxSealed = 8 << 10
)

// ErrSeal is a value the front did not seal under these keys, for this name, or that was altered.
var ErrSeal = errors.New("invalid seal")

// NewSeal takes the current key, and the previous one if there is one.
func NewSeal(keys ...[]byte) (*Seal, error) {
	if len(keys) == 0 || len(keys) > 2 {
		return nil, fmt.Errorf("seal: one or two keys, not %d", len(keys))
	}
	s := &Seal{}
	for _, k := range keys {
		if len(k) != KeySize {
			return nil, fmt.Errorf("seal: key of %d bytes, %d expected", len(k), KeySize)
		}
		block, err := aes.NewCipher(k)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCMWithNonceSize(block, nonceSize)
		if err != nil {
			return nil, err
		}
		s.aeads = append(s.aeads, aead)
	}
	return s, nil
}

// NewKey draws a key.
func NewKey() []byte {
	k := make([]byte, KeySize)
	rand.Read(k) // never fails (crypto/rand)
	return k
}

func associated(name string) []byte { return append([]byte{sealVersion}, name...) }

// Seal seals plain for the cookie name.
func (s *Seal) Seal(name string, plain []byte) string {
	out := make([]byte, 1+nonceSize, 1+nonceSize+len(plain)+s.aeads[0].Overhead())
	out[0] = sealVersion
	rand.Read(out[1:])
	out = s.aeads[0].Seal(out, out[1:], plain, associated(name))
	return base64.RawURLEncoding.EncodeToString(out)
}

// Open gives back what Seal sealed for that name, under the current key or the previous one.
func (s *Seal) Open(name, sealed string) ([]byte, error) {
	if len(sealed) > maxSealed {
		return nil, ErrSeal
	}
	b, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(b) < 1+nonceSize+s.aeads[0].Overhead() || b[0] != sealVersion {
		return nil, ErrSeal
	}
	for _, aead := range s.aeads {
		if plain, err := aead.Open(nil, b[1:1+nonceSize], b[1+nonceSize:], associated(name)); err == nil {
			return plain, nil
		}
	}
	return nil, ErrSeal
}

// ReadKeys reads a key file: one key per line, 64 hexadecimal digits, the current one first and the
// previous one, if any, after it. Blank lines and lines starting with # are skipped.
func ReadKeys(data []byte) ([][]byte, error) {
	var keys [][]byte
	for i, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		k, err := hex.DecodeString(string(line))
		if err != nil || len(k) != KeySize {
			return nil, fmt.Errorf("line %d: a key of %d hexadecimal digits expected", i+1, 2*KeySize)
		}
		keys = append(keys, k)
	}
	if len(keys) == 0 || len(keys) > 2 {
		return nil, fmt.Errorf("%d key(s): the current one, then the previous one at most", len(keys))
	}
	return keys, nil
}

// FormatKeys writes keys as ReadKeys reads them.
func FormatKeys(keys ...[]byte) []byte {
	var b bytes.Buffer
	for _, k := range keys {
		b.WriteString(hex.EncodeToString(k))
		b.WriteByte('\n')
	}
	return b.Bytes()
}

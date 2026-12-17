// SPDX-License-Identifier: AGPL-3.0-or-later

package office

import (
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"time"
)

// Access is what an address given to Document Server stands for. It holds the user's session
// token, so it travels encrypted, under a key Document Server does not hold: neither its logs nor
// its configuration open it.
type Access struct {
	SessionToken string `json:"t"`
	FileID       string `json:"f"`
	Version      int    `json:"v"`
	Base         int    `json:"b,omitempty"` // the version Key names; Version for an address made before it
	Key          string `json:"k"`
	Expires      int64  `json:"e"`
	// An attachment rather than a file: the message and the MIME part, for a preview.
	Msg  string `json:"m,omitempty"`
	Part string `json:"p,omitempty"`
}

// SessionBase is the version the session's key names.
func (a Access) SessionBase() int { return cmp.Or(a.Base, a.Version) }

func (o *Office) cipher() (cipher.AEAD, error) {
	block, err := aes.NewCipher(o.seal[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (o *Office) sealAccess(a Access) (string, error) {
	plain, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	gcm, err := o.cipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return encoding.EncodeToString(gcm.Seal(nonce, nonce, plain, nil)), nil
}

// OpenAccess reads an address made by Page. Anything else is refused.
func (o *Office) OpenAccess(sealed string, now time.Time) (Access, error) {
	raw, err := encoding.DecodeString(sealed)
	if err != nil {
		return Access{}, ErrRefused
	}
	gcm, err := o.cipher()
	if err != nil {
		return Access{}, err
	}
	if len(raw) < gcm.NonceSize() {
		return Access{}, ErrRefused
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return Access{}, ErrRefused
	}
	var a Access
	if err := json.Unmarshal(plain, &a); err != nil || now.After(time.Unix(a.Expires, 0)) {
		return Access{}, ErrRefused
	}
	return a, nil
}

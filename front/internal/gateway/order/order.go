// SPDX-License-Identifier: AGPL-3.0-or-later

// Package order is the signed order the console gives the gateway's administration socket in place of the administrator's
// Zimbra credential: the console judges the administrator's rights itself, then orders one gesture, for a few seconds, once.
//
// An order is a compact JWS (RFC 7515, 7.1) signed with Ed25519 (RFC 9864), its claims those of RFC 7519 (jti, iat, exp, aud)
// and private ones for the gesture, the sum of the request body and the administrator. The verifier follows RFC 8725: one
// algorithm, one type, no key that the order itself carries. The console keeps the private key; the gateway holds the public
// one only, and so cannot make an order. The standard library only, so that the console reads this package without the
// gateway behind it.
package order

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Header names the order in the protected header (RFC 7515, 4.1.9): a JWT of another kind is not an order.
const (
	Alg = "Ed25519"
	Typ = "fluid-ng-admin-order+jwt"
)

// The bounds of an order. Variables for the tests only.
var (
	MaxLife  = 30 * time.Second // exp - iat, whoever signed it
	MaxAhead = 5 * time.Second  // an iat in the future: the clock of the same host, off by a few seconds at most
	MaxSize  = 4096             // the directory of a closure goes in the request body, bound by its sum
	MaxSeen  = 20000            // the identifiers kept for the replay: those of orders still valid
	// Now is the clock of the signer and of the verifier made after it. A variable for the tests only.
	Now       = time.Now
	b64       = base64.RawURLEncoding
	typeError = errors.New("order: not an order")
)

// The refusals. A caller tells them apart for its journal; the socket answers one 401 whichever it was.
var (
	ErrMalformed = errors.New("order: not a compact JWS of this kind")
	ErrAlg       = errors.New("order: algorithm or header not accepted")
	ErrKey       = errors.New("order: key unknown")
	ErrSignature = errors.New("order: signature not valid")
	ErrExpired   = errors.New("order: expired")
	ErrNotYet    = errors.New("order: made in the future")
	ErrLife      = errors.New("order: valid for longer than an order may be")
	ErrBeforeRun = errors.New("order: made before this service had run a full second")
	ErrAudience  = errors.New("order: made for another socket")
	ErrAction    = errors.New("order: made for another gesture")
	ErrBody      = errors.New("order: made for another request body")
	ErrReplay    = errors.New("order: already used")
	ErrBusy      = errors.New("order: too many orders in the time of one")
)

// Admin is the administrator the console proved: the gateway writes it to its audit lines, on the console's word.
type Admin struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Delegated bool   `json:"delegated,omitempty"`
}

// Claims are the order's.
type Claims struct {
	JTI string `json:"jti"` // 16 random bytes: the order's identity, also in the console's own audit line
	IAT int64  `json:"iat"` // seconds
	EXP int64  `json:"exp"` // seconds
	AUD string `json:"aud"` // the socket it is for
	Act string `json:"act"` // the gesture: "list", "door.open", "door.policy", "door.close", "revoke"
	Sum string `json:"bsum"`
	Adm Admin  `json:"adm"`
	// KID is the key that signed it: read from the protected header, not a claim.
	KID string `json:"-"`
}

type header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// KeyID is the identifier of a public key: the unpadded base64url of its SHA-256.
func KeyID(pub ed25519.PublicKey) string {
	s := sha256.Sum256(pub)
	return b64.EncodeToString(s[:])
}

// BodySum is what an order says of the request body it is for.
func BodySum(body []byte) string {
	s := sha256.Sum256(body)
	return b64.EncodeToString(s[:])
}

// Signer makes the orders. Its private key lives here, in memory, and is never written.
type Signer struct {
	priv ed25519.PrivateKey
	kid  string
	aud  string
	now  func() time.Time
}

// NewSigner makes a new pair, for the socket aud.
func NewSigner(aud string) (*Signer, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Signer{priv: priv, kid: KeyID(pub), aud: aud, now: func() time.Time { return Now() }}, nil
}

// Public is the key the gateway verifies with, and KID its identifier.
func (s *Signer) Public() ed25519.PublicKey { return s.priv.Public().(ed25519.PublicKey) }
func (s *Signer) KID() string               { return s.kid }

// Sign makes the order of one gesture for one request body, valid MaxLife from now. It returns the compact form and its jti.
func (s *Signer) Sign(act string, body []byte, adm Admin) (compact, jti string, err error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", "", err
	}
	now := s.now()
	c := Claims{JTI: b64.EncodeToString(id), IAT: now.Unix(), EXP: now.Add(MaxLife).Unix(), AUD: s.aud, Act: act, Sum: BodySum(body), Adm: adm}
	h, err := json.Marshal(header{Alg: Alg, Kid: s.kid, Typ: Typ})
	if err != nil {
		return "", "", err
	}
	p, err := json.Marshal(c)
	if err != nil {
		return "", "", err
	}
	in := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	return in + "." + b64.EncodeToString(ed25519.Sign(s.priv, []byte(in))), c.JTI, nil
}

// Verifier proves orders. It keeps the identifiers of those it accepted until they would be refused for their age anyway.
type Verifier struct {
	keys  func(kid string) (ed25519.PublicKey, bool)
	aud   string
	now   func() time.Time
	first int64 // the first second an order may have been made in: the one after the service started

	mu   sync.Mutex
	seen map[string]int64 // jti → exp
}

// NewVerifier makes a verifier for the socket aud. keys gives the public key of a kid, as the gateway reads it from the
// console's directory (nil, false when it has none).
func NewVerifier(aud string, keys func(kid string) (ed25519.PublicKey, bool)) *Verifier {
	return newVerifier(aud, keys, func() time.Time { return Now() })
}

func newVerifier(aud string, keys func(string) (ed25519.PublicKey, bool), now func() time.Time) *Verifier {
	// An order made in the second the service started in could have been used before the restart, which emptied the
	// identifiers: only the next full second is trusted.
	return &Verifier{keys: keys, aud: aud, now: now, first: now().Unix() + 1, seen: map[string]int64{}}
}

// Verify proves the string is an order, made by the console, for this gesture and this body, not expired and not used, and
// consumes it. The identifier is consumed whatever the gesture's end: an order serves once.
func (v *Verifier) Verify(compact, act string, body []byte) (Claims, error) {
	var c Claims
	if len(compact) == 0 || len(compact) > MaxSize {
		return c, ErrMalformed
	}
	parts := strings.Split(compact, ".")
	if len(parts) != 3 {
		return c, ErrMalformed
	}
	hb, err1 := b64.DecodeString(parts[0])
	pb, err2 := b64.DecodeString(parts[1])
	sig, err3 := b64.DecodeString(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return c, ErrMalformed
	}
	var h header
	if err := strict(hb, &h); err != nil { // no jwk, jku, x5u, crit or any field of another scheme
		return c, ErrAlg
	}
	if h.Alg != Alg || h.Typ != Typ || h.Kid == "" {
		return c, ErrAlg
	}
	pub, ok := v.keys(h.Kid)
	if !ok || len(pub) != ed25519.PublicKeySize || KeyID(pub) != h.Kid {
		return c, ErrKey
	}
	if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		return c, ErrSignature
	}
	// Signed by the console: its words are read, and every one of them is checked.
	if err := strict(pb, &c); err != nil || c.JTI == "" {
		return Claims{}, ErrMalformed
	}
	now := v.now()
	switch {
	case c.EXP-c.IAT > int64(MaxLife/time.Second) || c.EXP <= c.IAT:
		return Claims{}, ErrLife
	case now.Unix() >= c.EXP:
		return Claims{}, ErrExpired
	case time.Unix(c.IAT, 0).After(now.Add(MaxAhead)):
		return Claims{}, ErrNotYet
	case c.IAT < v.first:
		return Claims{}, ErrBeforeRun
	case c.AUD != v.aud:
		return Claims{}, ErrAudience
	case c.Act != act:
		return Claims{}, ErrAction
	case c.Sum != BodySum(body):
		return Claims{}, ErrBody
	}
	if err := v.consume(c.JTI, c.EXP, now); err != nil {
		return Claims{}, err
	}
	c.KID = h.Kid
	return c, nil
}

// consume checks and records the identifier in one step, under the lock.
func (v *Verifier) consume(jti string, exp int64, now time.Time) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.seen[jti]; ok {
		return ErrReplay
	}
	if len(v.seen) >= MaxSeen {
		for k, e := range v.seen {
			if now.Unix() >= e {
				delete(v.seen, k)
			}
		}
		if len(v.seen) >= MaxSeen {
			return ErrBusy
		}
	}
	v.seen[jti] = exp
	return nil
}

// strict reads one JSON object into v: no field unknown, nothing after it.
func strict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("%w: something follows the object", typeError)
	}
	return nil
}

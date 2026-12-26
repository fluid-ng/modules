// SPDX-License-Identifier: AGPL-3.0-or-later

package order

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const sock = "gateway-admin"

var admin = Admin{ID: "a1", Name: "root@example.test"}

// clock is a time the tests move.
type clock struct{ t atomic.Int64 }

func (c *clock) now() time.Time      { return time.Unix(c.t.Load(), 0) }
func (c *clock) add(d time.Duration) { c.t.Add(int64(d / time.Second)) }

// pair is a console and a gateway that started 10 s before the order is made.
func pair(t *testing.T) (*Signer, *Verifier, *clock) {
	t.Helper()
	ck := &clock{}
	ck.t.Store(1_800_000_000)
	v := newVerifier(sock, nil, ck.now)
	ck.add(10 * time.Second)
	s, err := NewSigner(sock)
	if err != nil {
		t.Fatal(err)
	}
	s.now = ck.now
	v.keys = func(kid string) (ed25519.PublicKey, bool) { return s.Public(), kid == s.KID() }
	return s, v, ck
}

func mustSign(t *testing.T, s *Signer, act string, body []byte) string {
	t.Helper()
	tok, jti, err := s.Sign(act, body, admin)
	if err != nil || jti == "" {
		t.Fatalf("sign: %v", err)
	}
	return tok
}

// faked signs what it is given with the console's key: an order the console would never have made, as a console that
// is mistaken, or a key that leaked, would.
func faked(s *Signer, hdr, claims any) string {
	h, _ := json.Marshal(hdr)
	p, _ := json.Marshal(claims)
	in := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	return in + "." + b64.EncodeToString(ed25519.Sign(s.priv, []byte(in)))
}

func goodHeader(s *Signer) map[string]any {
	return map[string]any{"alg": Alg, "kid": s.KID(), "typ": Typ}
}

func goodClaims(s *Signer, ck *clock, act string, body []byte) map[string]any {
	return map[string]any{"jti": "j-" + act, "iat": ck.now().Unix(), "exp": ck.now().Add(MaxLife).Unix(), "aud": sock, "act": act,
		"bsum": BodySum(body), "adm": admin}
}

func TestAnOrderIsGivenBackToTheGestureItWasMadeFor(t *testing.T) {
	s, v, _ := pair(t)
	body := []byte(`{"domain":"example.test"}`)
	tok, jti, err := s.Sign("door.open", body, Admin{ID: "a1", Name: "root@example.test", Delegated: true})
	if err != nil {
		t.Fatal(err)
	}
	c, err := v.Verify(tok, "door.open", body)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if c.JTI != jti || c.Adm.ID != "a1" || !c.Adm.Delegated || c.Act != "door.open" || c.AUD != sock {
		t.Errorf("claims: %+v", c)
	}
	if c.EXP-c.IAT != 30 {
		t.Errorf("valid for %d s", c.EXP-c.IAT)
	}
}

func TestTheOrderIsACompactJWSOfEd25519(t *testing.T) {
	s, _, _ := pair(t)
	tok := mustSign(t, s, "list", []byte(`{}`))
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("%d parts", len(parts))
	}
	h, _ := b64.DecodeString(parts[0])
	var got map[string]string
	if err := json.Unmarshal(h, &got); err != nil || got["alg"] != "Ed25519" || got["typ"] != Typ || got["kid"] != s.KID() || len(got) != 3 {
		t.Errorf("header %s: %v", h, err)
	}
	if strings.ContainsAny(tok, "=+/") {
		t.Error("not base64url without padding")
	}
}

func TestAnOrderAltered(t *testing.T) {
	s, v, ck := pair(t)
	body := []byte(`{"domain":"example.test"}`)
	for name, c := range map[string]struct {
		tok  string
		act  string
		body []byte
		want error
	}{
		"another body":     {mustSign(t, s, "door.close", body), "door.close", []byte(`{"domain":"other.test"}`), ErrBody},
		"another gesture":  {mustSign(t, s, "door.close", body), "door.open", body, ErrAction},
		"no order":         {"", "list", body, ErrMalformed},
		"two parts":        {"a.b", "list", body, ErrMalformed},
		"four parts":       {"a.b.c.d", "list", body, ErrMalformed},
		"not base64":       {"!.!.!", "list", body, ErrMalformed},
		"too long":         {strings.Repeat("a", MaxSize+1), "list", body, ErrMalformed},
		"another socket":   {faked(s, goodHeader(s), merge(goodClaims(s, ck, "list", body), "aud", "elsewhere")), "list", body, ErrAudience},
		"no identifier":    {faked(s, goodHeader(s), merge(goodClaims(s, ck, "list", body), "jti", "")), "list", body, ErrMalformed},
		"a claim unknown":  {faked(s, goodHeader(s), merge(goodClaims(s, ck, "list", body), "scope", "all")), "list", body, ErrMalformed},
		"a field of a key": {faked(s, merge(goodHeader(s), "jwk", map[string]string{"kty": "OKP"}), goodClaims(s, ck, "list", body)), "list", body, ErrAlg},
		"crit":             {faked(s, merge(goodHeader(s), "crit", []string{"x"}), goodClaims(s, ck, "list", body)), "list", body, ErrAlg},
		"jku":              {faked(s, merge(goodHeader(s), "jku", "https://x.test/k"), goodClaims(s, ck, "list", body)), "list", body, ErrAlg},
		"alg none":         {faked(s, merge(goodHeader(s), "alg", "none"), goodClaims(s, ck, "list", body)), "list", body, ErrAlg},
		"alg EdDSA":        {faked(s, merge(goodHeader(s), "alg", "EdDSA"), goodClaims(s, ck, "list", body)), "list", body, ErrAlg},
		"alg HS256":        {faked(s, merge(goodHeader(s), "alg", "HS256"), goodClaims(s, ck, "list", body)), "list", body, ErrAlg},
		"another typ":      {faked(s, merge(goodHeader(s), "typ", "JWT"), goodClaims(s, ck, "list", body)), "list", body, ErrAlg},
		"no kid":           {faked(s, merge(goodHeader(s), "kid", ""), goodClaims(s, ck, "list", body)), "list", body, ErrAlg},
		"a kid unknown":    {faked(s, merge(goodHeader(s), "kid", "nobody"), goodClaims(s, ck, "list", body)), "list", body, ErrKey},
	} {
		if _, err := v.Verify(c.tok, c.act, c.body); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	// One signature byte, in the middle of it.
	tok := mustSign(t, s, "list", body)
	i := strings.LastIndex(tok, ".") + 10
	other := "A"
	if tok[i:i+1] == other {
		other = "B"
	}
	flipped := tok[:i] + other + tok[i+1:]
	if _, err := v.Verify(flipped, "list", body); !errors.Is(err, ErrSignature) {
		t.Errorf("flipped signature: %v", err)
	}
	// The claims changed, the signature kept.
	parts := strings.Split(mustSign(t, s, "list", body), ".")
	p, _ := b64.DecodeString(parts[1])
	p = []byte(strings.Replace(string(p), `"act":"list"`, `"act":"revoke"`, 1))
	if _, err := v.Verify(parts[0]+"."+b64.EncodeToString(p)+"."+parts[2], "revoke", body); !errors.Is(err, ErrSignature) {
		t.Errorf("claims changed: %v", err)
	}
}

func TestAnOrderSignedByAnotherKeyIsRefused(t *testing.T) {
	s, v, _ := pair(t)
	other, _ := NewSigner(sock)
	other.now = s.now
	tok := mustSign(t, other, "list", []byte(`{}`))
	if _, err := v.Verify(tok, "list", []byte(`{}`)); !errors.Is(err, ErrKey) {
		t.Errorf("unknown kid: %v", err)
	}
	// A kid that is not the fingerprint of the key given for it.
	v.keys = func(string) (ed25519.PublicKey, bool) { return other.Public(), true }
	if _, err := v.Verify(mustSign(t, s, "list", []byte(`{}`)), "list", []byte(`{}`)); !errors.Is(err, ErrKey) {
		t.Errorf("kid is not the key's: %v", err)
	}
	// A key of another size is no key.
	v.keys = func(string) (ed25519.PublicKey, bool) { return ed25519.PublicKey("short"), true }
	if _, err := v.Verify(mustSign(t, s, "list", []byte(`{}`)), "list", []byte(`{}`)); !errors.Is(err, ErrKey) {
		t.Errorf("short key: %v", err)
	}
}

// merge is m with one key set.
func merge(m map[string]any, k string, v any) map[string]any {
	out := map[string]any{}
	for a, b := range m {
		out[a] = b
	}
	out[k] = v
	return out
}

func TestTheTimeOfAnOrder(t *testing.T) {
	s, v, ck := pair(t)
	body := []byte(`{}`)
	now := ck.now().Unix() // the service started 10 s ago
	start := now - 10
	for _, c := range []struct {
		name     string
		iat, exp int64
		want     error
	}{
		{"valid", now, now + 30, nil},
		{"a clock a few seconds ahead", now + 5, now + 30, nil},
		{"too far ahead", now + 6, now + 30, ErrNotYet},
		{"valid for too long", now, now + 31, ErrLife},
		{"valid for ever", now, now + 3600, ErrLife},
		{"ends where it begins", now, now, ErrLife},
		{"ends before it begins", now, now - 5, ErrLife},
		{"expired", now - 31, now - 1, ErrExpired},
		{"expired this second", now - 30, now, ErrExpired},
		{"the last second", now - 9, now + 1, nil},
		{"made before the start", start - 10, start + 20, ErrBeforeRun},
		{"made in the second of the start", start, start + 30, ErrBeforeRun},
		{"made the second after", start + 1, start + 31, nil},
	} {
		cl := merge(merge(goodClaims(s, ck, "list", body), "iat", c.iat), "exp", c.exp)
		cl["jti"] = "time-" + c.name
		if _, err := v.Verify(faked(s, goodHeader(s), cl), "list", body); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
}

func TestAnOrderServesOnce(t *testing.T) {
	s, v, _ := pair(t)
	body := []byte(`{}`)
	tok := mustSign(t, s, "revoke", body)
	if _, err := v.Verify(tok, "revoke", body); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(tok, "revoke", body); !errors.Is(err, ErrReplay) {
		t.Errorf("second time: %v", err)
	}
}

func TestTwoIdenticalRequestsAtOnceOnePasses(t *testing.T) {
	s, v, _ := pair(t)
	body := []byte(`{}`)
	tok := mustSign(t, s, "door.close", body)
	var ok, replay atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, err := v.Verify(tok, "door.close", body); {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrReplay):
				replay.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || replay.Load() != 31 {
		t.Errorf("%d passed, %d replayed", ok.Load(), replay.Load())
	}
}

// An order refused for any other reason than its use is not remembered: a faked one cannot fill the set, and the console's
// own order, refused for its body, is not made unusable by a mistake of the gateway's caller.
func TestOnlyAnOrderThatPassedIsRemembered(t *testing.T) {
	s, v, ck := pair(t)
	body := []byte(`{}`)
	other, _ := NewSigner(sock)
	other.now = ck.now
	for range 100 {
		v.Verify(mustSign(t, other, "list", body), "list", body)
		v.Verify(mustSign(t, s, "list", body), "revoke", body) // another gesture
		v.Verify(mustSign(t, s, "list", body), "list", []byte(`[]`))
	}
	v.mu.Lock()
	n := len(v.seen)
	v.mu.Unlock()
	if n != 0 {
		t.Errorf("%d identifiers kept for orders refused", n)
	}
}

func TestTheSetOfUsedOrdersIsBoundedAndDropsTheExpired(t *testing.T) {
	s, v, ck := pair(t)
	body := []byte(`{}`)
	old := MaxSeen
	MaxSeen = 5
	defer func() { MaxSeen = old }()
	for i := range 5 {
		if _, err := v.Verify(mustSign(t, s, "list", body), "list", body); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if _, err := v.Verify(mustSign(t, s, "list", body), "list", body); !errors.Is(err, ErrBusy) {
		t.Errorf("a sixth: %v", err)
	}
	ck.add(31 * time.Second) // the five are expired: their place is free
	if _, err := v.Verify(mustSign(t, s, "list", body), "list", body); err != nil {
		t.Errorf("after they expired: %v", err)
	}
}

// A gateway that restarts has forgotten what it accepted: an order made before it ran a full second is refused, and one made after
// is good. The console asks again.
func TestAnOrderMadeBeforeARestartIsRefused(t *testing.T) {
	s, v, ck := pair(t)
	body := []byte(`{}`)
	tok := mustSign(t, s, "list", body)
	if _, err := v.Verify(tok, "list", body); err != nil {
		t.Fatal(err)
	}
	restarted := newVerifier(sock, v.keys, ck.now) // started now, 0 s after the order was made
	if _, err := restarted.Verify(tok, "list", body); !errors.Is(err, ErrBeforeRun) {
		t.Errorf("the order of before the restart: %v", err)
	}
	ck.add(2 * time.Second)
	if _, err := restarted.Verify(mustSign(t, s, "list", body), "list", body); err != nil {
		t.Errorf("an order made after it: %v", err)
	}
}

func TestEachSignerHasItsOwnKey(t *testing.T) {
	a, _ := NewSigner(sock)
	b, _ := NewSigner(sock)
	if a.KID() == b.KID() || a.KID() != KeyID(a.Public()) {
		t.Error("kid")
	}
	if len(a.KID()) != 43 {
		t.Errorf("kid %q is not the unpadded base64url of a SHA-256", a.KID())
	}
}

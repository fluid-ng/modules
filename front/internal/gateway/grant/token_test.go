// SPDX-License-Identifier: AGPL-3.0-or-later

package grant

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestTokenRoundTrip(t *testing.T) {
	tok := NewToken()
	s := tok.Reveal()
	if len(s) != tokenLen || len(s) != 86 || !strings.HasPrefix(s, Prefix+tok.ID+"_") {
		t.Fatalf("token %d characters, shape %q", len(s), s[:len(Prefix)+idLen+1])
	}
	back, err := ParseToken(s)
	if err != nil {
		t.Fatal(err)
	}
	if back.ID != tok.ID || !bytes.Equal(back.secret, tok.secret) || back.Reveal() != s {
		t.Fatal("the token read back is not the one written")
	}
	other := NewToken()
	if other.ID == tok.ID || bytes.Equal(other.secret, tok.secret) {
		t.Fatal("two tokens drawn alike")
	}
	if len(tok.secret) != 32 || len(tok.ID) != 32 {
		t.Fatalf("secret %d bytes, identifier %d characters", len(tok.secret), len(tok.ID))
	}
}

// The secret never shows, however a token is printed or encoded.
func TestTokenKeepsItsSecret(t *testing.T) {
	tok := NewToken()
	secret := secretEncoding.EncodeToString(tok.secret)
	j, _ := json.Marshal(tok)
	err := fmt.Errorf("wrapped: %v", tok)
	for _, out := range []string{fmt.Sprint(tok), fmt.Sprintf("%v %+v %#v %s %q %x", tok, tok, tok, tok, tok, tok),
		string(j), err.Error(), fmt.Sprintf("%v", &tok), fmt.Sprintf("%+v", struct{ T Token }{tok})} {
		if strings.Contains(out, secret) || strings.Contains(out, string(tok.secret)) {
			t.Fatalf("the secret shows in %q", out)
		}
	}
	if !strings.Contains(fmt.Sprint(tok), tok.ID) {
		t.Fatal("the identifier should show, to name the grant")
	}
}

func TestTokenClear(t *testing.T) {
	tok := NewToken()
	tok.Clear()
	if !bytes.Equal(tok.secret, make([]byte, 32)) {
		t.Fatal("secret not cleared")
	}
}

func TestParseTokenRefuses(t *testing.T) {
	good := NewToken().Reveal()
	id := good[len(Prefix) : len(Prefix)+idLen]
	secret := good[len(Prefix)+idLen+1:]
	// A secret whose last character carries bits base64url does not use: canonical decoding refuses it.
	last := strings.IndexByte(base64Alphabet, secret[len(secret)-1])
	loose := secret[:len(secret)-1] + string(base64Alphabet[last+1])
	cases := map[string]string{
		"empty":            "",
		"prefix only":      Prefix,
		"other prefix":     "zcsng_mcq_" + id + "_" + secret,
		"upper prefix":     strings.ToUpper(Prefix) + id + "_" + secret,
		"upper identifier": Prefix + strings.ToUpper(id) + "_" + secret,
		"identifier g":     Prefix + "g" + id[1:] + "_" + secret,
		"short identifier": Prefix + id[1:] + "_" + secret + "A",
		"separator":        Prefix + id + "-" + secret,
		"short secret":     Prefix + id + "_" + secret[1:],
		"long secret":      Prefix + id + "_" + secret + "A",
		"padded secret":    Prefix + id + "_" + secret[:len(secret)-1] + "=",
		"standard base64":  Prefix + id + "_" + strings.NewReplacer("-", "+", "_", "/").Replace(secret[:len(secret)-1]) + "+",
		"space":            Prefix + id + "_" + secret[:len(secret)-1] + " ",
		"newline":          Prefix + id + "_" + secret[:len(secret)-1] + "\n",
		"bits left over":   Prefix + id + "_" + loose,
		"trailing space":   good + " ",
		"leading space":    " " + good[:len(good)-1],
	}
	for name, s := range cases {
		if s == good {
			t.Fatalf("%s: the case is the good token", name)
		}
		if _, err := ParseToken(s); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %q accepted (%v)", name, s, err)
		}
	}
	if _, err := ParseToken(good); err != nil {
		t.Fatalf("witness: %v", err)
	}
}

const base64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// The last character of a 32-byte secret carries 4 bits of it and 2 that must be zero: every other
// character there is refused.
func TestParseTokenCanonicalLastCharacter(t *testing.T) {
	good := NewToken().Reveal()
	accepted := 0
	for _, c := range base64Alphabet {
		s := good[:len(good)-1] + string(c)
		if _, err := ParseToken(s); err == nil {
			accepted++
			if strings.IndexRune(base64Alphabet, c)%4 != 0 {
				t.Errorf("%q accepted with bits left over", c)
			}
		}
	}
	if accepted != 16 {
		t.Fatalf("%d last characters accepted, 16 expected", accepted)
	}
}

func TestValidID(t *testing.T) {
	for _, id := range []string{"0123456789abcdef0123456789abcdef", strings.Repeat("f", 32)} {
		if !validID(id) {
			t.Errorf("%q refused", id)
		}
	}
	for _, id := range []string{"", strings.Repeat("a", 31), strings.Repeat("a", 33), strings.Repeat("a", 31) + "A",
		strings.Repeat("a", 31) + "g", strings.Repeat("a", 31) + "/", "../" + strings.Repeat("a", 29), strings.Repeat("a", 31) + "`",
		strings.Repeat("a", 31) + ":", strings.Repeat("a", 31) + "@"} {
		if validID(id) {
			t.Errorf("%q accepted", id)
		}
	}
}

// The seal key is HKDF-SHA256 of the secret, salted with the identifier, for "zcs-ng-mcp asp v1":
// RFC 5869's construction, written out here with HMAC to check the library call.
func TestSealKeyIsTheFramingsHKDF(t *testing.T) {
	tok := Token{ID: strings.Repeat("0", 32), secret: bytes.Repeat([]byte{7}, 32)}
	got := tok.sealKey()
	want := hkdfByHand(tok.secret, []byte(tok.ID), []byte("zcs-ng-mcp asp v1"))
	if !bytes.Equal(got, want) {
		t.Fatalf("key %x, expected %x", got, want)
	}
	other := Token{ID: strings.Repeat("1", 32), secret: tok.secret}
	if bytes.Equal(other.sealKey(), got) {
		t.Fatal("the identifier does not salt the key")
	}
	if base64.StdEncoding.EncodeToString(got) == "" {
		t.Fatal("empty key")
	}
}

// hkdfByHand is RFC 5869 for one block of SHA-256: extract, then expand.
func hkdfByHand(secret, salt, info []byte) []byte {
	ext := hmac.New(sha256.New, salt)
	ext.Write(secret)
	prk := ext.Sum(nil)
	exp := hmac.New(sha256.New, prk)
	exp.Write(info)
	exp.Write([]byte{1})
	return exp.Sum(nil)
}

func FuzzParseToken(f *testing.F) {
	f.Add(NewToken().Reveal())
	f.Add(Prefix + strings.Repeat("a", 32) + "_" + strings.Repeat("A", 43))
	f.Add(Prefix + strings.Repeat("a", 32) + "_" + strings.Repeat("_", 43))
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		tok, err := ParseToken(s)
		if err != nil {
			if !errors.Is(err, ErrMalformed) {
				t.Fatalf("error %v", err)
			}
			return
		}
		if tok.Reveal() != s {
			t.Fatalf("%q read back as %q", s, tok.Reveal())
		}
		if !validID(tok.ID) || len(tok.secret) != secretBytes {
			t.Fatalf("%q gave a token of the wrong shape", s)
		}
		if strings.Contains(fmt.Sprintf("%v %#v", tok, tok), s[len(Prefix)+idLen+1:]) {
			t.Fatal("the secret shows")
		}
	})
}

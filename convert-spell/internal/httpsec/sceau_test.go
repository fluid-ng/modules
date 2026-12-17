// SPDX-License-Identifier: AGPL-3.0-or-later

package httpsec

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestSealOpens(t *testing.T) {
	s, err := NewSeal(NewKey())
	if err != nil {
		t.Fatal(err)
	}
	a, b := s.Seal("front_session", []byte("jeton")), s.Seal("front_session", []byte("jeton"))
	if a == b {
		t.Error("deux sceaux du même texte sont identiques : nonce non tiré")
	}
	if strings.Contains(a, "jeton") {
		t.Error("le texte paraît dans le sceau")
	}
	if plain, err := s.Open("front_session", a); err != nil || string(plain) != "jeton" {
		t.Fatalf("%q, %v", plain, err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(a)
	if raw[0] != 1 || len(raw) != 1+12+len("jeton")+16 {
		t.Errorf("format : version %d, %d octets", raw[0], len(raw))
	}
}

// A seal is good only for its cookie, under its keys, untouched, at its version.
func TestSealRefuses(t *testing.T) {
	s, _ := NewSeal(NewKey())
	other, _ := NewSeal(NewKey())
	sealed := s.Seal("front_session", []byte("jeton"))
	raw, _ := base64.RawURLEncoding.DecodeString(sealed)
	flip := func(i int) string {
		b := bytes.Clone(raw)
		b[i] ^= 1
		return base64.RawURLEncoding.EncodeToString(b)
	}
	cases := map[string]func() ([]byte, error){
		"autre cookie":  func() ([]byte, error) { return s.Open("front_compte", sealed) },
		"autre clé":     func() ([]byte, error) { return other.Open("front_session", sealed) },
		"version":       func() ([]byte, error) { return s.Open("front_session", flip(0)) },
		"nonce":         func() ([]byte, error) { return s.Open("front_session", flip(5)) },
		"chiffré":       func() ([]byte, error) { return s.Open("front_session", flip(len(raw)-1)) },
		"tronqué":       func() ([]byte, error) { return s.Open("front_session", sealed[:20]) },
		"pas du base64": func() ([]byte, error) { return s.Open("front_session", "jeton-en-clair!") },
		"vide":          func() ([]byte, error) { return s.Open("front_session", "") },
		"trop long": func() ([]byte, error) {
			return s.Open("front_session", s.Seal("front_session", make([]byte, maxSealed)))
		},
	}
	for name, open := range cases {
		if plain, err := open(); !errors.Is(err, ErrSeal) || plain != nil {
			t.Errorf("%s : %q, %v", name, plain, err)
		}
	}
}

// After a rotation, what the previous key sealed still opens; new seals take the current key.
func TestSealRotation(t *testing.T) {
	old, current := NewKey(), NewKey()
	before, _ := NewSeal(old)
	sealed := before.Seal("front_session", []byte("jeton"))
	after, err := NewSeal(current, old)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := after.Open("front_session", sealed); err != nil || string(plain) != "jeton" {
		t.Errorf("sceau de la clé précédente : %q, %v", plain, err)
	}
	if _, err := before.Open("front_session", after.Seal("front_session", []byte("x"))); err == nil {
		t.Error("le nouveau sceau est fait sous la clé précédente")
	}
	if _, err := NewSeal(current, old, NewKey()); err == nil {
		t.Error("trois clés acceptées")
	}
	if _, err := NewSeal(); err == nil {
		t.Error("aucune clé acceptée")
	}
	if _, err := NewSeal(current[:16]); err == nil {
		t.Error("clé de 16 octets acceptée")
	}
}

func TestKeyFile(t *testing.T) {
	a, b := NewKey(), NewKey()
	if bytes.Equal(a, b) || bytes.Equal(a, make([]byte, KeySize)) {
		t.Fatal("clés non tirées")
	}
	keys, err := ReadKeys(append([]byte("# clé du front\n\n"), FormatKeys(a, b)...))
	if err != nil || len(keys) != 2 || !bytes.Equal(keys[0], a) || !bytes.Equal(keys[1], b) {
		t.Fatalf("%x, %v", keys, err)
	}
	for name, text := range map[string]string{
		"vide": "", "commentaire seul": "# rien\n", "courte": strings.Repeat("ab", 16) + "\n",
		"pas de l'hexadécimal": strings.Repeat("zz", 32) + "\n", "trois clés": string(FormatKeys(a, b, a)),
	} {
		if _, err := ReadKeys([]byte(text)); err == nil {
			t.Errorf("%s : accepté", name)
		}
	}
}

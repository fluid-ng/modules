// SPDX-License-Identifier: AGPL-3.0-or-later

package opaque

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func sealer(t testing.TB, fill byte) *Sealer {
	t.Helper()
	s, err := New(bytes.Repeat([]byte{fill}, KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRoundTrip(t *testing.T) {
	s := sealer(t, 1)
	for _, id := range []string{"257", "1", "a3c4f2e1-0000-4000-8000-000000000001:12", strings.Repeat("9", MaxCoreID)} {
		o := s.Seal(Message, "acct-a", id)
		if !strings.HasPrefix(o, "msg_") {
			t.Fatalf("prefix: %s", o)
		}
		got, err := s.Open(Message, "acct-a", o)
		if err != nil || got != id {
			t.Fatalf("Open(%s) = %q, %v; want %q", o, got, err, id)
		}
	}
}

// The same message keeps its identifier from one call to the next; two messages never share one.
func TestDeterministic(t *testing.T) {
	s := sealer(t, 1)
	first, second := s.Seal(Message, "a", "257"), s.Seal(Message, "a", "257")
	if first != second {
		t.Fatal("same input, two identifiers")
	}
	if s.Seal(Message, "a", "257") == s.Seal(Message, "a", "258") {
		t.Fatal("two messages, one identifier")
	}
}

// Every way an identifier must not open: the trials A3 (another account) and the type confusions.
func TestRefusals(t *testing.T) {
	s := sealer(t, 1)
	o := s.Seal(Message, "acct-a", "257")
	cases := map[string]func() (string, error){
		"another account":     func() (string, error) { return s.Open(Message, "acct-b", o) },
		"another kind":        func() (string, error) { return s.Open(Folder, "acct-a", "fld_"+strings.TrimPrefix(o, "msg_")) },
		"prefix mismatch":     func() (string, error) { return s.Open(Folder, "acct-a", o) },
		"another key":         func() (string, error) { return sealer(t, 2).Open(Message, "acct-a", o) },
		"empty":               func() (string, error) { return s.Open(Message, "acct-a", "") },
		"prefix only":         func() (string, error) { return s.Open(Message, "acct-a", "msg_") },
		"not base64":          func() (string, error) { return s.Open(Message, "acct-a", "msg_!!!!") },
		"padded base64":       func() (string, error) { return s.Open(Message, "acct-a", o+"=") },
		"truncated":           func() (string, error) { return s.Open(Message, "acct-a", o[:len(o)-2]) },
		"core id in the open": func() (string, error) { return s.Open(Message, "acct-a", "msg_257") },
		"too long":            func() (string, error) { return s.Open(Message, "acct-a", "msg_"+strings.Repeat("A", 2000)) },
		// Found by FuzzOpen: the base64 decoder skips line breaks, even in strict mode.
		"line break inside": func() (string, error) { return s.Open(Message, "acct-a", o[:10]+"\r\n"+o[10:]) },
		"space inside":      func() (string, error) { return s.Open(Message, "acct-a", o[:10]+" "+o[10:]) },
	}
	for name, open := range cases {
		if got, err := open(); !errors.Is(err, ErrInvalid) || got != "" {
			t.Errorf("%s: %q, %v; want ErrInvalid", name, got, err)
		}
	}
}

// MaxLen is the length of an identifier sealed from the longest core identifier: one character more
// never opens.
func TestMaxLen(t *testing.T) {
	s := sealer(t, 1)
	for _, kind := range Kinds {
		o := s.Seal(kind, "acct-a", strings.Repeat("9", MaxCoreID))
		if len(o) != MaxLen(kind) {
			t.Errorf("%s: %d, MaxLen %d", kind, len(o), MaxLen(kind))
		}
		if _, err := s.Open(kind, "acct-a", o+"A"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: one more character: %v", kind, err)
		}
	}
}

// Every flipped bit of a sealed value is refused, the version and the nonce included.
func TestTampering(t *testing.T) {
	s := sealer(t, 1)
	o := s.Seal(Thread, "acct-a", "-312")
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(o, "thr_"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		for bit := range 8 {
			b := bytes.Clone(raw)
			b[i] ^= 1 << bit
			forged := "thr_" + base64.RawURLEncoding.EncodeToString(b)
			if got, err := s.Open(Thread, "acct-a", forged); err == nil {
				t.Fatalf("byte %d bit %d: forged value opens to %q", i, bit, got)
			}
		}
	}
}

// A valid tag under another nonce would give a second form of the same identifier: the synthetic
// IV check refuses it, even with the right key.
func TestOneFormPerIdentifier(t *testing.T) {
	s := sealer(t, 1)
	ad := associated(Message, "acct-a")
	nonce := bytes.Repeat([]byte{7}, nonceSize)
	out := append([]byte{version}, nonce...)
	out = s.aead.Seal(out, nonce, []byte("257"), ad)
	if _, err := s.Open(Message, "acct-a", "msg_"+base64.RawURLEncoding.EncodeToString(out)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a second form opened: %v", err)
	}
}

// The associated data cannot be shifted between kind and account.
func TestAssociatedDataIsUnambiguous(t *testing.T) {
	if bytes.Equal(associated("ms", "gacct"), associated("msg", "acct")) {
		t.Fatal("two pairs, one associated data")
	}
}

func TestKeySize(t *testing.T) {
	if _, err := New(make([]byte, 16)); err == nil {
		t.Fatal("a 16-byte key was accepted")
	}
}

func TestSealRefusesBadCoreIDs(t *testing.T) {
	s := sealer(t, 1)
	for _, id := range []string{"", strings.Repeat("x", MaxCoreID+1)} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Seal(%d bytes) did not panic", len(id))
				}
			}()
			s.Seal(Message, "a", id)
		}()
	}
}

// FuzzOpen feeds Open anything a client could send: it never panics, and whatever opens seals back
// to the very same string.
func FuzzOpen(f *testing.F) {
	s := sealer(f, 1)
	f.Add(s.Seal(Message, "acct-a", "257"))
	f.Add("msg_")
	f.Add("msg_AAAA")
	f.Add("fld_" + strings.Repeat("_", 40))
	f.Fuzz(func(t *testing.T, in string) {
		id, err := s.Open(Message, "acct-a", in)
		if err != nil {
			return
		}
		if again := s.Seal(Message, "acct-a", id); again != in {
			t.Fatalf("%q opens to %q, which seals to %q", in, id, again)
		}
	})
}

// The Go core's identifiers are uuids, on accounts that are uuids too, and its cursors are
// « position/date »: each kind seals and opens as Zimbra's do, within MaxLen, and one account's
// identifier never opens on another nor seals the same.
func TestGoCoreIdentifiers(t *testing.T) {
	s := sealer(t, 1)
	a, b := "0b9e1c2a-4d3f-4e5a-8b6c-7d8e9f0a1b2c", "0b9e1c2a-4d3f-4e5a-8b6c-7d8e9f0a1b2d"
	for kind, id := range map[Kind]string{
		Message: "1a000000-0000-4000-8000-000000000001",
		Thread:  "1a000000-0000-4000-8000-000000000002",
		Folder:  "1a000000-0000-4000-8000-000000000003",
		Cursor:  "4999/1797000000000",
		Contact: "1a000000-0000-4000-8000-000000000004",
		Entry:   "1a000000-0000-4000-8000-000000000005",
		Account: a,
	} {
		o := s.Seal(kind, a, id)
		if len(o) > MaxLen(kind) {
			t.Errorf("%s: %d past MaxLen %d", kind, len(o), MaxLen(kind))
		}
		if got, err := s.Open(kind, a, o); err != nil || got != id {
			t.Errorf("%s: Open = %q, %v; want %q", kind, got, err, id)
		}
		if got, err := s.Open(kind, b, o); !errors.Is(err, ErrInvalid) || got != "" {
			t.Errorf("%s: another account opens it: %q, %v", kind, got, err)
		}
		if s.Seal(kind, b, id) == o {
			t.Errorf("%s: two accounts, one identifier", kind)
		}
	}
}

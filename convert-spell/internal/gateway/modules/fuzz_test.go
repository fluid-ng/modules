// SPDX-License-Identifier: AGPL-3.0-or-later

package modules

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// FuzzDecode: whatever module.json holds, Decode answers a manifest or ErrManifest, never a
// panic; and a manifest it takes is taken again the same.
func FuzzDecode(f *testing.F) {
	f.Add(testManifest(f))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"id":"a","id":"b"}`))
	f.Add([]byte(`{"scopes":{"required":["mail.read"],"optional":[]}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := Decode(b)
		if err != nil {
			if !errors.Is(err, ErrManifest) {
				t.Fatalf("an error of another kind: %v", err)
			}
			return
		}
		again, err := Decode(b)
		if err != nil || again.ID != m.ID || again.BinarySHA != m.BinarySHA || len(again.Scopes()) != len(m.Scopes()) {
			t.Fatalf("taken twice, not the same: %v", err)
		}
		if len(m.Scopes()) == 0 || !idPattern.MatchString(m.ID) || !absolute(m.Binary) {
			t.Fatalf("a manifest taken against its rules: %+v", m)
		}
	})
}

// FuzzVerify: whatever module.json.sig holds, Verify answers nil or ErrSignature, never a panic;
// and against the OpenSSH vector's key, only the vector's own signature, as armored, or with its
// line ends changed, is taken.
func FuzzVerify(f *testing.F) {
	message, sig, key := vector(f)
	f.Add(sig)
	f.Add([]byte(armorBegin + "\n" + armorEnd + "\n"))
	f.Add(bytes.Replace(sig, []byte("U1NIU0lH"), []byte("U1NIU0lI"), 1))
	f.Fuzz(func(t *testing.T, s []byte) {
		err := Verify(message, s, []Key{key})
		if err != nil && !errors.Is(err, ErrSignature) {
			t.Fatalf("an error of another kind: %v", err)
		}
		if err != nil {
			return
		}
		got, err1 := unarmor(s)
		want, err2 := unarmor(sig)
		if err1 != nil || err2 != nil || !bytes.Equal(got, want) {
			t.Fatalf("a signature taken that is not the vector's: %q", s)
		}
	})
}

// FuzzTicket: whatever Authorization a module sends, ticketOf answers one ticket of the drawn
// alphabet and length or nothing, never a panic; and a ticket the memory did not issue is unknown.
func FuzzTicket(f *testing.F) {
	tk := NewTickets(nil)
	s, err := tk.OpenSession("acc-1", "user@example.org", "token-1")
	if err != nil {
		f.Fatal(err)
	}
	issued, _, err := tk.Issue(s, Mandate{Module: "mod-a", UID: 1001, Purpose: PurposePanel})
	if err != nil {
		f.Fatal(err)
	}
	f.Add("Ticket " + issued)
	f.Add("ticket  " + issued)
	f.Add("Bearer x")
	f.Add("Ticket " + issued + "\x00")
	f.Fuzz(func(t *testing.T, v string) {
		ticket, ok := ticketOf(http.Header{"Authorization": {v}})
		if !ok {
			return
		}
		if len(ticket) == 0 || len(ticket) > maxTicket || strings.Trim(ticket, alphabet) != "" {
			t.Fatalf("a ticket outside its alphabet: %q", ticket)
		}
		if _, err := tk.Use(ticket, 1001); err != nil && ticket == issued {
			t.Fatalf("the ticket issued: %v", err)
		} else if err == nil && ticket != issued {
			t.Fatalf("a ticket never issued: %q", ticket)
		}
	})
}

const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"

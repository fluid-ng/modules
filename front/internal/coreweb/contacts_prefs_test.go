// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func withEmailedPrefs(t *testing.T) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := loggedIn(t)
	withContacts(f)
	withCalendars(f) // the fake plays the preferences with the calendars
	f.Prefs = map[string]any{"id": "singleton", "timeZone": "Europe/Paris", "autoAddEmailed": false, "emailedAddressBookId": nil}
	forgetSession(s, ctx)
	return s, f, ctx
}

func bookIDsOf(t *testing.T, s *Store, ctx context.Context) map[string]string {
	t.Helper()
	books, err := s.AddressBooks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, b := range books {
		m[b.ID] = b.Name
	}
	return m
}

// The option is the core's autoAddEmailed, and nothing is added without a book; the completions are not offered.
func TestContactPrefsAreTheCores(t *testing.T) {
	s, f, ctx := withEmailedPrefs(t)
	p, err := s.ContactPrefs(ctx)
	if err != nil || p.AutoAdd || p.GalOffered || p.SharedOffered {
		t.Fatalf("%+v %v", p, err)
	}
	f.Prefs["autoAddEmailed"] = true // on, but the core names no book: nothing is added
	if p, _ := s.ContactPrefs(ctx); p.AutoAdd {
		t.Errorf("an option on with no book adds nothing: %+v", p)
	}
	f.Prefs["emailedAddressBookId"] = "bk-team"
	if p, _ := s.ContactPrefs(ctx); !p.AutoAdd {
		t.Errorf("%+v", p)
	}
	f.Prefs = nil
	forgetSession(s, ctx)
	if _, err := s.ContactPrefs(ctx); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a core without preferences: %v", err)
	}
	if err := s.WriteContactPrefs(ctx, mail.ContactPrefs{AutoAdd: true}); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("%v", err)
	}
}

// Turning it on makes the book, named in the person's language, and has the preferences name it in the same request; it is « 13 ». Turning it off
// keeps the book, and on again names it again; a book that is destroyed is forgotten by the core, and the option makes another.
func TestTurnTheEmailedContactsOnAndOff(t *testing.T) {
	s, f, ctx := withEmailedPrefs(t)
	if err := s.WriteContactPrefs(ctx, mail.ContactPrefs{AutoAdd: true, Gal: true, Shared: true}); err != nil {
		t.Fatal(err)
	}
	if f.BooksMade != 1 || f.Prefs["autoAddEmailed"] != true || f.Prefs["emailedAddressBookId"] != "bk-new1" || f.Prefs["timeZone"] != "Europe/Paris" {
		t.Fatalf("made %d, prefs %v", f.BooksMade, f.Prefs)
	}
	if got := bookIDsOf(t, s, ctx)[mail.AddressBookEmailed]; got != "Emailed contacts" {
		t.Errorf("« 13 » is the book the preferences name: %q", got)
	}
	if p, _ := s.ContactPrefs(ctx); !p.AutoAdd || p.Gal || p.Shared {
		t.Errorf("%+v", p)
	}
	if err := s.WriteContactPrefs(ctx, mail.ContactPrefs{AutoAdd: false}); err != nil || f.Prefs["autoAddEmailed"] != false || f.Prefs["emailedAddressBookId"] != "bk-new1" {
		t.Fatalf("off keeps the book: %v %v", err, f.Prefs)
	}
	if err := s.WriteContactPrefs(ctx, mail.ContactPrefs{AutoAdd: true}); err != nil || f.BooksMade != 1 || f.Prefs["autoAddEmailed"] != true {
		t.Fatalf("on again names the same book: %v, made %d", err, f.BooksMade)
	}
	// The person destroys the book: the core forgets it, nothing is added, the front says the option is off.
	f.bookSet(map[string]any{"destroy": []any{"bk-new1"}})
	if p, _ := s.ContactPrefs(ctx); p.AutoAdd {
		t.Errorf("a destroyed book: %+v", p)
	}
	if _, there := bookIDsOf(t, s, ctx)[mail.AddressBookEmailed]; there {
		t.Errorf("no « 13 » without a book")
	}
	if err := s.WriteContactPrefs(ctx, mail.ContactPrefs{AutoAdd: true}); err != nil || f.BooksMade != 2 || f.Prefs["emailedAddressBookId"] != "bk-new2" {
		t.Errorf("a new one: %v, made %d, %v", err, f.BooksMade, f.Prefs)
	}
}

// If the preferences refuse the new book, it is taken away again: a second try does not make a second one.
func TestAnEmailedBookNotNamedIsDestroyed(t *testing.T) {
	s, f, ctx := withEmailedPrefs(t)
	f.PrefsSetFails = true
	if err := s.WriteContactPrefs(ctx, mail.ContactPrefs{AutoAdd: true}); !errors.Is(err, mail.ErrRefused) {
		t.Fatalf("%v", err)
	}
	for _, b := range f.Books {
		if b["id"] == "bk-new1" {
			t.Errorf("the book is left: %v", f.Books)
		}
	}
}

// The default book that the preferences name stays « 7 »: it is not made a « 13 », and no other is made for the option.
func TestTheDefaultBookNamedStaysSeven(t *testing.T) {
	s, f, ctx := withEmailedPrefs(t)
	f.Prefs["autoAddEmailed"], f.Prefs["emailedAddressBookId"] = true, "bk-main"
	ids := bookIDsOf(t, s, ctx)
	if _, there := ids[mail.AddressBookEmailed]; there || ids[mail.AddressBookContacts] == "" {
		t.Errorf("%v", ids)
	}
	if p, _ := s.ContactPrefs(ctx); !p.AutoAdd {
		t.Errorf("%+v", p)
	}
	if err := s.WriteContactPrefs(ctx, mail.ContactPrefs{AutoAdd: true}); err != nil || f.BooksMade != 0 {
		t.Errorf("%v, made %d", err, f.BooksMade)
	}
}

// « 13 » is a book like another: listed, read, shared, cards move to it and from it, a card says it.
func TestTheEmailedBookIsABook(t *testing.T) {
	s, f, ctx := withEmailedPrefs(t)
	f.Prefs["autoAddEmailed"], f.Prefs["emailedAddressBookId"] = true, "bk-team"
	books, _ := s.AddressBooks(ctx)
	var got mail.Folder
	for _, b := range books {
		if b.ID == mail.AddressBookEmailed {
			got = b
		}
		if b.ID == "bk-team" {
			t.Errorf("the book has one identifier: %+v", b)
		}
	}
	if got.ID == "" || !got.CanShare || got.Name != "Équipe" || got.Icon != "sent" {
		t.Fatalf("%+v", books)
	}
	l, err := s.ListContacts(ctx, mail.AddressBookEmailed, "", 0, 50)
	if err != nil || len(l) != 2 {
		t.Fatalf("the cards of the book: %v %v", names(l), err)
	}
	if err := s.ActContact(ctx, "c1", mail.ContactMove, mail.AddressBookEmailed); err != nil {
		t.Fatal(err)
	}
	if c, err := s.Contact(ctx, mail.AddressBookContacts, "c1"); err != nil || c.AddressBookID != mail.AddressBookEmailed {
		t.Errorf("a card says its book: %+v %v", c, err)
	}
	if err := s.ActContact(ctx, "c1", mail.ContactMove, mail.AddressBookContacts); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Contact(ctx, mail.AddressBookContacts, "c1"); c.AddressBookID != mail.AddressBookContacts {
		t.Errorf("%+v", c)
	}
}

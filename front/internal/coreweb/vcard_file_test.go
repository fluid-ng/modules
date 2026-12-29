// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func withVCard(t *testing.T) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := loggedIn(t)
	withContacts(f)
	f.VCard = true
	forgetSession(s, ctx)
	return s, f, ctx
}

func vcf(i int) string {
	return fmt.Sprintf("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:urn:uuid:imp-%04d\r\nFN:Imp %d\r\nN:Imp;N%d;;;\r\nEMAIL:i%d@example.org\r\nEND:VCARD\r\n", i, i, i, i)
}

func vcfs(from, to int) string {
	var b strings.Builder
	for i := from; i < to; i++ {
		b.WriteString(vcf(i))
	}
	return b.String()
}

func readAll(t *testing.T, b *mail.AttachmentBlob) string {
	t.Helper()
	defer b.Body.Close()
	data, err := io.ReadAll(b.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// An address book is exported as a vCard file in 3.0, as CardDAV serves it (the core's own export, asked with no version, keeps each card
// as it was written and mixes the versions); the file is the user's own upload, downloaded in its own account, also for a book that
// is shared.
func TestExportAddressBook(t *testing.T) {
	s, f, ctx := withVCard(t)
	b, err := s.ExportAddressBook(ctx, mail.AddressBookContacts)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "contacts.vcf" || !strings.HasPrefix(b.Type, "text/vcard") {
		t.Errorf("file: %+v", b)
	}
	text := readAll(t, b)
	if n := strings.Count(text, "BEGIN:VCARD"); n != 5 || strings.Count(text, "VERSION:3.0") != 5 {
		t.Errorf("%d cards: %q", n, text)
	}
	if got := f.Exports[0]; got["version"] != "3.0" || got["addressBookId"] != "bk-main" || got["accountId"] != "A1" {
		t.Errorf("asked: %v", got)
	}
	f.Shared = map[string]*fakeShare{"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true,
		"myRights": map[string]any{"mayRead": true}}}, Cards: []map[string]any{newCard("s1", "us1", []string{"sb"}, map[string]any{"name": cardName("Sam", "Shared")})}}}
	forgetSession(s, ctx)
	b, err = s.ExportAddressBook(ctx, "S1:sb")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Exports[1]; got["accountId"] != "S1" || got["addressBookId"] != "sb" {
		t.Errorf("asked: %v", got)
	}
	if !strings.Contains(readAll(t, b), "FN:Sam Shared") || !strings.Contains(f.Downloads[len(f.Downloads)-1], "/jmap/download/A1/ex-2/") {
		t.Errorf("downloaded: %v", f.Downloads)
	}
}

func TestExportRefusals(t *testing.T) {
	s, f, ctx := withVCard(t)
	for _, id := range []string{mail.AddressBookDirectory, mail.AddressBookTrash, mail.AddressBookEmailed, "nope"} {
		if _, err := s.ExportAddressBook(ctx, id); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
	}
	f.ExportFull = true
	if _, err := s.ExportAddressBook(ctx, mail.AddressBookContacts); !errors.Is(err, errExportTooBig) {
		t.Errorf("over quota: %v", err)
	}
	f.ExportFull, f.VCard = false, false
	forgetSession(s, ctx)
	if _, err := s.ExportAddressBook(ctx, mail.AddressBookContacts); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("without the capability: %v", err)
	}
}

// A file is uploaded once, read by the core, and its cards made in the book; read again, the cards are in the account already
// and are counted, whatever words the core says it in.
func TestImportVCards(t *testing.T) {
	s, f, ctx := withVCard(t)
	r, err := s.ImportVCards(ctx, mail.AddressBookContacts, vcfs(0, 3))
	if err != nil || r != (mail.ImportResult{Created: 3}) {
		t.Fatalf("%+v %v", r, err)
	}
	if len(f.Uploads) != 1 || f.Called["ContactCard/parse"] != 1 || f.Called["ContactCard/set"] != 1 {
		t.Errorf("uploads %d, parse %d, set %d", len(f.Uploads), f.Called["ContactCard/parse"], f.Called["ContactCard/set"])
	}
	var got []string
	for _, c := range f.Cards {
		if strings.HasPrefix(jstr(c["uid"]), "urn:uuid:imp-") {
			got = append(got, jstr(jobj(c["name"])["full"]))
			sameJSON(t, "books", c["addressBookIds"], map[string]any{"bk-main": true})
			if c["id"] == nil || c["@type"] != "Card" {
				t.Errorf("card: %v", c)
			}
		}
	}
	if len(got) != 3 {
		t.Errorf("cards: %q", got)
	}
	// Read again: the uid is taken. The front reads the property, never the words.
	f.DupWords = "un autre mot du cœur"
	r, err = s.ImportVCards(ctx, mail.AddressBookContacts, vcfs(0, 5))
	if err != nil || r != (mail.ImportResult{Created: 2, Existing: 3}) {
		t.Errorf("again: %+v %v", r, err)
	}
}

// What is exported can be imported by another account: the same cards come back.
func TestImportWhatIsExported(t *testing.T) {
	s, f, ctx := withVCard(t)
	b, err := s.ExportAddressBook(ctx, mail.AddressBookContacts)
	if err != nil {
		t.Fatal(err)
	}
	text := readAll(t, b)
	f.Cards = nil
	r, err := s.ImportVCards(ctx, mail.AddressBookContacts, text)
	if err != nil || r.Created != 5 || r.Refused != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	c, err := s.ContactByAddress(ctx, "zoe@example.com")
	if err != nil || c.NameFull != "Zoé Zola" {
		t.Errorf("%+v %v", c, err)
	}
}

// One card the core would refuse to make (a photo too large) refuses the whole file: the file is cut in pieces of a hundred, and a
// piece in single cards, so that it takes that card alone.
func TestImportOneCardRefusedTheOthersStay(t *testing.T) {
	s, f, ctx := withVCard(t)
	var b strings.Builder
	for i := range 250 {
		if i == 120 {
			b.WriteString("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:urn:uuid:big\r\nFN:Big\r\nPHOTO;ENCODING=b;TYPE=JPEG:" + strings.Repeat("QUJD", 40000) + "\r\nEND:VCARD\r\n")
			continue
		}
		b.WriteString(vcf(i))
	}
	r, err := s.ImportVCards(ctx, mail.AddressBookContacts, b.String())
	if err != nil || r != (mail.ImportResult{Created: 249, Refused: 1}) {
		t.Fatalf("%+v %v", r, err)
	}
	// The whole file, three pieces, and the hundred cards of the piece that was refused.
	if len(f.Uploads) != 1+3+100 {
		t.Errorf("%d uploads", len(f.Uploads))
	}
	// One card alone that is refused is said so.
	if err := s.ImportVCard(ctx, mail.AddressBookContacts, "BEGIN:VCARD\r\nFN:x\r\nEND:VCARD\r\n"); !errors.Is(err, errCardRefused) {
		t.Errorf("a card the core does not read: %v", err)
	}
	if err := s.ImportVCard(ctx, mail.AddressBookContacts, vcf(5000)); err != nil {
		t.Errorf("one card: %v", err)
	}
	if err := s.ImportVCard(ctx, mail.AddressBookContacts, vcf(5000)); !errors.Is(err, errCardThere) {
		t.Errorf("the same again: %v", err)
	}
}

// The bounds of the core are the front's before any upload: more than 10 000 cards, none, no capability.
func TestImportBounds(t *testing.T) {
	s, f, ctx := withVCard(t)
	for text, want := range map[string]error{vcfs(0, 10001): errTooManyCards, "just text": mail.ErrUnreadable} {
		if _, err := s.ImportVCards(ctx, mail.AddressBookContacts, text); !errors.Is(err, want) {
			t.Errorf("%.20q: %v, want %v", text, err, want)
		}
	}
	for _, id := range []string{mail.AddressBookDirectory, mail.AddressBookTrash, "nope"} {
		if _, err := s.ImportVCards(ctx, id, vcf(1)); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if len(f.Uploads) != 0 {
		t.Errorf("%d uploads", len(f.Uploads))
	}
	f.VCard = false
	forgetSession(s, ctx)
	if _, err := s.ImportVCards(ctx, mail.AddressBookContacts, vcf(1)); !errors.Is(err, mail.ErrNotOffered) || len(f.Uploads) != 0 {
		t.Errorf("without the capability: %v, %d uploads", err, len(f.Uploads))
	}
}

// Cards go to the core so many at a time as it takes by a set, and as a request holds; an error comes with what was done before it.
func TestImportInSetsAndNotAtomic(t *testing.T) {
	s, f, ctx := withVCard(t)
	f.MaxSet = 100
	forgetSession(s, ctx)
	r, err := s.ImportVCards(ctx, mail.AddressBookContacts, vcfs(0, 250))
	if err != nil || r.Created != 250 || f.Called["ContactCard/set"] != 3 {
		t.Errorf("%+v %v, %d sets", r, err, f.Called["ContactCard/set"])
	}
	f.SetFailsAt = f.Called["ContactCard/set"] + 2
	r, err = s.ImportVCards(ctx, mail.AddressBookContacts, vcfs(1000, 1250))
	if err == nil || r.Created != 100 {
		t.Errorf("an error after the first set: %+v %v", r, err)
	}
	// The size of a request: ten cards of three Ko do not go in one.
	f.SetFailsAt, f.MaxRequest = 0, 20<<10
	forgetSession(s, ctx)
	var b strings.Builder
	for i := 2000; i < 2010; i++ {
		b.WriteString(strings.Replace(vcf(i), "END:VCARD", "NOTE:"+strings.Repeat("n", 3000)+"\r\nEND:VCARD", 1))
	}
	sets := f.Called["ContactCard/set"]
	r, err = s.ImportVCards(ctx, mail.AddressBookContacts, b.String())
	if err != nil || r.Created != 10 || f.Called["ContactCard/set"]-sets < 2 {
		t.Errorf("%+v %v, %d sets", r, err, f.Called["ContactCard/set"]-sets)
	}
}

// In a shared book, one writes in the owner's account, the file being the user's own upload; a book that is only read offers no import,
// and nothing is uploaded.
func TestImportInASharedBook(t *testing.T) {
	s, f, ctx := withVCard(t)
	f.Shared = map[string]*fakeShare{
		"S1": {Name: "claire@example.org", Books: []map[string]any{{"id": "sb", "name": "Clients", "isDefault": true, "myRights": map[string]any{"mayRead": true, "mayWrite": true}}}},
		"S2": {Name: "dan@example.org", Books: []map[string]any{{"id": "rb", "name": "Lecture", "isDefault": true, "myRights": map[string]any{"mayRead": true}}}},
	}
	forgetSession(s, ctx)
	r, err := s.ImportVCards(ctx, "S1:sb", vcfs(0, 2))
	if err != nil || r.Created != 2 || len(f.Shared["S1"].Cards) != 2 || len(f.Cards) != 6 {
		t.Fatalf("%+v %v: shared %d, own %d", r, err, len(f.Shared["S1"].Cards), len(f.Cards))
	}
	uploads := len(f.Uploads)
	if _, err := s.ImportVCards(ctx, "S2:rb", vcfs(0, 2)); !errors.Is(err, mail.ErrRefused) || len(f.Uploads) != uploads || len(f.Shared["S2"].Cards) != 0 {
		t.Errorf("a book that is read: %v", err)
	}
}

// A card of a version the core does not read (2.1) is not sent: the core would refuse the whole file for it, then each piece, then each
// card. It is counted apart and nothing is uploaded for it; the others go.
func TestImportVersionsTheCoreDoesNotRead(t *testing.T) {
	s, f, ctx := withVCard(t)
	old := strings.ReplaceAll(vcfs(0, 1000), "VERSION:3.0", "VERSION:2.1")
	r, err := s.ImportVCards(ctx, mail.AddressBookContacts, old)
	if err != nil || r != (mail.ImportResult{Version: 1000}) || len(f.Uploads) != 0 {
		t.Fatalf("%+v %v, %d uploads", r, err, len(f.Uploads))
	}
	r, err = s.ImportVCards(ctx, mail.AddressBookContacts, vcfs(5000, 5005)+strings.ReplaceAll(vcfs(6000, 6003), "VERSION:3.0", "VERSION:2.1"))
	if err != nil || r != (mail.ImportResult{Created: 5, Version: 3}) {
		t.Errorf("mixed: %+v %v", r, err)
	}
	if err := s.ImportVCard(ctx, mail.AddressBookContacts, strings.ReplaceAll(vcf(7000), "VERSION:3.0", "VERSION:2.1")); !errors.Is(err, errCardVersion) {
		t.Errorf("one card: %v", err)
	}
}

// When every piece fails, the tries do not run on for as many requests as there are cards: past a bound the cards of the pieces left
// are counted untried, and the import says it stopped.
func TestImportCascadeIsBounded(t *testing.T) {
	s, f, ctx := withVCard(t)
	var b strings.Builder
	for range 250 {
		b.WriteString("BEGIN:VCARD\r\nFN:x\r\nEND:VCARD\r\n") // says no version: sent, and refused by the core
	}
	r, err := s.ImportVCards(ctx, mail.AddressBookContacts, b.String())
	if err != nil || r.Refused != 200 || r.Untried != 50 || r.Created != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	if n := len(f.Uploads); n > importUploads(250) || f.Called["ContactCard/parse"] > importUploads(250) {
		t.Errorf("%d uploads, %d parses, more than %d", n, f.Called["ContactCard/parse"], importUploads(250))
	}
}

// An account without an upload address says so, as sending a file does.
func TestPutBlobWithoutAnUploadAddress(t *testing.T) {
	s, f, ctx := withVCard(t)
	f.NoUploadURL = true
	forgetSession(s, ctx)
	if _, err := s.ImportVCards(ctx, mail.AddressBookContacts, vcf(1)); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("%v", err)
	}
}

// A card refused in each of the first pieces does not take the pieces after them: the file and every piece are always tried, only the
// single cards share a bound.
func TestImportRefusedPiecesDoNotStopTheLaterOnes(t *testing.T) {
	s, f, ctx := withVCard(t)
	var b strings.Builder
	for i := range 1000 {
		if i == 10 || i == 110 || i == 210 {
			b.WriteString("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:urn:uuid:big" + strconv.Itoa(i) + "\r\nFN:Big\r\nPHOTO;ENCODING=b;TYPE=JPEG:" + strings.Repeat("QUJD", 40000) + "\r\nEND:VCARD\r\n")
			continue
		}
		b.WriteString(vcf(i))
	}
	r, err := s.ImportVCards(ctx, mail.AddressBookContacts, b.String())
	// Pieces one and two are tried card by card; the third is left untried; the seven after it are made whole.
	if err != nil || r != (mail.ImportResult{Created: 898, Refused: 2, Untried: 100}) {
		t.Fatalf("%+v %v", r, err)
	}
	if n := len(f.Uploads); n != importUploads(1000) || f.Called["ContactCard/parse"] != importUploads(1000) {
		t.Errorf("%d uploads, %d parses, want %d", n, f.Called["ContactCard/parse"], importUploads(1000))
	}
}

// A last piece of one card (301 cards: three pieces of a hundred, and one) is sent as any piece, though the cards alone are not tried
// any more: it is not a card born of the cutting of a refused piece.
func TestImportLastPieceOfOneCardIsSent(t *testing.T) {
	s, f, ctx := withVCard(t)
	var b strings.Builder
	for i := range 301 {
		if i == 10 || i == 110 {
			b.WriteString("BEGIN:VCARD\r\nVERSION:3.0\r\nUID:urn:uuid:big" + strconv.Itoa(i) + "\r\nFN:Big\r\nPHOTO;ENCODING=b;TYPE=JPEG:" + strings.Repeat("QUJD", 40000) + "\r\nEND:VCARD\r\n")
			continue
		}
		b.WriteString(vcf(i))
	}
	r, err := s.ImportVCards(ctx, mail.AddressBookContacts, b.String())
	// Two pieces refused and cut in single cards use the whole bound; the third and the last card are made all the same.
	if err != nil || r != (mail.ImportResult{Created: 299, Refused: 2}) {
		t.Fatalf("%+v %v", r, err)
	}
	if n := len(f.Uploads); n != importUploads(301) {
		t.Errorf("%d uploads, want %d", n, importUploads(301))
	}
}

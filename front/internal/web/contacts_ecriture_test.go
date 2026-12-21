// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// coreLike is a source that writes contacts as the core does: no trash of contacts (no « 3 » among the address books, ContactTrash
// not offered), a photo that is the record's own, which it takes as an image. It keeps what it was given.
type coreLike struct {
	*demo.Store
	destroyed []string
	photo     []byte
	photoErr  error
	edited    *mail.Contact
	group     *mail.Contact // a group the source holds, read as it is
}

func (c *coreLike) AddressBooks(ctx context.Context) ([]mail.Folder, error) {
	books, err := c.Store.AddressBooks(ctx)
	var out []mail.Folder
	for _, b := range books {
		if b.ID != mail.AddressBookTrash {
			out = append(out, b)
		}
	}
	return out, err
}

func (c *coreLike) ActContact(ctx context.Context, ids string, op mail.OpContact, target string) error {
	switch op {
	case mail.ContactTrash:
		return mail.ErrNotOffered
	case mail.ContactDestroy:
		c.destroyed = append(c.destroyed, ids)
		return nil
	}
	return c.Store.ActContact(ctx, ids, op, target)
}

func (c *coreLike) Contact(ctx context.Context, book, id string) (*mail.Contact, error) {
	if c.group != nil && id == c.group.ID {
		g := *c.group
		return &g, nil
	}
	return c.Store.Contact(ctx, book, id)
}

func (c *coreLike) EditContact(ctx context.Context, ct mail.Contact) error {
	c.edited = &ct
	return nil
}

func (c *coreLike) Upload(context.Context, string, string, io.Reader) (string, error) {
	panic("a photo that is the record's own is not uploaded")
}

func (c *coreLike) SetContactImage(_ context.Context, _ string, r io.Reader) error {
	b, err := io.ReadAll(r)
	c.photo = b
	if err != nil {
		return err
	}
	return c.photoErr
}

func coreLikeServer(t *testing.T) (*coreLike, http.Handler) {
	t.Helper()
	c := &coreLike{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	s, err := New(c, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return c, s.Handler()
}

// A source without a trash of contacts offers the deletion of a record after a question, on the record and on the selection, and
// destroys it from its own address book; a source with one goes on offering the trash and refusing the direct destruction.
func TestContactDeletionWithoutATrash(t *testing.T) {
	c, h := coreLikeServer(t)
	_, card := get(t, h, "/ng/contacts/c/7/f/c1", nil)
	if !strings.Contains(card, `data-action="contact-detruire" data-url="/ng/contacts/c/7/f/c1/action"`) || strings.Contains(card, `hx-vals='{"op":"trash"}'`) {
		t.Errorf("the record: %.100q", card)
	}
	if _, list := get(t, h, "/ng/contacts/c/7", nil); !strings.Contains(list, `data-lot-fiches="destroy"`) || strings.Contains(list, `data-lot-fiches="trash"`) {
		t.Error("the selection")
	}
	if res, _ := sendScript(t, h, "/ng/contacts/c/7/f/c1,c2/action", "/ng/contacts/c/7", url.Values{"op": {"delete"}}); res.StatusCode != http.StatusNoContent ||
		len(c.destroyed) != 1 || c.destroyed[0] != "c1,c2" {
		t.Errorf("destruction: %d %v", res.StatusCode, c.destroyed)
	}
	if res, _ := sendScript(t, h, "/ng/contacts/c/7/f/c1/action", "/ng/contacts/c/7", url.Values{"op": {"trash"}}); res.StatusCode != http.StatusNotImplemented {
		t.Errorf("the trash is not offered: %d", res.StatusCode)
	}
	_, h = serverAccount(t)
	if _, card = get(t, h, "/ng/contacts/c/7/f/c1", nil); !strings.Contains(card, `hx-vals='{"op":"trash"}'`) || strings.Contains(card, `data-action="contact-detruire"`) {
		t.Errorf("a source with a trash: %.100q", card)
	}
	if _, list := get(t, h, "/ng/contacts/c/7", nil); !strings.Contains(list, `data-lot-fiches="trash"`) {
		t.Error("the selection of a source with a trash")
	}
}

// A source that keeps the photo in the record takes the image, and nothing is uploaded to it; what is too large is refused as it is.
func TestContactPhotoOfTheRecordItself(t *testing.T) {
	c, h := coreLikeServer(t)
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 600)
	res, body := uploadTest(t, h, "/ng/contacts/c/7/f/c2/photo", png, "HX-Request", "true")
	if res.StatusCode != http.StatusOK || string(c.photo) != png || !strings.Contains(body, `/ng/contacts/c/7/f/c2`) {
		t.Fatalf("the photo: %d %q", res.StatusCode, body)
	}
	res, _ = uploadTest(t, h, "/ng/contacts/c/7/f/c2/photo", "\x89PNG\r\n\x1a\n"+strings.Repeat("x", maxContactPhoto), "HX-Request", "true")
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: %d", res.StatusCode)
	}
	c.photoErr = mail.Say(errTest)
	res, body = uploadTest(t, h, "/ng/contacts/c/7/f/c2/photo", png, "HX-Request", "true")
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, errTest.Error()) {
		t.Errorf("a refusal of the source: %d %q", res.StatusCode, body)
	}
}

// A group says how many members have no address, and its form does not show them (they are not lines of addresses) and gives them
// back as they were: they are not lost by saving.
func TestGroupMembersWithoutAddress(t *testing.T) {
	c, h := coreLikeServer(t)
	c.group = &mail.Contact{ID: "gx", AddressBookID: "7", Group: true, NameFull: "Team", Members: []mail.Member{
		{Name: "Anne", Email: "anne@example.org", Type: "I", Value: "anne@example.org"},
		{Name: "urn:uuid:lost", Type: "C", Value: "urn:uuid:lost"},
		{Name: "Bob", Type: "C", Value: "c9"}}}
	_, card := get(t, h, "/ng/contacts/c/7/f/gx", nil)
	if !strings.Contains(card, "2 membre(s) sans adresse : un message au groupe ne les atteint pas.") {
		t.Errorf("the card: %.300q", card)
	}
	_, form := get(t, h, "/ng/contacts/c/7/f/gx/modifier", nil)
	if !strings.Contains(form, "Anne &lt;anne@example.org&gt;") || strings.Contains(form, "urn:uuid:lost") || strings.Contains(form, "Bob") {
		t.Errorf("the form: %.600q", form)
	}
	res, _ := sendScript(t, h, "/ng/contacts/c/7/f/gx", "/ng/contacts/c/7/f/gx/modifier", url.Values{"groupe": {"1"}, "nomgroupe": {"Team"}, "membres": {"Anne <anne@example.org>\ncarl@example.org"}})
	if res.StatusCode != http.StatusNoContent || c.edited == nil {
		t.Fatalf("saved: %d", res.StatusCode)
	}
	var got []string
	for _, m := range c.edited.Members {
		got = append(got, m.Type+"|"+m.Email+"|"+m.Value)
	}
	want := []string{"|anne@example.org|", "|carl@example.org|", "C||urn:uuid:lost", "C||c9"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the members: %q", got)
	}
}

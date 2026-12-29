// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// jointsWorld: a message that carries a forwarded message (part 2, a message/rfc822), and what Email/parse gives of it.
func jointsWorld(f *fakeCore) map[string]any {
	draftWorld(f)
	e := email("mj", "tj", "u-inbox", "2026-12-07T10:00:00Z")
	e["bodyStructure"] = map[string]any{"type": "multipart/mixed", "subParts": []any{
		map[string]any{"partId": "1", "blobId": "blob-text", "type": "text/plain", "size": 5},
		map[string]any{"partId": "2", "blobId": "blob-eml", "type": "message/rfc822", "name": "transfert.eml", "disposition": "attachment", "size": 900},
	}}
	f.Emails = append(f.Emails, e)
	f.Parsed = map[string]map[string]any{"blob-eml": {
		"from": []any{map[string]any{"name": "Alice", "email": "alice@example.org"}},
		"to":   []any{map[string]any{"name": "Bob", "email": "bob@example.org"}}, "cc": []any{map[string]any{"email": "carol@example.org"}},
		"subject": "Budget 2027", "sentAt": "2026-12-01T09:30:00Z", "hasAttachment": true, "preview": "Bonjour",
		"textBody":   []any{map[string]any{"partId": "1", "type": "text/plain"}},
		"htmlBody":   []any{map[string]any{"partId": "1", "type": "text/plain"}},
		"bodyValues": map[string]any{"1": map[string]any{"value": "Bonjour Bob\n\nVoici le budget."}},
		// Its files, and a message attached to it: counted, never listed, and none of their numbers goes out.
		"attachments": []any{
			map[string]any{"partId": "2", "blobId": "P1_2", "type": "application/pdf", "name": "budget.pdf", "disposition": "attachment"},
			map[string]any{"partId": "3", "blobId": "P1_3", "type": "message/rfc822", "name": "inner.eml", "disposition": "attachment"},
			map[string]any{"partId": "4", "blobId": "P1_4", "type": "image/png", "cid": "<logo>", "disposition": "inline"},
		},
	}}
	return e
}

// The message attached is read by Email/parse, from the blob of its part: who wrote it, to whom, when it was sent, its subject and its
// body. Its files are counted and not listed, a message attached to it is one of them, and nothing of it names a part of the carrying
// message (the numbers of its parts are its own).
func TestAnAttachedMessageIsRead(t *testing.T) {
	s, f, ctx := loggedIn(t)
	jointsWorld(f)
	m, err := s.AttachedMessage(ctx, "mj", "2")
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Budget 2027" || m.From != "Alice" || m.Email != "alice@example.org" || m.To != "Bob" || m.Cc != "carol@example.org" {
		t.Errorf("message = %+v", m)
	}
	if m.Date.UTC().Format("2006-01-02T15:04") != "2026-12-01T09:30" {
		t.Errorf("date = %v: the date it was sent", m.Date)
	}
	if !strings.Contains(strings.Join(m.Paragraphs, " "), "Voici le budget") {
		t.Errorf("body = %q", m.Paragraphs)
	}
	if m.UnofferedFiles != 3 {
		t.Errorf("UnofferedFiles = %d, want its three files counted", m.UnofferedFiles)
	}
	if len(m.Attachments) != 0 || len(m.Inline) != 0 || len(m.Attached) != 0 || m.ID != "" {
		t.Errorf("a number of the carrying message would be given: attachments %v, inline %v, attached %v, id %q", m.Attachments, m.Inline, m.Attached, m.ID)
	}
}

// The HTML of the message attached is read as that of any message; a message that says it has a file without naming it counts one.
func TestAnAttachedMessageInHTMLAndOneFileUnnamed(t *testing.T) {
	s, f, ctx := loggedIn(t)
	jointsWorld(f)
	p := f.Parsed["blob-eml"]
	p["htmlBody"] = []any{map[string]any{"partId": "5", "type": "text/html"}}
	p["bodyValues"] = map[string]any{"5": map[string]any{"value": "<p>Le <b>budget</b></p>"}}
	delete(p, "attachments")
	m, err := s.AttachedMessage(ctx, "mj", "2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.HTML, "<b>budget</b>") || m.UnofferedFiles != 1 {
		t.Errorf("HTML = %q, UnofferedFiles = %d", m.HTML, m.UnofferedFiles)
	}
	p["hasAttachment"] = false
	if m, err = s.AttachedMessage(ctx, "mj", "2"); err != nil || m.UnofferedFiles != 0 {
		t.Errorf("no file: %+v, %v", m, err)
	}
}

// What is no message attached is not found, and the core is not asked for a part that is not a number; a blob the core cannot read, or
// does not know, is a message that cannot be read (the block says so), not a failure of the page.
func TestAnAttachedMessageThatCannotBeRead(t *testing.T) {
	s, f, ctx := loggedIn(t)
	jointsWorld(f)
	calls := f.Called["Email/get"]
	for _, part := range []string{"x", "2.TEXT", "../2", ""} {
		if _, err := s.AttachedMessage(ctx, "mj", part); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("part %q: %v", part, err)
		}
	}
	if f.Called["Email/get"] != calls {
		t.Errorf("the core was asked for a part that is not a number")
	}
	for _, part := range []string{"1", "9"} { // a text part, and a part that is not there
		if _, err := s.AttachedMessage(ctx, "mj", part); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("part %q: %v", part, err)
		}
	}
	f.NotParsable = map[string]bool{"blob-eml": true}
	if _, err := s.AttachedMessage(ctx, "mj", "2"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("notParsable: %v", err)
	}
	f.NotParsable = nil
	delete(f.Parsed, "blob-eml")
	if _, err := s.AttachedMessage(ctx, "mj", "2"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("notFound: %v", err)
	}
}

// The body of a message attached is cut at the bound the front asks for, as that of any message, and said so: a body past it gives
// HTMLCut (the page then tells it is too long to be shown whole, and offers its .eml).
func TestAnAttachedMessageBodyIsCutAtTheBound(t *testing.T) {
	s, f, ctx := loggedIn(t)
	jointsWorld(f)
	p := f.Parsed["blob-eml"]
	p["htmlBody"] = []any{map[string]any{"partId": "5", "type": "text/html"}}
	p["bodyValues"] = map[string]any{"5": map[string]any{"value": "<p>" + strings.Repeat("a", maxBody+100) + "</p>"}}
	m, err := s.AttachedMessage(ctx, "mj", "2")
	if err != nil {
		t.Fatal(err)
	}
	if !m.HTMLCut || len(m.HTML) != maxBody {
		t.Errorf("HTMLCut = %v, %d bytes of HTML, want it cut at %d", m.HTMLCut, len(m.HTML), maxBody)
	}
}

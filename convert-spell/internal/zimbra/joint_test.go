// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The testdata getmsg-joint-*.json are what Zimbra 10.1 answered GetMsg with a part, for messages written
// by us that carry another as their part 2; ids and Message-IDs are replaced.

// attachedOf reads message 310's part part, GetMsg answering with the testdata file name.
func attachedOf(t *testing.T, name, part string) (*mail.Message, *falseZimbra) {
	t.Helper()
	s, f := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(getMsgOf(t, name))})
	m, err := s.AttachedMessage(mail.WithBody(ctxSession), "310", part)
	if err != nil {
		t.Fatal(err)
	}
	return m, f
}

// A text message attached: GetMsg is asked for it by its part, the HTML unfiltered as for the message
// read; its headers are its own, its date that of its Date header. Its excerpt would be the carrier's:
// it has none.
func TestAttachedMessageText(t *testing.T) {
	m, f := attachedOf(t, "getmsg-joint-texte.json", "2")
	q := f.last("GetMsg").Body["m"].(map[string]any)
	if q["id"] != "310" || q["part"] != "2" || q["html"] != float64(1) || q["neuter"] != float64(0) || q["needExp"] != float64(1) {
		t.Errorf("demandé %v", q)
	}
	if _, ok := q["header"]; ok {
		t.Errorf("un joint n'a pas de liste à lire : %v", q)
	}
	if m.ID != "310" || m.Subject != "Joint texte, été" || m.MessageID != "<joint-texte@example.org>" || m.From != "Alice Exemple" ||
		m.Email != "alice@example.org" || m.To != "Bob Exemple" || m.Cc != "carol" || !m.Charge ||
		!m.Date.Equal(time.UnixMilli(1795424400000)) {
		t.Errorf("en-têtes : %+v", m)
	}
	if m.Snippet != "" || m.FolderID != "" || m.Unread || m.Flagged || m.ConvID != "" {
		t.Errorf("rien du porteur : %+v", m)
	}
	if !slices.Equal(m.Paragraphs, []string{"Bonjour, voici l'été."}) || len(m.Quoted) != 1 || !strings.Contains(m.Quoted[0], "une ligne citée") {
		t.Errorf("texte %q, cité %q", m.Paragraphs, m.Quoted)
	}
	if m.HTML != "" || len(m.Attachments) != 0 {
		t.Errorf("HTML %q, pièces %v", m.HTML, m.Attachments)
	}
}

// An HTML message attached: its body, its image called by cid, both numbered in the carrier, where
// they are downloaded from. The text alternative is no attachment.
func TestAttachedMessageHTML(t *testing.T) {
	m, _ := attachedOf(t, "getmsg-joint-html.json", "2")
	if !strings.Contains(m.HTML, "<b>en gras</b>") || !strings.Contains(m.HTML, "https://images.example.org/pixel.png") {
		t.Errorf("HTML %q", m.HTML)
	}
	if !slices.Equal(m.HTMLParts, []string{"2.2.1"}) {
		t.Errorf("parties HTML %q", m.HTMLParts)
	}
	if !maps.Equal(m.Inline, map[string]string{"logo@example.org": "2.2.2"}) || len(m.Attachments) != 0 {
		t.Errorf("images %v, pièces %v", m.Inline, m.Attachments)
	}
}

// Its attachments, numbered in the carrier; a message attached to it is one of them, an .eml, and the
// reading asks for it in turn by its own part.
func TestAttachedMessageAttachments(t *testing.T) {
	m, _ := attachedOf(t, "getmsg-joint-piece.json", "2")
	if len(m.Attachments) != 1 || m.Attachments[0].Name != "budget.csv" || m.Attachments[0].Part != "2.2" {
		t.Errorf("pièces %+v", m.Attachments)
	}
	m, _ = attachedOf(t, "getmsg-joint-imbrique.json", "2")
	if !slices.Equal(m.Paragraphs, []string{"Niveau un."}) || len(m.Attachments) != 1 {
		t.Fatalf("niveau un : %q, %+v", m.Paragraphs, m.Attachments)
	}
	if a := m.Attachments[0]; a.Name != "niveau2.eml" || a.Part != "2.2" || a.Type != "message/rfc822" {
		t.Errorf("joint imbriqué %+v", a)
	}
	m, _ = attachedOf(t, "getmsg-joint-imbrique-2.json", "2.2")
	if m.Subject != "Joint niveau deux" || !slices.Equal(m.Paragraphs, []string{"Niveau deux."}) ||
		len(m.Attachments) != 1 || m.Attachments[0].Part != "2.2.2" {
		t.Errorf("niveau deux : %q %q %+v", m.Subject, m.Paragraphs, m.Attachments)
	}
}

// What is not a message is none: a part Zimbra cannot read as one (a message/rfc822 sent in base64),
// a text part, a part the message does not have. A part not written as a part number is not asked for.
func TestAttachedMessageNotFound(t *testing.T) {
	for _, name := range []string{"getmsg-joint-base64.json", "getmsg-joint-partie-texte.json"} {
		s, _ := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(getMsgOf(t, name))})
		if _, err := s.AttachedMessage(ctxSession, "310", "2"); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%s : %v", name, err)
		}
	}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(argsFault{code: "mail.NO_SUCH_PART",
		reason: "no such message part: 2.9", args: map[string]string{"name": "2.9"}})})
	if _, err := s.AttachedMessage(ctxSession, "310", "2.9"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("partie absente : %v", err)
	}
	s, f := mount(t, map[string]func(map[string]any) any{})
	for _, part := range []string{"", "0", "2.", ".2", "2..1", "2.0", "02", "2.TEXT", "a", "2/1", "../2", "2 ", "12345",
		strings.Repeat("1.", 16) + "1"} {
		if _, err := s.AttachedMessage(ctxSession, "310", part); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q : %v", part, err)
		}
	}
	if n := f.names(); len(n) != 0 {
		t.Errorf("rien ne doit partir : %q", n)
	}
	if !mail.ValidPart("2") || !mail.ValidPart("2.2.2") || !mail.ValidPart(strings.Repeat("1.", 15)+"1") {
		t.Error("des numéros de partie valides")
	}
}

// An attached message is only shown: labels or a list in the answer change nothing, and nothing else
// is asked for them.
func TestAttachedMessageDoesNothing(t *testing.T) {
	r := getMsgOf(t, "getmsg-joint-texte.json")
	m := r["m"].([]any)[0].(map[string]any)
	m["tn"], m["f"], m["l"] = "Urgent", "uf", "2"
	m["_attrs"] = map[string]any{"List-Id": "Lettre <lettre.example.org>"}
	s, f := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(r)})
	got, err := s.AttachedMessage(ctxSession, "310", "2")
	if err != nil {
		t.Fatal(err)
	}
	if got.Tags != nil || got.ListID != "" || got.Unread || got.Flagged || got.FolderID != "" || got.Invitation != nil || got.Share != nil {
		t.Errorf("%+v", got)
	}
	if n := f.names(); !slices.Equal(n, []string{"GetMsg"}) {
		t.Errorf("demandé %q", n)
	}
}

// An HTML body that comes without its content is read as it was sent, from the carrier, by its part
// there.
func TestAttachedMessageBodyReadAsSent(t *testing.T) {
	r := getMsgOf(t, "getmsg-joint-html.json")
	html := r["m"].([]any)[0].(map[string]any)["mp"].([]any)[0].(map[string]any)["mp"].([]any)[1].(map[string]any)["mp"].([]any)[0].(map[string]any)
	if html["part"] != "2.2.1" {
		t.Fatalf("partie %v", html["part"])
	}
	html["content"] = ""
	parts := &sentParts{ctype: "text/html; charset=utf-8", body: "<p>Tel qu’envoyé.</p>"}
	s := mountSent(t, map[string]func(map[string]any) any{"GetMsg": fixed(r)}, parts)
	m, err := s.AttachedMessage(mail.WithBody(ctxSession), "310", "2")
	if err != nil {
		t.Fatal(err)
	}
	if m.HTML != "<p>Tel qu’envoyé.</p>" || m.HTMLUnread {
		t.Errorf("HTML %q, non lu %v", m.HTML, m.HTMLUnread)
	}
	if asked, _ := parts.reads(); !slices.Equal(asked, []string{"/service/home/~/?auth=co&disp=a&id=310&part=2.2.1"}) {
		t.Errorf("lu %q", asked)
	}
}

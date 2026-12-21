// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func originWorld(f *fakeCore) {
	draftWorld(f)
	for _, e := range f.Emails {
		e["messageId"] = []string{e["id"].(string) + "@example.org"} // as the core gives them, without the angle brackets
	}
}

// A forward keeps its origin in a keyword of its draft, and says it again when it is opened; the sent message does not carry it.
func TestTheOriginOfAForwardIsKeptInItsDraft(t *testing.T) {
	s, f, ctx := loggedIn(t)
	originWorld(f)
	d, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "Fwd: x", Text: "y", Plain: true, Origin: "m2", ReplyType: "w"})
	if err != nil {
		t.Fatal(err)
	}
	var key string
	for k := range kw(f, d) {
		if isOriginKeyword(k) {
			key = k
		}
	}
	if key == "" || len(key) > maxKeyword || strings.ToLower(key) != key || strings.ContainsAny(key, "$: ") {
		t.Fatalf("keywords = %v", kw(f, d))
	}
	m, err := s.Message(ctx, d)
	if err != nil || m.Origin != "m2" || m.OriginType != "w" {
		t.Errorf("message = %+v, %v", m, err)
	}
	// Sent from that form, the message is written anew: it has no such keyword, and the original is marked.
	if err := s.Send(ctx, &mail.Compose{ID: d, To: bob(), Subject: "Fwd: x", Text: "y", Plain: true, Origin: m.Origin, ReplyType: m.OriginType}); err != nil {
		t.Fatal(err)
	}
	sent := f.Submissions[0]["emailId"].(string)
	for k := range kw(f, sent) {
		if isOriginKeyword(k) {
			t.Errorf("the message sent carries %q", k)
		}
	}
	if !kw(f, "m2")[kwForwarded] || f.email(d) != nil {
		t.Errorf("m2 forwarded: %v, draft there: %v", kw(f, "m2")[kwForwarded], f.email(d) != nil)
	}
}

// A reply is found by the norm: the Message-ID of its In-Reply-To, among the account's messages that are not drafts. A reply to a
// message that is gone is a plain draft; a message that is not a draft costs no search.
func TestTheOriginOfAReplyIsFoundByItsMessageID(t *testing.T) {
	s, f, ctx := loggedIn(t)
	originWorld(f)
	d, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "Re: x", Text: "y", Plain: true, Origin: "m2", ReplyType: "r", InReplyTo: "<m2@example.org>"})
	if err != nil {
		t.Fatal(err)
	}
	// The core gives the In-Reply-To in its headers.
	f.email(d)["headers"] = []map[string]any{{"name": "In-Reply-To", "value": " <m2@example.org>"}}
	m, err := s.Message(ctx, d)
	if err != nil || m.Origin != "m2" || m.OriginType != "r" || m.InReplyTo != "m2@example.org" {
		t.Fatalf("message = %+v, %v", m, err)
	}
	for k := range kw(f, d) {
		if isOriginKeyword(k) {
			t.Errorf("a reply carries %q", k)
		}
	}
	f.email(d)["headers"] = []map[string]any{{"name": "In-Reply-To", "value": " <gone@example.org>"}}
	if m, err := s.Message(ctx, d); err != nil || m.Origin != "" || m.InReplyTo != "gone@example.org" {
		t.Errorf("a reply to a message that is gone: %+v, %v", m, err)
	}
	// A draft that carries the same Message-ID is not what is answered.
	f.email("m4")["messageId"] = []string{"m2@example.org"}
	f.email(d)["headers"] = []map[string]any{{"name": "In-Reply-To", "value": " <m2@example.org>"}}
	if m, _ := s.Message(ctx, d); m.Origin != "m2" {
		t.Errorf("origin = %q", m.Origin)
	}
	queries := f.Called["Email/query"]
	if _, err := s.Message(ctx, "m1"); err != nil || f.Called["Email/query"] != queries {
		t.Errorf("a message that is not a draft was searched for: %v", err)
	}
}

// A keyword too long for an identifier of a label is not written, and a draft that is none is not read as a forward.
func TestAnOriginThatDoesNotFitIsNotKept(t *testing.T) {
	if k := originKeyword(strings.Repeat("a", 100)); k != "" {
		t.Errorf("a keyword of %d octets", len(k))
	}
	if k := originKeyword("S1:abc"); k == "" || originFromKeywords(map[string]bool{k: true}) != "S1:abc" {
		t.Errorf("round trip: %q", k)
	}
	if originFromKeywords(map[string]bool{kwOriginPrefix + "zz": true, "$draft": true}) != "" {
		t.Error("a keyword that is not hexadecimal was read")
	}
}

// A reply whose original is gone keeps the identifier it answers when it is saved again: In-Reply-To and References stay.
func TestAReplyWhoseOriginalIsGoneKeepsItsInReplyTo(t *testing.T) {
	s, f, ctx := loggedIn(t)
	originWorld(f)
	d, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "Re: x", Text: "y", Plain: true, InReplyTo: "<gone@example.org>"})
	if err != nil {
		t.Fatal(err)
	}
	e := f.email(d)
	if got := strList(e["inReplyTo"]); len(got) != 1 || got[0] != "gone@example.org" {
		t.Errorf("inReplyTo = %v", e["inReplyTo"])
	}
	if got := strList(e["references"]); len(got) != 1 || got[0] != "gone@example.org" {
		t.Errorf("references = %v", e["references"])
	}
	// A forward answers nothing, whatever the form says.
	w, _ := s.Save(ctx, &mail.Compose{To: bob(), Subject: "Fwd: x", Text: "y", Plain: true, Origin: "m2", ReplyType: "w", InReplyTo: "<m2@example.org>"})
	if f.email(w)["inReplyTo"] != nil {
		t.Errorf("a forward has an In-Reply-To: %v", f.email(w)["inReplyTo"])
	}
}

// Several messages carry the Message-ID: the one in the draft's own thread is the original.
func TestTheOriginIsThePreferredInTheDraftsThread(t *testing.T) {
	s, f, ctx := loggedIn(t)
	originWorld(f)
	other := email("m9", "t9", "u-inbox", "2026-12-09T10:00:00Z")
	other["messageId"] = []string{"m2@example.org"} // a copy of the same message in another thread, found first
	f.Emails = append([]map[string]any{other}, f.Emails...)
	d, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "Re: x", Text: "y", Plain: true, Origin: "m2", ReplyType: "r", InReplyTo: "<m2@example.org>"})
	if err != nil {
		t.Fatal(err)
	}
	f.email(d)["threadId"] = "t1" // the thread of m2
	f.email(d)["headers"] = []map[string]any{{"name": "In-Reply-To", "value": " <m2@example.org>"}}
	if m, err := s.Message(ctx, d); err != nil || m.Origin != "m2" {
		t.Errorf("origin = %q, %v", m.Origin, err)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func person(name, email string) []map[string]any {
	a := map[string]any{"email": email, "name": nil}
	if name != "" {
		a["name"] = name
	}
	return []map[string]any{a}
}

// email makes an Email of the fake core: its keywords are the words given.
func email(id, thread, mailbox, at string, kw ...string) map[string]any {
	k := map[string]bool{}
	for _, w := range kw {
		k[w] = true
	}
	return map[string]any{"id": id, "threadId": thread, "mailboxIds": map[string]bool{mailbox: true}, "keywords": k, "receivedAt": at,
		"from": person("Bob B", "bob@example.org"), "to": person("Alice A", "a@example.org"), "subject": "Subject " + id, "hasAttachment": false,
		"preview": "Preview of " + id, "messageId": []string{"<" + id + "@example.org>"}}
}

func TestListIsConversationsNewestFirstWithTheirCount(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2), box("u-trash", "Trash", nil, "trash", 2, 1, 0)}
	a1 := email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z", "$seen")
	a2 := email("m2", "t1", "u-inbox", "2026-12-03T10:00:00Z") // unread, the newest of t1
	a2["hasAttachment"] = true
	b := email("m3", "t2", "u-inbox", "2026-12-02T10:00:00Z", "$seen", "$flagged")
	c := email("m4", "t3", "u-trash", "2026-12-04T10:00:00Z")
	f.Emails = []map[string]any{a1, a2, b, c}

	cs, err := s.List(ctx, "2", mail.Filter(""), 0, 25)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 {
		t.Fatalf("List = %+v", cs)
	}
	if t1 := cs[0]; t1.ID != "t1" || t1.Count != 2 || !t1.Unread || !t1.HasAtt || t1.Subject != "Subject m2" || t1.From != "Bob B" ||
		t1.Email != "bob@example.org" || t1.FolderID != "2" || t1.Snippet != "Preview of m2" {
		t.Errorf("first conversation = %+v", cs[0])
	}
	if t2 := cs[1]; t2.ID != "t2" || t2.Count != 1 || t2.Unread || !t2.Flagged {
		t.Errorf("second conversation = %+v", cs[1])
	}
	// One request for the page, the conversations counted in it.
	if f.Called["Email/query"] != 1 || f.Called["Thread/get"] != 1 {
		t.Errorf("calls = %v", f.Called)
	}
	un, err := s.List(ctx, "2", mail.UnreadOnly, 0, 25)
	if err != nil || len(un) != 1 || un[0].ID != "t1" {
		t.Errorf("unread = %+v, %v", un, err)
	}
	flag, err := s.List(ctx, "flag", mail.Filter(""), 0, 25)
	if err != nil || len(flag) != 1 || flag[0].ID != "t2" || flag[0].FolderID != "2" {
		t.Errorf("flagged = %+v, %v", flag, err)
	}
	page, err := s.List(ctx, "2", mail.Filter(""), 1, 1)
	if err != nil || len(page) != 1 || page[0].ID != "t2" {
		t.Errorf("second page = %+v, %v", page, err)
	}
	if none, err := s.List(ctx, "no-such-folder", mail.Filter(""), 0, 25); err != nil || none != nil {
		t.Errorf("a folder that is not there = %+v, %v", none, err)
	}
	by, err := s.List(mail.WithMessages(ctx, true), "2", mail.Filter(""), 0, 25)
	if err != nil || len(by) != 3 || by[0].ID != "m2" || by[0].Count != 1 {
		t.Errorf("by message = %+v, %v", by, err)
	}
}

func withBody(id, thread, mailbox, at string, text string) map[string]any {
	e := email(id, thread, mailbox, at, "$seen")
	e["textBody"] = []map[string]any{{"partId": "1", "blobId": "b1", "size": len(text), "type": "text/plain"}}
	e["htmlBody"] = []map[string]any{{"partId": "1", "blobId": "b1", "size": len(text), "type": "text/plain"}}
	e["attachments"] = []map[string]any{}
	e["bodyValues"] = map[string]any{"1": map[string]any{"value": text, "isTruncated": false}}
	return e
}

func TestThreadOpensTheUnreadAndTheLastWithTheirBody(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 5, 2), box("u-trash", "Trash", nil, "trash", 2, 1, 0)}
	m1 := withBody("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z", "First.\n\n> old\n\nReply.")
	m2 := withBody("m2", "t1", "u-inbox", "2026-12-02T10:00:00Z", "Second.")
	m3 := withBody("m3", "t1", "u-inbox", "2026-12-03T10:00:00Z", "Third.")
	m3["keywords"] = map[string]bool{} // unread
	m2["keywords"] = map[string]bool{"$seen": true}
	m4 := withBody("m4", "t1", "u-trash", "2026-12-04T10:00:00Z", "In the trash.")
	f.Emails = []map[string]any{m3, m1, m4, m2}

	th, err := s.Thread(ctx, "t1", "2")
	if err != nil {
		t.Fatal(err)
	}
	if len(th.Messages) != 3 || th.Count != 3 || th.Subject != "Subject m1" || !th.Unread {
		t.Fatalf("thread = %+v", th.Conversation)
	}
	var got []string
	for _, m := range th.Messages {
		got = append(got, m.ID)
	}
	if strings.Join(got, ",") != "m1,m2,m3" {
		t.Errorf("order and trash: %v", got)
	}
	// The unread one and the last open; the first stays collapsed.
	if th.Messages[0].Charge || !th.Messages[2].Charge || th.Messages[1].Charge {
		t.Errorf("open messages: %v %v %v", th.Messages[0].Charge, th.Messages[1].Charge, th.Messages[2].Charge)
	}
	if m := th.Messages[2]; len(m.Blocks) == 0 || m.To != "Alice A" || m.ReplyTo.Email != "bob@example.org" || m.ConvID != "t1" ||
		m.MessageID != "<m3@example.org>" || m.FolderID != "2" {
		t.Errorf("last = %+v", m)
	}
	if m := th.Messages[0]; m.Snippet != "Preview of m1" || m.Date.IsZero() || m.Paragraphs != nil {
		t.Errorf("collapsed = %+v", m)
	}
	// Seen from the trash, only what the trash holds.
	tr, err := s.Thread(ctx, "t1", "3")
	if err != nil || len(tr.Messages) != 1 || tr.Messages[0].ID != "m4" {
		t.Errorf("from the trash = %+v, %v", tr, err)
	}
	if _, err := s.Thread(ctx, "t-none", "2"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a thread that is not there = %v", err)
	}
	// Two requests: the structure of the thread (Thread/get, the summaries), then the messages that open, together.
	before := countOf(f, "/jmap/api")
	if _, err := s.Thread(ctx, "t1", "2"); err != nil {
		t.Fatal(err)
	}
	if n := countOf(f, "/jmap/api") - before; n != 3 {
		t.Errorf("a conversation took %d requests: Thread/get, its messages, the open ones", n)
	}
}

func TestMessageReadsItsPartsAndItsHeaders(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 1, 1)}
	e := email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z")
	e["cc"] = person("Carol", "carol@example.org")
	e["bcc"] = person("Dave", "dave@example.org")
	e["replyTo"] = person("List", "list@example.org")
	e["headers"] = []map[string]any{{"name": "List-Id", "value": " News <news.example.org>"},
		{"name": "Disposition-Notification-To", "value": "Bob B <bob@example.org>"}, {"name": "X-Other", "value": "x"}}
	html := `<p>Hello <img src="cid:logo@x"></p>`
	e["htmlBody"] = []map[string]any{{"partId": "2", "blobId": "bh", "size": len(html), "type": "text/html"}}
	e["textBody"] = []map[string]any{{"partId": "1", "blobId": "bt", "size": 5, "type": "text/plain"}}
	e["attachments"] = []map[string]any{
		{"partId": "3", "blobId": "bl", "size": 2048, "type": "image/png", "name": "logo.png", "cid": "<logo@x>", "disposition": "inline"},
		{"partId": "4", "blobId": "bf", "size": 4096, "type": "application/pdf", "name": "doc.pdf", "disposition": "attachment"},
		{"partId": "5", "blobId": "bu", "size": 10, "type": "image/png", "cid": "<unused@x>"},
	}
	e["bodyValues"] = map[string]any{"1": map[string]any{"value": "Hello", "isTruncated": false},
		"2": map[string]any{"value": html, "isTruncated": true}}
	f.Emails = []map[string]any{e}

	m, err := s.Message(ctx, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if m.HTML != html || m.HTMLParts != nil || !m.HTMLCut || m.Blocks != nil {
		t.Errorf("html = %q %v cut %v blocks %v", m.HTML, m.HTMLParts, m.HTMLCut, m.Blocks)
	}
	if m.Inline["logo@x"] != "3" || len(m.Attachments) != 2 || m.Attachments[0].Name != "doc.pdf" || m.Attachments[0].Ext != "PDF" ||
		m.Attachments[0].Part != "4" || m.Attachments[1].Name == "" {
		t.Errorf("inline %v attachments %+v", m.Inline, m.Attachments)
	}
	if len(m.ListBcc) != 1 || m.ListBcc[0].Email != "dave@example.org" {
		t.Errorf("blind copy = %+v", m.ListBcc)
	}
	if m.Cc != "Carol" || len(m.ListCc) != 1 || m.ReplyTo.Email != "list@example.org" || m.ListID != "news.example.org" ||
		len(m.ReceiptTo) != 1 || m.ReceiptTo[0].Email != "bob@example.org" || !m.Unread || !m.Charge {
		t.Errorf("headers = %+v", m)
	}
	if _, err := s.Message(ctx, "none"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a message that is not there = %v", err)
	}
	// Without HTML, the text is read in blocks.
	e["htmlBody"] = []map[string]any{{"partId": "1", "blobId": "bt", "size": 5, "type": "text/plain"}}
	if m, err = s.Message(ctx, "m1"); err != nil || m.HTML != "" || len(m.Blocks) == 0 || len(m.Paragraphs) == 0 {
		t.Errorf("text = %+v, %v", m, err)
	}
}

func TestTheCoreRefusesWhatItDoesNotKnow(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Emails = []map[string]any{email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z")}
	_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Email/get", map[string]any{"accountId": "A1", "ids": []string{"m1"},
		"properties": []string{"subject", "header:List-Id:asText"}}, "e"))
	if err != nil {
		t.Fatal(err)
	}
	var out struct{}
	err = decode(rs[0], "Email/get", &out)
	var me *MethodError
	if !errors.As(err, &me) || me.Type != "invalidArguments" || !strings.Contains(me.Description, "header:List-Id:asText") {
		t.Fatalf("a property the core does not know = %v", err)
	}
	// Said in the front's own words, with the core's kept inside.
	if !errors.Is(err, ErrMethod) {
		t.Errorf("a failed method is not said as ErrMethod: %v", err)
	}
}

// bulk makes the n messages of one thread, the last unread.
func bulk(thread, mailbox string, n int) []map[string]any {
	var out []map[string]any
	for i := range n {
		at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		kw := []string{"$seen"}
		if i == n-1 {
			kw = nil
		}
		out = append(out, email(fmt.Sprintf("%s-%03d", thread, i), thread, mailbox, at, kw...))
	}
	return out
}

func TestALongThreadIsReadInPiecesOfWhatTheCoreGives(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.MaxGet = 10
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 40, 1)}
	f.Emails = append(bulk("long", "u-inbox", 35), email("alone", "short", "u-inbox", "2026-11-01T00:00:00Z", "$seen"))
	cs, err := s.List(ctx, "2", mail.Filter(""), 0, 25)
	if err != nil {
		t.Fatalf("the page of a folder whose thread has more messages than maxObjectsInGet: %v", err)
	}
	if len(cs) != 2 || cs[0].ID != "long" || cs[0].Count != 35 || !cs[0].Unread || cs[1].Count != 1 {
		t.Errorf("List = %+v", cs)
	}
	th, err := s.Thread(ctx, "long", "2")
	if err != nil {
		t.Fatalf("the conversation of more messages than maxObjectsInGet: %v", err)
	}
	if len(th.Messages) != 35 || th.Messages[34].ID != "long-034" || !th.Messages[34].Charge {
		t.Errorf("thread = %d messages", len(th.Messages))
	}
	// A page asks for no more than the core gives.
	if cs, err = s.List(ctx, "2", mail.Filter(""), 0, 5000); err != nil || len(cs) != 2 {
		t.Errorf("a page longer than maxObjectsInGet = %+v, %v", cs, err)
	}
}

func TestADenseBodyComesCutAndSaidSo(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 3, 3)}
	// « < » is six bytes in the core's JSON: this body is under maxBody and weighs about 3 MB on the wire, twice
	// (text and HTML), and three messages open together.
	dense := strings.Repeat("<", maxBody-10)
	long := strings.Repeat("a", maxBody+1000)
	for i, body := range []string{dense, dense, long} {
		e := email(fmt.Sprintf("m%d", i), "t1", "u-inbox", fmt.Sprintf("2026-12-0%dT10:00:00Z", i+1))
		e["htmlBody"] = []map[string]any{{"partId": "1", "blobId": "b", "size": len(body), "type": "text/html"}}
		e["textBody"] = []map[string]any{{"partId": "2", "blobId": "c", "size": len(body), "type": "text/plain"}}
		e["attachments"] = []map[string]any{}
		e["bodyValues"] = map[string]any{"1": map[string]any{"value": body}, "2": map[string]any{"value": body}}
		f.Emails = append(f.Emails, e)
	}
	th, err := s.Thread(ctx, "t1", "2")
	if err != nil {
		t.Fatalf("a conversation of dense bodies: %v", err)
	}
	if n := len(th.Messages[0].HTML); n != maxBody-10 || th.Messages[0].HTMLCut {
		t.Errorf("a body under the bound: %d bytes, cut %v", n, th.Messages[0].HTMLCut)
	}
	if m := th.Messages[2]; len(m.HTML) != maxBody || !m.HTMLCut {
		t.Errorf("a body over the bound: %d bytes, cut %v", len(m.HTML), m.HTMLCut)
	}
}

func TestTheConversationAsTheFolderSeesIt(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 2, 0), box("u-trash", "Trash", nil, "trash", 2, 2, 2)}
	both := email("m3", "t1", "u-inbox", "2026-12-03T10:00:00Z", "$seen")
	both["mailboxIds"] = map[string]bool{"u-trash": true, "u-inbox": true}
	f.Emails = []map[string]any{
		email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z", "$seen"),
		email("m2", "t1", "u-trash", "2026-12-02T10:00:00Z"), // unread, in the trash
		both,
	}
	cs, err := s.List(ctx, "2", mail.Filter(""), 0, 25)
	if err != nil || len(cs) != 1 {
		t.Fatalf("List = %+v, %v", cs, err)
	}
	// Seen from the inbox: two messages (the one also in the trash stays), none unread: the trash one is not counted.
	if cs[0].Count != 2 || cs[0].Unread {
		t.Errorf("the inbox counts %d, unread %v", cs[0].Count, cs[0].Unread)
	}
	th, err := s.Thread(ctx, "t1", "2")
	if err != nil || len(th.Messages) != cs[0].Count || th.Unread != cs[0].Unread {
		t.Errorf("the conversation and its row disagree: %d messages, unread %v, %v", len(th.Messages), th.Unread, err)
	}
	// A message filed in two folders is in the same one each time.
	for range 20 {
		m, err := s.Message(ctx, "m3")
		if err != nil || m.FolderID != "2" {
			t.Fatalf("folder of a message in the inbox and the trash = %q, %v", m.FolderID, err)
		}
	}
}

func TestAnEndedTokenForgetsItsSession(t *testing.T) {
	s, _, ctx := loggedIn(t)
	if _, err := s.Folders(ctx); err != nil {
		t.Fatal(err)
	}
	if len(s.sess.m) != 1 {
		t.Fatalf("sessions kept: %d", len(s.sess.m))
	}
	s.forget("tok-a")
	if len(s.sess.m) != 0 {
		t.Errorf("the session of the token is still kept")
	}
}

func TestAThreadEntirelyInTheTrashIsShownWhole(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 1, 0), box("u-trash", "Trash", nil, "trash", 2, 2, 2)}
	a := email("m1", "t1", "u-trash", "2026-12-01T10:00:00Z")
	b := email("m2", "t1", "u-trash", "2026-12-02T10:00:00Z", "$seen", "$flagged")
	b["hasAttachment"] = true
	f.Emails = []map[string]any{a, b}
	// The query asks for the trash, so the thread is listed from it; seen from the inbox, all of it is shown, as the thread is.
	flag, err := s.List(ctx, "flag", mail.Filter(""), 0, 25)
	if err != nil || len(flag) != 1 {
		t.Fatalf("flagged = %+v, %v", flag, err)
	}
	if c := flag[0]; c.Count != 2 || !c.Unread || !c.Flagged || !c.HasAtt {
		t.Errorf("a thread whose messages are all out: %+v", c)
	}
	th, err := s.Thread(ctx, "t1", "flag")
	if err != nil || len(th.Messages) != 2 || !th.Unread {
		t.Errorf("thread = %+v, %v", th, err)
	}
}

func TestAttachmentsAndTheOriginalAreDownloaded(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 1, 0)}
	e := email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z")
	e["blobId"] = "raw-m1"
	e["bodyStructure"] = map[string]any{"partId": "", "blobId": "raw-m1", "type": "multipart/mixed", "subParts": []map[string]any{
		{"partId": "1", "blobId": "b-text", "type": "text/plain"},
		{"partId": "2", "blobId": "b-pdf", "type": "application/pdf", "name": "../Facture 2026?.pdf"},
		{"partId": "3", "blobId": "b-eml", "type": "message/rfc822"},
	}}
	f.Emails = []map[string]any{e}
	f.Blobs = map[string]string{"b-pdf": "%PDF-1.4 bytes", "b-eml": "Subject: inner", "raw-m1": "Received: x\r\nSubject: Subject m1\r\n\r\nbody"}
	read := func(b *mail.AttachmentBlob) string {
		defer b.Body.Close()
		var sb strings.Builder
		buf := make([]byte, 64)
		for {
			n, err := b.Body.Read(buf)
			sb.Write(buf[:n])
			if err != nil {
				return sb.String()
			}
		}
	}
	b, err := s.AttachmentBlob(ctx, "m1", "2")
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "../Facture 2026?.pdf" || b.Type != "application/pdf" || read(b) != "%PDF-1.4 bytes" {
		t.Errorf("attachment = %q %q", b.Name, b.Type)
	}
	// The address carries the name escaped: nothing in it can leave its segment.
	last := f.Downloads[len(f.Downloads)-1]
	if !strings.HasPrefix(last, "/jmap/download/A1/b-pdf/..%2FFacture%202026%3F.pdf?type=application%2Fpdf") {
		t.Errorf("address = %s", last)
	}
	// An attached message is named by the front.
	if b, err = s.AttachmentBlob(ctx, "m1", "3"); err != nil || b.Name != "message.eml" || b.Type != "message/rfc822" || read(b) != "Subject: inner" {
		t.Errorf("attached message = %+v, %v", b, err)
	}
	for _, part := range []string{"9", "", "../1", "1"} { // not there, not a part, a part whose blob the core does not hold
		if _, err := s.AttachmentBlob(ctx, "m1", part); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("part %q = %v", part, err)
		}
	}
	if _, err := s.AttachmentBlob(ctx, "none", "2"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a message that is not there = %v", err)
	}
	o, err := s.Original(ctx, "m1")
	if err != nil || o.Name != "message.eml" || o.Type != "message/rfc822" || !strings.HasPrefix(read(o), "Received: x") {
		t.Errorf("original = %+v, %v", o, err)
	}
	if _, err := s.Original(ctx, "none"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("original of a message that is not there = %v", err)
	}
	// A blob the core does not have is not found, not a failure.
	f.Blobs = nil
	if _, err := s.AttachmentBlob(ctx, "m1", "2"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a blob that is gone = %v", err)
	}
}

func TestWaitForChangeReadsTheEventSource(t *testing.T) {
	s, f, ctx := loggedIn(t)
	var st mail.WaitState
	// The first wait takes the state of the account, which the core gives to a client that has none to give back, then waits
	// with it: the ping is a pause, not a change.
	f.Events = "event: ping\ndata: {\"interval\":30}\n\n"
	changed, err := s.WaitForChange(ctx, &st)
	if err != nil || changed || st.Session != "Email:s1,Mailbox:s1,Thread:s1" {
		t.Fatalf("the first wait = %v, %v, session %q", changed, err, st.Session)
	}
	if len(f.Sources) != 2 || f.Sources[0] != "types=Email%2CMailbox%2CThread&closeafter=state&ping=30 | none" ||
		!strings.HasSuffix(f.Sources[1], "| Email:s1,Mailbox:s1,Thread:s1") {
		t.Errorf("queries = %q", f.Sources)
	}
	// A change that came between two waits is told at once, by the id kept.
	f.StateID = "Email:s2,Mailbox:s2,Thread:s2"
	changed, err = s.WaitForChange(ctx, &st)
	if err != nil || !changed || st.Session != "Email:s2,Mailbox:s2,Thread:s2" {
		t.Errorf("a change between two waits = %v, %v, session %q", changed, err, st.Session)
	}
	// Nothing since: a pause, and the id stays.
	if changed, err = s.WaitForChange(ctx, &st); err != nil || changed || st.Session != "Email:s2,Mailbox:s2,Thread:s2" {
		t.Errorf("a ping = %v, %v, session %q", changed, err, st.Session)
	}
	// A stream the core closes without a word is an error, not a pause.
	f.Events = ""
	if _, err = s.WaitForChange(ctx, &st); !errors.Is(err, mail.ErrUnreached) {
		t.Errorf("a stream closed with no event = %v", err)
	}
	// The core holds as many streams as it gives: that tab goes without, and it is not a failure.
	f.SourcesFull = true
	if _, err = s.WaitForChange(ctx, &st); !errors.Is(err, mail.ErrTooManyStreams) || errors.Is(err, ErrMethod) {
		t.Errorf("a 429 = %v", err)
	}
	f.SourcesFull = false
	// The wait ends with the page that asked.
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = s.WaitForChange(done, &st); err == nil {
		t.Error("a wait of a page that left goes on")
	}
}

// A part of a message in iso-8859-15, or in UTF-8 with no declaration in its first kibibyte, comes to the page as the
// core decoded it, and the page has no reason to read it again as it was sent (HTMLParts), which it would do in bytes,
// without the charset.
func TestTheHTMLIsTheCoreDecodedAndNeverReadAgain(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 2, 0)}
	for id, body := range map[string]string{"m1": "<p>Prix : 5 € — déjà</p>", "m2": "<p>" + strings.Repeat("a", 2000) + " é</p>"} {
		e := email(id, "t-"+id, "u-inbox", "2026-12-01T10:00:00Z", "$seen")
		e["htmlBody"] = []map[string]any{{"partId": "1", "blobId": "b-" + id, "size": len(body), "type": "text/html", "charset": "iso-8859-15"}}
		e["textBody"] = e["htmlBody"]
		e["attachments"] = []map[string]any{}
		e["bodyValues"] = map[string]any{"1": map[string]any{"value": body}}
		f.Emails = append(f.Emails, e)
		m, err := s.Message(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if m.HTML != body || m.HTMLParts != nil {
			t.Errorf("%s : html %q, parts %v", id, m.HTML, m.HTMLParts)
		}
	}
	if len(f.Downloads) != 0 {
		t.Errorf("a blob was read to read a message: %v", f.Downloads)
	}
}

// The calendar's page also asks for the events of the calendar, when the core offers them; the mail's page asks for the mail alone.
func TestWaitForChangeAsksForTheCalendarOnItsPage(t *testing.T) {
	for _, c := range []struct {
		agenda, calendars bool
		types             string
	}{{false, true, "Email%2CMailbox%2CThread"}, {true, true, "Email%2CMailbox%2CThread%2CCalendarEvent%2CCalendar"}, {true, false, "Email%2CMailbox%2CThread"}} {
		s, f, ctx := loggedIn(t)
		if c.calendars {
			withCalendars(f)
		}
		f.Events = "event: ping\ndata: {\"interval\":30}\n\n"
		st := mail.WaitState{Agenda: c.agenda}
		if _, err := s.WaitForChange(ctx, &st); err != nil {
			t.Fatal(err)
		}
		if len(f.Sources) == 0 || !strings.HasPrefix(f.Sources[0], "types="+c.types+"&") {
			t.Errorf("%+v: %q", c, f.Sources)
		}
	}
}

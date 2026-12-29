// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// parts reads the body of a draft the fake kept as the JSON it was given: the type of a part, its sub-parts.
func partOf(v any) map[string]any { return v.(map[string]any) }

func subs(p map[string]any) []map[string]any {
	var out []map[string]any
	for _, s := range p["subParts"].([]any) {
		out = append(out, s.(map[string]any))
	}
	return out
}

// A file is sent to the core as it comes, and the form attaches it by an identifier that carries the name; the message keeps it
// as a part of its own, the blob the core gave, with the name.
func TestAFileUploadedIsAttachedByItsBlob(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	id, err := s.Upload(mail.WithMessageFile(ctx), "Budget 2027.pdf", "application/pdf", strings.NewReader("%PDF-data"))
	if err != nil {
		t.Fatal(err)
	}
	if u := f.Uploads["up-1"]; u.Type != "application/pdf" || u.Data != "%PDF-data" {
		t.Fatalf("what the core kept = %+v", u)
	}
	if b, n, ok := readUploadID(id); !ok || b != "up-1" || n != "Budget 2027.pdf" {
		t.Fatalf("id %q reads %q %q %v", id, b, n, ok)
	}
	draft, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", HTML: "<p>y</p>", Text: "y", Attachments: []string{id}})
	if err != nil {
		t.Fatal(err)
	}
	bs := partOf(f.email(draft)["bodyStructure"])
	p := subs(bs)
	if bs["type"] != "multipart/mixed" || len(p) != 2 || partOf(p[0])["type"] != "multipart/alternative" {
		t.Fatalf("bodyStructure = %v", bs)
	}
	if p[1]["blobId"] != "up-1" || p[1]["name"] != "Budget 2027.pdf" || p[1]["disposition"] != "attachment" {
		t.Errorf("the file part = %v", p[1])
	}
}

// What the core says of an upload it does not take, in the front's words.
func TestAnUploadTheCoreRefusesIsSaidInWords(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
		typ    string
		want   error
	}{
		{"over the size", http.StatusRequestEntityTooLarge, "urn:ietf:params:jmap:error:limit", mail.ErrTooLarge},
		{"over what an account keeps waiting, alone", http.StatusRequestEntityTooLarge, "https://eyona.com/ns/jmap/errors/overQuota", mail.ErrTooLarge},
		{"unavailable", http.StatusServiceUnavailable, "about:blank", errUploadBusy},
		{"too many at once", http.StatusTooManyRequests, "urn:ietf:params:jmap:error:limit", errUploadBusy},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f, ctx := loggedIn(t)
			f.UploadStatus, f.UploadType = c.status, c.typ
			if _, err := s.Upload(mail.WithMessageFile(ctx), "a.txt", "text/plain", strings.NewReader("x")); !errors.Is(err, c.want) {
				t.Errorf("Upload = %v, want %v", err, c.want)
			}
		})
	}
	s, f, ctx := loggedIn(t)
	f.MaxUpload = 10
	if _, err := s.Upload(mail.WithMessageFile(ctx), "big.bin", "", strings.NewReader(strings.Repeat("x", 11))); !errors.Is(err, mail.ErrTooLarge) {
		t.Errorf("a file over maxSizeUpload: %v", err)
	}
	if _, err := s.Upload(mail.WithMessageFile(ctx), "ok.bin", "", strings.NewReader("1234567890")); err != nil {
		t.Errorf("a file at the limit: %v", err)
	}
	if f.Uploads["up-1"].Type != "application/octet-stream" {
		t.Errorf("a file without a type is %q", f.Uploads["up-1"].Type)
	}
}

// Body images are called by cid: in the HTML, and live with it in a multipart/related (RFC 2387); a plain text message has no
// HTML to call them, they go as files.
func TestBodyImagesLiveWithTheHTMLInARelated(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	img, _ := s.Upload(mail.WithMessageFile(ctx), "logo.png", "image/png", strings.NewReader("PNG"))
	draft, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", HTML: `<img src="cid:logo1">`, Text: "x",
		Images: []mail.InlineUpload{{Upload: img, CID: "logo1"}}})
	if err != nil {
		t.Fatal(err)
	}
	bs := partOf(f.email(draft)["bodyStructure"])
	alt := subs(bs)
	if bs["type"] != "multipart/alternative" || len(alt) != 2 || alt[1]["type"] != "multipart/related" {
		t.Fatalf("bodyStructure = %v", bs)
	}
	rel := subs(alt[1])
	if rel[0]["type"] != "text/html" || rel[1]["cid"] != "logo1" || rel[1]["disposition"] != "inline" || rel[1]["blobId"] != "up-1" {
		t.Errorf("related = %v", rel)
	}
	plain, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "x", Plain: true, Images: []mail.InlineUpload{{Upload: img, CID: "logo1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if bs := partOf(f.email(plain)["bodyStructure"]); bs["type"] != "multipart/mixed" || subs(bs)[1]["disposition"] != "attachment" {
		t.Errorf("plain text with an image = %v", bs)
	}
}

func attachWorld(f *fakeCore) {
	draftWorld(f)
	src := email("m7", "t7", "u-inbox", "2026-12-07T10:00:00Z", "$seen")
	src["subject"] = "Quarterly: report/final?"
	src["blobId"] = "blob-m7"
	src["bodyStructure"] = map[string]any{"type": "multipart/mixed", "subParts": []any{
		map[string]any{"partId": "1", "type": "text/plain", "blobId": "b-text"},
		map[string]any{"partId": "2", "type": "application/pdf", "name": "report.pdf", "blobId": "b-pdf", "disposition": "attachment"},
		map[string]any{"partId": "3", "type": "image/png", "name": "chart.png", "blobId": "b-png", "cid": "chart", "disposition": "inline"}}}
	f.Emails = append(f.Emails, src)
}

// The files of a message are attached again by their blob, whole messages as message/rfc822 named by their subject, and a
// part whose number changed (a draft written anew) is found by its name.
func TestFilesOfAMessageAreAttachedAgain(t *testing.T) {
	s, f, ctx := loggedIn(t)
	attachWorld(f)
	draft, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "Fwd", Text: "x", Plain: true,
		Reuses: []mail.Reuse{{Msg: "m7", Part: "2", Name: "report.pdf"}, {Msg: "m7", Part: "9", Name: "chart.png"}}, Messages: []string{"m7"}})
	if err != nil {
		t.Fatal(err)
	}
	p := subs(partOf(f.email(draft)["bodyStructure"]))[1:]
	if len(p) != 3 || p[0]["blobId"] != "b-pdf" || p[0]["name"] != "report.pdf" || p[1]["blobId"] != "b-png" {
		t.Fatalf("parts = %v", p)
	}
	if p[2]["blobId"] != "blob-m7" || p[2]["type"] != "message/rfc822" || p[2]["name"] != "Quarterly report final.eml" {
		t.Errorf("the whole message = %v", p[2])
	}
	// A body image of the message forwarded keeps its cid, in the related.
	d2, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "Fwd", Text: "x", HTML: `<img src="cid:chart">`,
		Inline: []mail.InlineReuse{{Reuse: mail.Reuse{Msg: "m7", Part: "3", Name: "chart.png"}, CID: "chart"}}})
	if err != nil {
		t.Fatal(err)
	}
	rel := subs(subs(partOf(f.email(d2)["bodyStructure"]))[1])
	if rel[1]["blobId"] != "b-png" || rel[1]["cid"] != "chart" {
		t.Errorf("related = %v", rel)
	}
}

// What cannot be attached again is said, and nothing is written: a part or a message that is gone, a message of a shared mailbox,
// an identifier that is not an upload's, too many files.
func TestFilesThatCannotBeAttachedAreSaidAndNothingIsWritten(t *testing.T) {
	s, f, ctx := loggedIn(t)
	attachWorld(f)
	f.Shared = map[string]*fakeShare{"S1": {Name: "team@example.org", Mailboxes: []map[string]any{{"id": "sb", "isSubscribed": true}}}}
	many := make([]string, maxFileParts+1)
	for i := range many {
		many[i] = uploadID("up-1", "f")
	}
	for _, c := range []struct {
		name string
		r    *mail.Compose
		want error
	}{
		{"a part that is gone", &mail.Compose{Reuses: []mail.Reuse{{Msg: "m7", Part: "8", Name: "none.pdf"}}}, errFileGone},
		{"a message that is gone", &mail.Compose{Messages: []string{"m99"}}, errFileGone},
		{"a message of a shared mailbox", &mail.Compose{Messages: []string{"S1:m1"}}, errSharedFile},
		{"an identifier that is not an upload", &mail.Compose{Attachments: []string{"not an id"}}, errFileGone},
		{"too many files", &mail.Compose{Attachments: many}, errTooManyFiles},
		{"a cid that is not one", &mail.Compose{Images: []mail.InlineUpload{{Upload: uploadID("up-1", "a"), CID: "a b"}}}, errFileGone},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := len(f.Emails)
			c.r.To, c.r.Subject, c.r.Text, c.r.Plain = bob(), "x", "y", true
			if _, err := s.Save(ctx, c.r); !errors.Is(err, c.want) {
				t.Errorf("Save = %v, want %v", err, c.want)
			}
			if len(f.Emails) != n {
				t.Error("a draft was written")
			}
		})
	}
}

// What the core refuses of a blob: one it does not have, and more octets than a message takes.
func TestTheCoreRefusesABlobItDoesNotHaveAndTooMuch(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	if _, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, Attachments: []string{uploadID("up-404", "x.txt")}}); !errors.Is(err, errFileGone) {
		t.Errorf("a blob the core does not have: %v", err)
	}
	f.MaxUpload = 100
	f.Uploads = map[string]fakeUpload{"up-1": {Data: strings.Repeat("x", 60)}, "up-2": {Data: strings.Repeat("x", 60)}}
	if _, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true,
		Attachments: []string{uploadID("up-1", "a"), uploadID("up-2", "b")}}); !errors.Is(err, mail.ErrTooLarge) {
		t.Errorf("more octets than a message takes: %v", err)
	}
}

// A message with files is sent as it is saved: the same parts, in the sent folder.
func TestAMessageWithFilesIsSent(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	id, _ := s.Upload(mail.WithMessageFile(ctx), "a.txt", "text/plain", strings.NewReader("hello"))
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, Attachments: []string{id}}); err != nil {
		t.Fatal(err)
	}
	sent := f.Submissions[0]["emailId"].(string)
	same(t, "the message", f.where(sent), map[string]string{sent: "u-sent $mdnsent,$seen"})
	if p := subs(partOf(f.email(sent)["bodyStructure"])); len(p) != 2 || p[1]["blobId"] != "up-1" {
		t.Errorf("parts = %v", p)
	}
	// A blob that is gone refuses the whole sending: nothing was written, nothing was sent.
	n := len(f.Emails)
	if err := s.Send(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, Attachments: []string{uploadID("up-9", "b")}}); !errors.Is(err, errFileGone) ||
		len(f.Emails) != n || len(f.Submissions) != 1 {
		t.Errorf("a file that is gone: %v, %d emails, %d submissions", err, len(f.Emails), len(f.Submissions))
	}
}

// The body goes to the core in the forms that stand for a structure (textBody, htmlBody, attachments: RFC 8621, 4.6), so that the
// core builds the multipart/related with the type parameter RFC 2387 (3.1) asks for, which a structure given by the client cannot carry.
func TestTheBodyIsGivenInTheFormsThatStandForAStructure(t *testing.T) {
	s, f, ctx := loggedIn(t)
	draftWorld(f)
	img, _ := s.Upload(mail.WithMessageFile(ctx), "logo.png", "image/png", strings.NewReader("PNG"))
	pdf, _ := s.Upload(mail.WithMessageFile(ctx), "a.pdf", "application/pdf", strings.NewReader("PDF"))
	if _, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", HTML: `<img src="cid:l">`, Text: "x", Attachments: []string{pdf},
		Images: []mail.InlineUpload{{Upload: img, CID: "l"}}}); err != nil {
		t.Fatal(err)
	}
	var creation map[string]any
	for _, r := range f.Seen {
		calls, _ := r.Body["methodCalls"].([]any)
		for _, c := range calls {
			if c.([]any)[0] == "Email/set" {
				if cr, ok := mapOf(c.([]any)[1])["create"].(map[string]any); ok {
					creation = mapOf(cr["d"])
				}
			}
		}
	}
	if _, has := creation["bodyStructure"]; has || creation["textBody"] == nil || creation["htmlBody"] == nil {
		t.Fatalf("the creation = %s", func() string { b, _ := json.Marshal(creation); return string(b) }())
	}
	files := creation["attachments"].([]any)
	if len(files) != 2 || mapOf(files[1])["name"] != "logo.png" || mapOf(files[1])["cid"] != "l" || mapOf(files[1])["disposition"] != "inline" ||
		mapOf(files[0])["cid"] != nil || mapOf(files[0])["disposition"] != "attachment" {
		t.Errorf("attachments = %v", files)
	}
}

// Only the files of a message are uploaded: the photo of a contact, the files of the space, the images of a signature are not offered,
// and nothing is sent to the core for them.
func TestAnUploadThatIsNotForAMessageIsNotOfferedBeforeAnyCall(t *testing.T) {
	s, f, ctx := loggedIn(t)
	n := len(f.Seen)
	if _, err := s.Upload(ctx, "photo.jpg", "image/jpeg", strings.NewReader("x")); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("Upload = %v", err)
	}
	for _, r := range f.Seen[n:] {
		if strings.HasPrefix(r.Path, "/jmap/upload/") {
			t.Error("the file went to the core")
		}
	}
	if len(f.Uploads) != 0 {
		t.Error("the core keeps a blob")
	}
}

// A name the core would refuse is not given to it: no line end or NUL, at most 255 octets (cut on a character, the extension kept).
func TestNamesAreOnesTheCoreTakes(t *testing.T) {
	long := strings.Repeat("é", 200) + ".pdf" // 404 octets
	for in, want := range map[string]string{
		"a\r\nb.txt":   "ab.txt",
		"nul\x00.txt":  "nul.txt",
		" spaced.txt ": "spaced.txt",
	} {
		if got := fileName(in); got != want {
			t.Errorf("fileName(%q) = %q, want %q", in, got, want)
		}
	}
	got := fileName(long)
	if len(got) > maxNameBytes || !strings.HasSuffix(got, ".pdf") || strings.ContainsRune(got, '\uFFFD') || !strings.HasPrefix(got, "é") {
		t.Errorf("fileName(long) = %d octets %q", len(got), got)
	}
	cjk := emlName(strings.Repeat("日本語", 80))
	if len(cjk) > maxNameBytes || !strings.HasSuffix(cjk, ".eml") {
		t.Errorf("emlName = %d octets", len(cjk))
	}
	if emlName("") != "message.eml" || emlName("a\nb") != "a b.eml" {
		t.Errorf("emlName: %q %q", emlName(""), emlName("a\nb"))
	}
}

// A part found by its number that has no name is not the file asked for by name: it is looked for by its name, and when there is
// none, it is gone.
func TestAPartWithoutANameIsNotTheOneAskedForByName(t *testing.T) {
	s, f, ctx := loggedIn(t)
	attachWorld(f)
	// Part 1 of m7 is the text, without a name: the form asks for report.pdf by that number.
	draft, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, Reuses: []mail.Reuse{{Msg: "m7", Part: "1", Name: "report.pdf"}}})
	if err != nil {
		t.Fatal(err)
	}
	if p := subs(partOf(f.email(draft)["bodyStructure"])); p[1]["blobId"] != "b-pdf" {
		t.Errorf("the file found = %v", p[1])
	}
}

// The bound of the files is counted before anything is read: a form of thousands of files makes no call.
func TestTheBoundOfFilesIsCountedBeforeAnyRead(t *testing.T) {
	s, f, ctx := loggedIn(t)
	attachWorld(f)
	reuses := make([]mail.Reuse, maxFileParts+1)
	for i := range reuses {
		reuses[i] = mail.Reuse{Msg: "m7", Part: "2", Name: "report.pdf"}
	}
	gets := f.Called["Email/get"]
	if _, err := s.Save(ctx, &mail.Compose{To: bob(), Subject: "x", Text: "y", Plain: true, Reuses: reuses}); !errors.Is(err, errTooManyFiles) {
		t.Errorf("Save = %v", err)
	}
	if f.Called["Email/get"] != gets {
		t.Error("messages were read before the bound was counted")
	}
}

// A file the core dropped between the upload and the reading (it drops the oldest unused ones when a new one does not fit) is said to
// be gone, never read as an empty file or taken for an answer the core got wrong: the person is told to send it again.
func TestAFileTheCoreDroppedBeforeItIsReadIsSaidToBeGone(t *testing.T) {
	s, f, ctx := withICal(t)
	f.DropAtParse = true
	ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:a\r\nDTSTART:20270101T100000Z\r\nSUMMARY:x\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	if _, err := s.ImportCalendar(ctx, mail.PrimaryCalendar, []byte(ics)); !errors.Is(err, errImportGone) {
		t.Errorf("a calendar file: %v", err)
	}
	s, f, ctx = withVCard(t)
	f.DropAtParse = true
	if _, err := s.ImportVCards(ctx, mail.AddressBookContacts, vcfs(0, 3)); !errors.Is(err, errImportGone) {
		t.Errorf("a vCard file: %v", err)
	}
}

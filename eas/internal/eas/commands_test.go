// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	zmail "github.com/fluid-ng/modules/front/internal/mail"
)

func mailboxSearch(word, folder, rangeSpec string) *wbxml.Element {
	p := wbxml.PageSearch
	and := []wbxml.Node{e(p, "FreeText", word)}
	if folder != "" {
		and = append(and, e(wbxml.PageAirSync, "CollectionId", folder))
	}
	return wbxml.E(p, "Search", wbxml.E(p, "Store", e(p, "Name", "Mailbox"), wbxml.E(p, "Query", wbxml.E(p, "And", and...)),
		wbxml.E(p, "Options", e(p, "Range", rangeSpec))))
}

func TestMailboxSearch(t *testing.T) {
	a, src, _ := bench(t)
	for i := range 3 {
		src.Add("2", "Claire", "claire@example.org", "Planning "+strconv.Itoa(i), "texte")
	}
	src.Add("2", "Julien", "julien@example.org", "Autre chose", "texte")
	a.folderSync()
	r := a.command("Search", mailboxSearch("planning", "2", "0-1"))
	equal(t, "status", text(r, "Status"), "1")
	res := r.FindAll("Result")
	if len(res) != 2 {
		t.Fatalf("%d results", len(res))
	}
	equal(t, "range", text(r, "Range"), "0-1")
	equal(t, "total: at least one more", text(r, "Total"), "3")
	equal(t, "folder", text(res[0], "CollectionId"), "2")
	id := text(res[0], "LongId")

	p := wbxml.PageItemOperations
	f := a.command("ItemOperations", wbxml.E(p, "ItemOperations", wbxml.E(p, "Fetch", e(p, "Store", "Mailbox"), e(wbxml.PageSearch, "LongId", id))))
	equal(t, "read back by LongId", text(f, "LongId"), id)
	if text(f, "Subject") == "" {
		t.Fatal("read back without a subject")
	}

	r = a.command("Search", mailboxSearch("rien", "", "0-9"))
	equal(t, "none", text(r, "Total"), "0")
}

func TestMailboxQuery(t *testing.T) {
	p := wbxml.PageSearch
	q := wbxml.E(p, "Query", wbxml.E(p, "And", e(p, "FreeText", `facture "2026" ; urgent`), e(wbxml.PageAirSync, "CollectionId", "2"),
		wbxml.E(p, "GreaterThan", wbxml.E(wbxml.PageEmail, "DateReceived"), e(p, "Value", "2026-01-02T03:04:05.000Z"))))
	equal(t, "query", mailboxQuery(q), `"facture" "\"2026\"" "urgent" (inid:"2") after:1767323045000`)
	if mailboxQuery(wbxml.E(p, "Query")) != "" {
		t.Fatal("an empty query stays empty")
	}
}

func TestRefusedSearch(t *testing.T) {
	a, _, _ := bench(t)
	r := a.command("Search", mailboxSearch("ERROR", "", "0-9"))
	equal(t, "status", text(r.Find("Store"), "Status"), "2")
	p := wbxml.PageSearch
	r = a.command("Search", wbxml.E(p, "Search", wbxml.E(p, "Store", e(p, "Name", "DocumentLibrary"))))
	equal(t, "unknown store", text(r.Find("Store"), "Status"), "2")
}

func TestDirectorySearch(t *testing.T) {
	a, _, _ := bench(t)
	p := wbxml.PageSearch
	r := a.command("Search", wbxml.E(p, "Search", wbxml.E(p, "Store", e(p, "Name", "GAL"), e(p, "Query", "claire"),
		wbxml.E(p, "Options", e(p, "Range", "0-0")))))
	if n := len(r.FindAll("Result")); n != 1 {
		t.Fatalf("%d results", n)
	}
	equal(t, "address", text(r, "EmailAddress"), "claire@example.org")
	equal(t, "total", text(r, "Total"), "2")
}

func TestResolveRecipients(t *testing.T) {
	a, _, _ := bench(t)
	p := wbxml.PageResolveRecipients
	r := a.command("ResolveRecipients", wbxml.E(p, "ResolveRecipients", e(p, "To", "claire@example.org"), e(p, "To", "Claire"), e(p, "To", "inconnu")))
	rs := r.FindAll("Response")
	if len(rs) != 3 {
		t.Fatalf("%d responses", len(rs))
	}
	equal(t, "exact", text(rs[0], "Status"), "1")
	equal(t, "exact, only one", text(rs[0], "RecipientCount"), "1")
	equal(t, "ambiguous", text(rs[1], "Status"), "2")
	equal(t, "ambiguous, two", text(rs[1], "RecipientCount"), "2")
	equal(t, "unknown", text(rs[2], "Status"), "4")
}

func TestOutOfOffice(t *testing.T) {
	a, src, _ := bench(t)
	p := wbxml.PageSettings
	r := a.command("Settings", wbxml.E(p, "Settings", wbxml.E(p, "Oof", wbxml.E(p, "Get", e(p, "BodyType", "Text")))))
	equal(t, "disabled", text(r, "OofState"), "0")

	a.command("Settings", wbxml.E(p, "Settings", wbxml.E(p, "Oof", wbxml.E(p, "Set", e(p, "OofState", "2"),
		e(p, "StartTime", "2026-12-01T08:00:00.000Z"), e(p, "EndTime", "2026-12-20T18:00:00.000Z"),
		wbxml.E(p, "OofMessage", wbxml.E(p, "AppliesToInternal"), e(p, "Enabled", "1"), e(p, "ReplyMessage", "Absent"), e(p, "BodyType", "Text"))))))
	got, _ := src.OutOfOffice(context.Background())
	if !got.Active || got.Message != "Absent" || got.From.Month() != time.December || got.To.Day() != 20 {
		t.Fatalf("%+v", got)
	}
	r = a.command("Settings", wbxml.E(p, "Settings", wbxml.E(p, "Oof", wbxml.E(p, "Get"))))
	equal(t, "scheduled", text(r, "OofState"), "2")
	equal(t, "message", text(r, "ReplyMessage"), "Absent")

	// A state change without a message keeps the text.
	a.command("Settings", wbxml.E(p, "Settings", wbxml.E(p, "Oof", wbxml.E(p, "Set", e(p, "OofState", "0")))))
	got, _ = src.OutOfOffice(context.Background())
	if got.Active || got.Message != "Absent" || !got.From.IsZero() {
		t.Fatalf("%+v", got)
	}
}

func TestFolders(t *testing.T) {
	a, _, _ := bench(t)
	a.folderSync()
	p := wbxml.PageFolderHierarchy
	key := a.keys["hierarchy"]
	r := a.command("FolderCreate", wbxml.E(p, "FolderCreate", e(p, "SyncKey", key), e(p, "ParentId", "257"), e(p, "DisplayName", "Neuf"), e(p, "Type", "12")))
	equal(t, "creation", text(r, "Status"), "1")
	id, key := text(r, "ServerId"), text(r, "SyncKey")
	a.keys["hierarchy"] = key
	if s := a.folderSync(); text(s, "Count") != "0" {
		t.Fatalf("the folder comes back to the device: %s", text(s, "Count"))
	}

	r = a.command("FolderCreate", wbxml.E(p, "FolderCreate", e(p, "SyncKey", key), e(p, "ParentId", "0"), e(p, "DisplayName", "Neuf"), e(p, "Type", "12")))
	equal(t, "already exists", text(r, "Status"), "2")
	r = a.command("FolderCreate", wbxml.E(p, "FolderCreate", e(p, "SyncKey", "1234"), e(p, "ParentId", "0"), e(p, "DisplayName", "X"), e(p, "Type", "12")))
	equal(t, "stale key", text(r, "Status"), "9")
	r = a.command("FolderCreate", wbxml.E(p, "FolderCreate", e(p, "SyncKey", key), e(p, "ParentId", "999"), e(p, "DisplayName", "X"), e(p, "Type", "12")))
	equal(t, "unknown parent", text(r, "Status"), "5")
	r = a.command("FolderCreate", wbxml.E(p, "FolderCreate", e(p, "SyncKey", key), e(p, "ParentId", "0"), e(p, "DisplayName", "Agenda"), e(p, "Type", "14")))
	equal(t, "other type", text(r, "Status"), "10")

	r = a.command("FolderUpdate", wbxml.E(p, "FolderUpdate", e(p, "SyncKey", key), e(p, "ServerId", id), e(p, "ParentId", "257"), e(p, "DisplayName", "Renommé")))
	equal(t, "rename", text(r, "Status"), "1")
	key = text(r, "SyncKey")
	a.keys["hierarchy"] = key
	if s := a.folderSync(); text(s, "Count") != "0" {
		t.Fatal("the rename comes back to the device")
	}
	r = a.command("FolderUpdate", wbxml.E(p, "FolderUpdate", e(p, "SyncKey", key), e(p, "ServerId", "2"), e(p, "ParentId", "0"), e(p, "DisplayName", "X")))
	equal(t, "system folder", text(r, "Status"), "2")

	r = a.command("FolderDelete", wbxml.E(p, "FolderDelete", e(p, "SyncKey", key), e(p, "ServerId", "2")))
	equal(t, "system folder deletion", text(r, "Status"), "3")
	r = a.command("FolderDelete", wbxml.E(p, "FolderDelete", e(p, "SyncKey", key), e(p, "ServerId", id)))
	equal(t, "deletion", text(r, "Status"), "1")
	a.keys["hierarchy"] = text(r, "SyncKey")
	if s := a.folderSync(); text(s, "Count") != "0" {
		t.Fatal("the trashed folder comes back to the device")
	}
	r = a.command("FolderDelete", wbxml.E(p, "FolderDelete", e(p, "SyncKey", a.keys["hierarchy"]), e(p, "ServerId", id)))
	equal(t, "already deleted", text(r, "Status"), "4")
}

func TestFolderSyncReportsFolderCreatedElsewhere(t *testing.T) {
	a, src, _ := bench(t)
	a.folderSync()
	id, err := src.CreateFolder(context.Background(), "Ailleurs", "0")
	if err != nil {
		t.Fatal(err)
	}
	r := a.folderSync()
	equal(t, "add", text(r.Find("Add"), "ServerId"), id)
	src.TrashFolder(context.Background(), id)
	r = a.folderSync()
	equal(t, "removal", text(r.Find("Delete"), "ServerId"), id)
}

const clientMessage = "From: moi@example.org\r\nTo: claire@example.org\r\nSubject: Re: Planning\r\n" +
	"Content-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: 8bit\r\nMIME-Version: 1.0\r\n\r\nMa r\xe9ponse\r\n"

func smart(cmd, source string, extra ...wbxml.Node) *wbxml.Element {
	p := wbxml.PageComposeMail
	n := []wbxml.Node{e(p, "ClientId", cmd+source), wbxml.E(p, "SaveInSentItems"),
		wbxml.E(p, "Source", e(p, "FolderId", "2"), e(p, "ItemId", source)), wbxml.E(p, "Mime", wbxml.Opaque(clientMessage))}
	return wbxml.E(p, cmd, append(n, extra...)...)
}

func mimeParts(t *testing.T, raw []byte) (*mail.Message, []*multipart.Part, [][]byte) {
	t.Helper()
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	ty, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || ty != "multipart/mixed" {
		t.Fatalf("type %q: %v", ty, err)
	}
	r := multipart.NewReader(m.Body, params["boundary"])
	var ps []*multipart.Part
	var cs [][]byte
	for {
		p, err := r.NextRawPart()
		if err == io.EOF {
			return m, ps, cs
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p)
		ps, cs = append(ps, p), append(cs, b)
	}
}

func TestSmartReply(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Planning", "Texte d'origine, avec é")
	a.command("SmartReply", smart("SmartReply", id))
	if len(src.Sent) != 1 {
		t.Fatal("nothing sent")
	}
	equal(t, "origin", src.Last.Origin, id)
	equal(t, "type", src.Last.ReplyType, "r")
	m, ps, cs := mimeParts(t, src.Sent[0])
	if m.Header.Get("Subject") != "Re: Planning" || m.Header.Get("To") != "claire@example.org" {
		t.Fatalf("headers: %v", m.Header)
	}
	if len(ps) != 2 {
		t.Fatalf("%d parts", len(ps))
	}
	if !bytes.Equal(cs[0], []byte("Ma r\xe9ponse\r\n")) && !bytes.Equal(cs[0], []byte("Ma r\xe9ponse")) {
		t.Fatalf("client message altered: %q", cs[0])
	}
	if ps[0].Header.Get("Content-Type") != "text/plain; charset=iso-8859-1" {
		t.Fatalf("client type: %v", ps[0].Header)
	}
	if !strings.Contains(string(cs[1]), "> Texte d'origine") {
		t.Fatalf("quotation: %q", cs[1])
	}
}

func TestSmartForward(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Planning", "Texte d'origine")
	a.command("SmartForward", smart("SmartForward", id))
	equal(t, "type", src.Last.ReplyType, "w")
	_, ps, cs := mimeParts(t, src.Sent[0])
	if ps[1].Header.Get("Content-Type") != "message/rfc822" || !strings.Contains(string(cs[1]), "Subject: Planning") {
		t.Fatalf("forward: %v %q", ps[1].Header, cs[1])
	}
}

func TestSmartReplyReplaceMime(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Planning", "Texte")
	a.command("SmartReply", smart("SmartReply", id, wbxml.E(wbxml.PageComposeMail, "ReplaceMime")))
	if string(src.Sent[0]) != clientMessage {
		t.Fatalf("the client asked for its message to go out as it is: %q", src.Sent[0])
	}
	equal(t, "origin noted all the same", src.Last.Origin, id)
}

func TestSmartReplyOriginalGone(t *testing.T) {
	a, src, _ := bench(t)
	r := a.command("SmartReply", smart("SmartReply", "9999"))
	equal(t, "status", text(r, "Status"), "150")
	if len(src.Sent) != 0 {
		t.Fatal("sent without the original")
	}
}

func TestFoldedHeaders(t *testing.T) {
	l, c, err := headers([]byte("Subject: un\r\n  deux\r\nTo: a@b\r\n\r\ncorps"))
	if err != nil || len(l) != 2 || !strings.Contains(l[0], "deux") || string(c) != "corps" {
		t.Fatalf("%q %q %v", l, c, err)
	}
	if _, _, err := headers([]byte("Subject: sans corps")); err == nil {
		t.Fatal("error expected")
	}
}

func TestMessageWithoutBodyIsNotSent(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Planning", "Texte")
	p := wbxml.PageComposeMail
	r := a.command("SmartReply", wbxml.E(p, "SmartReply", e(p, "ClientId", "x"), wbxml.E(p, "Source", e(p, "ItemId", id)),
		wbxml.E(p, "Mime", wbxml.Opaque("Subject: sans corps"))))
	if len(src.Sent) != 0 {
		t.Fatal("invalid message sent")
	}
	equal(t, "status", text(r, "Status"), "103")
}

func TestThreadAndInlineImages(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Planning", "Texte")
	src.mu.Lock()
	src.msgs[id].m.ConvID = "1234"
	src.msgs[id].m.Inline = map[string]string{"logo@x": "3"}
	src.mu.Unlock()
	a.folderSync()
	a.sync("2")
	r := a.sync("2")
	if el := r.Find("ConversationId"); el == nil || len(contentOf(el)) != 16 {
		t.Fatalf("ConversationId: %+v", el)
	}
	att := r.Find("Attachment")
	equal(t, "cid", text(att, "ContentId"), "logo@x")
	equal(t, "inline", text(att, "IsInline"), "1")
	equal(t, "reference", text(att, "FileReference"), id+"/3")
}

// sessionSource notes the sessions presented to WaitForChange.
type sessionSource struct {
	*Memory
	mu   sync.Mutex
	seen []string
}

func (s *sessionSource) WaitForChange(ctx context.Context, st *zmail.WaitState) (bool, error) {
	s.mu.Lock()
	s.seen = append(s.seen, st.Session)
	s.mu.Unlock()
	if st.Session == "" {
		st.Session = "s1"
		return false, nil
	}
	return s.Memory.WaitForChange(ctx, st)
}

func TestPingKeepsItsSession(t *testing.T) {
	a, _, srv := bench(t)
	src := &sessionSource{Memory: NewMemory()}
	srv.src = src
	a.folderSync()
	a.sync("2")
	p := wbxml.PagePing
	req := wbxml.E(p, "Ping", e(p, "HeartbeatInterval", "1"), wbxml.E(p, "Folders", wbxml.E(p, "Folder", e(p, "Id", "2"))))
	a.command("Ping", req)
	a.command("Ping", req)
	src.mu.Lock()
	defer src.mu.Unlock()
	opened := 0
	for _, v := range src.seen {
		if v == "" {
			opened++
		}
	}
	equal(t, "sessions opened", opened, 1)
}

func TestFolderFiledInTrash(t *testing.T) {
	got := foldersEAS([]zmail.Folder{{ID: "300", Name: "Vieux", Icon: "folder", Trash: true}})
	if len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

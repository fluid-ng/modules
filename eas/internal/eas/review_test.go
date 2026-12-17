// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	zmail "github.com/fluid-ng/modules/front/internal/mail"
)

// faultySource makes some calls of an in-memory source fail.
type faultySource struct {
	*Memory
	reads      atomic.Int32
	failFrom   int32 // Message fails from this call on; 0: never
	err        error
	unreadable string // this message is refused by the server
	changes    map[string]error
}

func (p *faultySource) Message(ctx context.Context, id string) (*zmail.Message, error) {
	if id == p.unreadable {
		return nil, fmt.Errorf("%w: no blob", ErrMessage)
	}
	if n := p.reads.Add(1); p.failFrom > 0 && n >= p.failFrom {
		return nil, p.err
	}
	return p.Memory.Message(ctx, id)
}

func (p *faultySource) Changes(ctx context.Context, folder, token string, since time.Time) (*Delta, error) {
	if err := p.changes[folder]; err != nil {
		return nil, err
	}
	return p.Memory.Changes(ctx, folder, token, since)
}

func faultBench(t *testing.T) (*phone, *faultySource) {
	a, src, srv := bench(t)
	p := &faultySource{Memory: src, changes: map[string]error{}}
	srv.src = p
	return a, p
}

func ids(r *wbxml.Element) map[string]bool {
	m := map[string]bool{}
	for _, id := range allIDs(r, "Add") {
		m[id] = true
	}
	return m
}

// A Sync that fails in the middle of a window must lose nothing: the device replays its key.
func TestInterruptedSyncLosesNothing(t *testing.T) {
	for name, failure := range map[string]error{"failure": errors.New("zimbra unreachable"), "cutoff": context.Canceled} {
		t.Run(name, func(t *testing.T) {
			a, p := faultBench(t)
			for i := range 5 {
				p.Add("2", "Claire", "claire@example.org", fmt.Sprint("Message ", i), "texte")
			}
			a.folderSync()
			a.sync("2")
			p.failFrom, p.err = 3, failure
			res, _ := a.http("Sync", syncCollection("2", a.keys["2"]))
			equal(t, "HTTP", res.StatusCode, 500)
			p.failFrom = 0
			r := a.command("Sync", syncCollection("2", a.keys["2"]))
			if n := len(ids(r)); n != 5 {
				t.Fatalf("%d messages out of 5 after resuming", n)
			}
		})
	}
}

func TestUnreadableMessageDoesNotBlockFolder(t *testing.T) {
	a, p := faultBench(t)
	var list []string
	for i := range 3 {
		list = append(list, p.Add("2", "Claire", "claire@example.org", fmt.Sprint("Message ", i), "texte"))
	}
	a.folderSync()
	a.sync("2")
	p.unreadable = list[1]
	r := a.sync("2")
	if v := ids(r); len(v) != 2 || v[list[1]] {
		t.Fatalf("adds: %v", v)
	}
}

const trickyHTML = `<html><head><title>Titre</title><style>p{color:red}</style></head><body><p>Bonjour &amp; merci</p><script>alert(1)</script><div>Ligne<br>deux</div></body></html>`

func TestTextOfHTMLMessage(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "")
	src.SetHTML(id, trickyHTML)
	a.folderSync()
	a.sync("2", bodyPreference("1"))
	r := a.sync("2", bodyPreference("1"))
	if r == nil {
		t.Fatal("empty response")
	}
	src.mu.Lock()
	src.msgs[id].m.Subject = "Objet"
	src.mu.Unlock()
	a.keys["2"] = ""
	p := wbxml.PageAirSync
	b := wbxml.PageAirSyncBase
	opts := wbxml.E(p, "Options", wbxml.E(b, "BodyPreference", e(b, "Type", "1")))
	a.sync("2", opts)
	r = a.sync("2", opts)
	d := text(r.Find("Body"), "Data")
	for _, want := range []string{"Bonjour & merci", "Ligne\r\ndeux"} {
		if !strings.Contains(d, want) {
			t.Fatalf("text: %q", d)
		}
	}
	for _, unwanted := range []string{"alert", "color:red", "<", "Titre"} {
		if strings.Contains(d, unwanted) {
			t.Fatalf("%q in %q", unwanted, d)
		}
	}
	a.command("SmartReply", smart("SmartReply", id))
	if !strings.Contains(string(src.Sent[0]), "Bonjour") {
		t.Fatalf("empty quotation: %q", src.Sent[0])
	}
}

func twoCollections(keyA, keyB string) *wbxml.Element {
	p := wbxml.PageAirSync
	return wbxml.E(p, "Sync", wbxml.E(p, "Collections",
		wbxml.E(p, "Collection", e(p, "SyncKey", keyA), e(p, "CollectionId", "2")),
		wbxml.E(p, "Collection", e(p, "SyncKey", keyB), e(p, "CollectionId", "257"))))
}

func TestFolderGone(t *testing.T) {
	a, p := faultBench(t)
	id := p.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	a.sync("257")
	p.changes["257"] = zmail.ErrNotFound
	r := a.command("Sync", twoCollections(a.keys["2"], a.keys["257"]))
	cs := r.FindAll("Collection")
	if len(cs) != 2 {
		t.Fatalf("%d collections", len(cs))
	}
	equal(t, "inbox served", allIDs(cs[0], "Add"), []string{id})
	equal(t, "folder gone", text(cs[1], "Status"), "12")

	q := wbxml.PagePing
	r = a.command("Ping", wbxml.E(q, "Ping", e(q, "HeartbeatInterval", "1"), wbxml.E(q, "Folders",
		wbxml.E(q, "Folder", e(q, "Id", "2")), wbxml.E(q, "Folder", e(q, "Id", "257")))))
	equal(t, "Ping", text(r, "Status"), "7")
}

func TestExpiredToken(t *testing.T) {
	a, p := faultBench(t)
	p.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	a.sync("2")
	p.changes["2"] = ErrResync
	q := wbxml.PagePing
	r := a.command("Ping", wbxml.E(q, "Ping", e(q, "HeartbeatInterval", "1"), wbxml.E(q, "Folders", wbxml.E(q, "Folder", e(q, "Id", "2")))))
	equal(t, "Ping", text(r, "Status"), "2")
	r = a.command("Sync", syncCollection("2", a.keys["2"]))
	equal(t, "Sync", text(r, "Status"), "3")
	equal(t, "key", text(r, "SyncKey"), "0")
}

func TestPingReportsNewFolder(t *testing.T) {
	a, src, _ := bench(t)
	a.folderSync()
	a.sync("2")
	q := wbxml.PagePing
	req := wbxml.E(q, "Ping", e(q, "HeartbeatInterval", "20"), wbxml.E(q, "Folders", wbxml.E(q, "Folder", e(q, "Id", "2"))))
	done := make(chan *wbxml.Element, 1)
	go func() { done <- a.command("Ping", req) }()
	time.Sleep(200 * time.Millisecond)
	if _, err := src.CreateFolder(context.Background(), "Ailleurs", "0"); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		equal(t, "status", text(r, "Status"), "7")
	case <-time.After(5 * time.Second):
		t.Fatal("Ping did not wake up")
	}
}

func TestBoundedResponse(t *testing.T) {
	a, src, srv := bench(t)
	srv.MaxResponseSize = 1 << 20
	big := strings.Repeat("x", 400<<10)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	src.AddAttachment(id, "gros.bin", []byte(big))
	a.folderSync()

	p, b := wbxml.PageItemOperations, wbxml.PageAirSyncBase
	var fetch []wbxml.Node
	for range 6 {
		fetch = append(fetch, wbxml.E(p, "Fetch", e(p, "Store", "Mailbox"), e(b, "FileReference", id+"/2")))
	}
	r := a.command("ItemOperations", wbxml.E(p, "ItemOperations", fetch...))
	var served, refused int
	for _, f := range r.FindAll("Fetch") {
		switch text(f, "Status") {
		case "1":
			served++
		case "11":
			refused++
		}
	}
	if served == 0 || served > 2 || served+refused != 6 {
		t.Fatalf("served=%d refused=%d", served, refused)
	}

	a2, src2, srv2 := bench(t)
	srv2.MaxResponseSize = 1 << 20
	for i := range 5 {
		src2.Add("2", "Claire", "claire@example.org", fmt.Sprint("Message ", i), big)
	}
	a2.folderSync()
	a2.sync("2")
	r = a2.sync("2")
	n := len(allIDs(r, "Add"))
	if n == 0 || n > 3 || r.Find("MoreAvailable") == nil {
		t.Fatalf("%d adds, more=%v", n, r.Find("MoreAvailable") != nil)
	}
}

func TestSearchWithoutMIMEAndBounded(t *testing.T) {
	a, src, _ := bench(t)
	src.Add("2", "Claire", "claire@example.org", "planning", strings.Repeat("y", 30000))
	a.folderSync()
	p, b := wbxml.PageSearch, wbxml.PageAirSyncBase
	q := wbxml.E(p, "Search", wbxml.E(p, "Store", e(p, "Name", "Mailbox"), wbxml.E(p, "Query", wbxml.E(p, "And", e(p, "FreeText", "planning"))),
		wbxml.E(p, "Options", wbxml.E(b, "BodyPreference", e(b, "Type", "4")))))
	r := a.command("Search", q)
	body := r.Find("Body")
	if text(body, "Type") == "4" {
		t.Fatal("MIME in a search")
	}
	if len(text(body, "Data")) > searchBodySize {
		t.Fatalf("body of %d bytes", len(text(body, "Data")))
	}
}

func TestRefusalsBounded(t *testing.T) {
	_, _, srv := bench(t)
	for i := range maxRefusals + 50 {
		var key [32]byte
		key[0], key[1], key[2] = byte(i), byte(i>>8), byte(i>>16)
		srv.noteRefusal(key)
	}
	if n := len(srv.refusals); n > maxRefusals {
		t.Fatalf("%d entries", n)
	}
}

func TestMoveSurvivesReplay(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	a.sync("2")
	a.sync("257")
	oldKey := a.keys["257"]
	src.Add("257", "Sarah", "sarah@example.org", "Autre", "texte")
	a.sync("257") // response lost
	p := wbxml.PageMove
	a.command("MoveItems", wbxml.E(p, "MoveItems", wbxml.E(p, "Move", e(p, "SrcMsgId", id), e(p, "SrcFldId", "2"), e(p, "DstFldId", "257"))))
	r := a.command("Sync", syncCollection("257", oldKey))
	if ids(r)[id] {
		t.Fatal("the moved message comes back as an add")
	}
}

func TestDeleteRemovesFromQueue(t *testing.T) {
	a, src, _ := bench(t)
	var list []string
	for i := range 3 {
		list = append(list, src.Add("2", "Claire", "claire@example.org", fmt.Sprint("Message ", i), "texte"))
	}
	a.folderSync()
	a.sync("2")
	p := wbxml.PageAirSync
	a.sync("2", e(p, "WindowSize", "1")) // the newest; two stay queued
	r := a.sync("2", wbxml.E(p, "Commands", wbxml.E(p, "Delete", e(p, "ServerId", list[0]))))
	if r == nil {
		t.Fatal("response expected")
	}
	r = a.sync("2")
	if ids(r)[list[0]] {
		t.Fatal("the deleted message comes back")
	}
}

func TestAttachmentTooLarge(t *testing.T) {
	a, src, srv := bench(t)
	srv.MaxResponseSize = 1 << 10
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	src.AddAttachment(id, "gros.bin", bytes.Repeat([]byte("z"), 4<<10))
	a.folderSync()
	p, b := wbxml.PageItemOperations, wbxml.PageAirSyncBase
	r := a.command("ItemOperations", wbxml.E(p, "ItemOperations", wbxml.E(p, "Fetch", e(p, "Store", "Mailbox"), e(b, "FileReference", id+"/2"))))
	equal(t, "status", text(r.Find("Fetch"), "Status"), "11")
}

func TestMixedLineEndings(t *testing.T) {
	l, c, err := headers([]byte("Subject: a\nContent-Type: text/plain\n\ncorps\r\n\r\nsuite"))
	if err != nil || len(l) != 2 || !strings.HasPrefix(string(c), "corps") {
		t.Fatalf("%q %q %v", l, c, err)
	}
}

func TestOofWithoutMessageKeepsText(t *testing.T) {
	a, src, _ := bench(t)
	if err := src.SetOutOfOffice(context.Background(), zmail.Absence{Message: "Absent"}); err != nil {
		t.Fatal(err)
	}
	p := wbxml.PageSettings
	a.command("Settings", wbxml.E(p, "Settings", wbxml.E(p, "Oof", wbxml.E(p, "Set", e(p, "OofState", "1"),
		wbxml.E(p, "OofMessage", wbxml.E(p, "AppliesToInternal"), e(p, "Enabled", "1"))))))
	got, _ := src.OutOfOffice(context.Background())
	if !got.Active || got.Message != "Absent" {
		t.Fatalf("%+v", got)
	}
}

func TestCreateOnNewDevice(t *testing.T) {
	a, _, _ := bench(t)
	p := wbxml.PageFolderHierarchy
	r := a.command("FolderCreate", wbxml.E(p, "FolderCreate", e(p, "SyncKey", "0"), e(p, "ParentId", "0"), e(p, "DisplayName", "X"), e(p, "Type", "12")))
	equal(t, "status", text(r, "Status"), "9")
}

func TestInlineImageAnnouncesItsSize(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	src.mu.Lock()
	src.msgs[id].m.Inline = map[string]string{"logo@x": "3"}
	src.mu.Unlock()
	a.folderSync()
	a.sync("2")
	if att := a.sync("2").Find("Attachment"); att.Find("EstimatedDataSize") == nil {
		t.Fatal("no EstimatedDataSize")
	}
}

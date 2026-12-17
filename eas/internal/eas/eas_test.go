// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// phone plays the part of a real device.
type phone struct {
	t     *testing.T
	url   string
	reg   *wbxml.Registry
	keys  map[string]string
	login string // the name the device signs in with; empty is the account's own name
}

func bench(t *testing.T) (*phone, *Memory, *Server) {
	t.Helper()
	src := NewMemory()
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.MinHeartbeat = 1
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &phone{t: t, url: ts.URL + Path, reg: wbxml.DefaultRegistry(), keys: map[string]string{}}, src, srv
}

func (a *phone) http(cmd string, root *wbxml.Element) (*http.Response, []byte) {
	a.t.Helper()
	var body []byte
	if root != nil {
		var err error
		if body, err = wbxml.Marshal(&wbxml.Document{Root: root}, a.reg); err != nil {
			a.t.Fatal(err)
		}
	}
	req, _ := http.NewRequest(http.MethodPost, a.url+"?Cmd="+cmd+"&User=camille&DeviceId=TEL1&DeviceType=iPhone", bytes.NewReader(body))
	login := a.login
	if login == "" {
		login = "camille@example.org"
	}
	req.SetBasicAuth(login, "secret")
	req.Header.Set("MS-ASProtocolVersion", "14.1")
	req.Header.Set("Content-Type", typeWBXML)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func (a *phone) command(cmd string, root *wbxml.Element) *wbxml.Element {
	a.t.Helper()
	res, b := a.http(cmd, root)
	if res.StatusCode != http.StatusOK {
		a.t.Fatalf("%s: HTTP %d", cmd, res.StatusCode)
	}
	if len(b) == 0 {
		return nil
	}
	d, err := wbxml.Unmarshal(b, a.reg)
	if err != nil {
		a.t.Fatalf("%s: unreadable response: %v", cmd, err)
	}
	return d.Root
}

func (a *phone) folderSync() *wbxml.Element {
	a.t.Helper()
	p := wbxml.PageFolderHierarchy
	key := a.keys["hierarchy"]
	if key == "" {
		key = "0"
	}
	r := a.command("FolderSync", wbxml.E(p, "FolderSync", e(p, "SyncKey", key)))
	a.keys["hierarchy"] = text(r, "SyncKey")
	return r
}

func syncCollection(id, key string, extra ...wbxml.Node) *wbxml.Element {
	p := wbxml.PageAirSync
	return wbxml.E(p, "Sync", wbxml.E(p, "Collections", wbxml.E(p, "Collection",
		append([]wbxml.Node{e(p, "SyncKey", key), e(p, "CollectionId", id)}, extra...)...)))
}

func (a *phone) sync(id string, extra ...wbxml.Node) *wbxml.Element {
	a.t.Helper()
	key := a.keys[id]
	if key == "" {
		key = "0"
	}
	r := a.command("Sync", syncCollection(id, key, extra...))
	if r != nil {
		a.keys[id] = text(r, "SyncKey")
	}
	return r
}

func allIDs(root *wbxml.Element, name string) []string {
	var out []string
	for _, el := range root.FindAll(name) {
		out = append(out, text(el, "ServerId"))
	}
	return out
}

func equal(t *testing.T, label string, a, b any) {
	t.Helper()
	if !strings.EqualFold(strings.TrimSpace(toString(a)), strings.TrimSpace(toString(b))) {
		t.Fatalf("%s: %v, want %v", label, a, b)
	}
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case []string:
		return strings.Join(x, ",")
	}
	return ""
}

func TestAuthentication(t *testing.T) {
	a, _, _ := bench(t)
	res, err := http.Post(a.url+"?Cmd=Ping&DeviceId=X", typeWBXML, nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	equal(t, "HTTP", res.StatusCode, 401)
	if !strings.HasPrefix(res.Header.Get("WWW-Authenticate"), "Basic") {
		t.Fatal("no WWW-Authenticate")
	}
}

type refusingSource struct {
	*Memory
	attempts int
}

func (s *refusingSource) Login(context.Context, string, string) (string, error) {
	s.attempts++
	return "", mail.ErrCredentials
}

func TestWrongPasswordDoesNotInsist(t *testing.T) {
	src := &refusingSource{Memory: NewMemory()}
	store, err := NewStateStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewServer(src, store, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer ts.Close()
	for range 5 {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+Path+"?Cmd=Ping&DeviceId=X", nil)
		req.SetBasicAuth("camille@example.org", "perime")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		equal(t, "HTTP", res.StatusCode, 401)
	}
	equal(t, "attempts at the source", src.attempts, 1)
}

func TestOptions(t *testing.T) {
	a, _, _ := bench(t)
	req, _ := http.NewRequest(http.MethodOptions, a.url, nil)
	req.SetBasicAuth("camille@example.org", "secret")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	equal(t, "versions", res.Header.Get("MS-ASProtocolVersions"), versions)
	if !strings.Contains(res.Header.Get("MS-ASProtocolCommands"), "Sync") {
		t.Fatal("no commands")
	}
}

func TestProvisionWithoutPolicy(t *testing.T) {
	a, _, _ := bench(t)
	p := wbxml.PageProvision
	r := a.command("Provision", wbxml.E(p, "Provision", wbxml.E(p, "Policies", wbxml.E(p, "Policy", e(p, "PolicyType", "MS-EAS-Provisioning-WBXML")))))
	equal(t, "Policy status", text(r.Find("Policy"), "Status"), "2")
}

func TestFolderSync(t *testing.T) {
	a, _, _ := bench(t)
	r := a.folderSync()
	equal(t, "status", text(r, "Status"), "1")
	if n := len(r.FindAll("Add")); n != 6 {
		t.Fatalf("%d folders, want 6 (no tag, no Flagged)", n)
	}
	for _, add := range r.FindAll("Add") {
		if text(add, "ServerId") == "258" {
			equal(t, "parent", text(add, "ParentId"), "257")
		}
		if text(add, "ServerId") == "2" {
			equal(t, "type", text(add, "Type"), "2")
		}
	}
	key := a.keys["hierarchy"]
	r = a.folderSync()
	equal(t, "no change, same key", text(r, "SyncKey"), key)
	equal(t, "count", text(r, "Count"), "0")

	p := wbxml.PageFolderHierarchy
	r = a.command("FolderSync", wbxml.E(p, "FolderSync", e(p, "SyncKey", "999")))
	equal(t, "unknown key", text(r, "Status"), "9")
}

func TestInitialSyncByWindows(t *testing.T) {
	a, src, _ := bench(t)
	for i := range 5 {
		src.Add("2", "Claire", "claire@example.org", "Message "+strconv.Itoa(i), "bonjour")
	}
	a.folderSync()
	p := wbxml.PageAirSync
	r := a.sync("2")
	equal(t, "key 0 → 1", a.keys["2"], "1")
	if r.Find("Commands") != nil {
		t.Fatal("no content on the first Sync")
	}

	r = a.sync("2", e(p, "WindowSize", "2"))
	if n := len(allIDs(r, "Add")); n != 2 {
		t.Fatalf("%d adds, want 2", n)
	}
	equal(t, "newest first", allIDs(r, "Add")[0], "105")
	if r.Find("MoreAvailable") == nil {
		t.Fatal("no MoreAvailable")
	}
	r = a.sync("2", e(p, "WindowSize", "10"))
	if n := len(allIDs(r, "Add")); n != 3 {
		t.Fatalf("%d adds, want 3", n)
	}
	if r.Find("MoreAvailable") != nil {
		t.Fatal("unexpected MoreAvailable")
	}
	if r = a.sync("2"); r != nil {
		t.Fatal("empty response expected when nothing changed")
	}
}

func TestServerDelta(t *testing.T) {
	a, src, _ := bench(t)
	older := src.Add("2", "Claire", "claire@example.org", "Ancien", "texte")
	other := src.Add("2", "Julien", "julien@example.org", "Autre", "texte")
	a.folderSync()
	a.sync("2")
	a.sync("2")

	fresh := src.Add("2", "Sarah", "sarah@example.org", "Nouveau", "texte")
	src.MarkOnServer(older, true)
	src.DeleteOnServer(other)

	r := a.sync("2")
	equal(t, "add", allIDs(r, "Add"), []string{fresh})
	equal(t, "change", allIDs(r, "Change"), []string{older})
	equal(t, "deletion", allIDs(r, "Delete"), []string{other})
	for _, c := range r.FindAll("Change") {
		equal(t, "read", text(c, "Read"), "1")
		if c.Find("Subject") != nil {
			t.Fatal("a Change carries only the state")
		}
	}
}

func TestClientChangeDoesNotComeBack(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	a.sync("2")

	p := wbxml.PageAirSync
	r := a.sync("2", wbxml.E(p, "Commands", wbxml.E(p, "Change", e(p, "ServerId", id), wbxml.E(p, "ApplicationData",
		e(wbxml.PageEmail, "Read", "1"), wbxml.E(wbxml.PageEmail, "Flag", e(wbxml.PageEmail, "FlagStatus", "2"))))))
	equal(t, "Change status", text(r.Find("Responses"), "Status"), "1")
	m := src.State(id)
	if m.Unread || !m.Flagged {
		t.Fatalf("state not applied: %+v", m)
	}
	if r = a.sync("2"); r != nil {
		t.Fatalf("the change comes back to the device: %v", allIDs(r, "Change"))
	}
}

func TestDeleteByClient(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	a.sync("2")
	p := wbxml.PageAirSync
	a.sync("2", wbxml.E(p, "Commands", wbxml.E(p, "Delete", e(p, "ServerId", id))))
	equal(t, "folder", src.State(id).FolderID, "3")
	if r := a.sync("2"); r != nil {
		t.Fatal("the deletion comes back to the device")
	}
}

// A device that lost a response replays the old key: it must receive the same content.
func TestLostResponse(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	oldKey := a.keys["2"]
	if r := a.sync("2"); len(allIDs(r, "Add")) != 1 {
		t.Fatal("add expected")
	}
	r := a.command("Sync", syncCollection("2", oldKey))
	equal(t, "add sent again", allIDs(r, "Add"), []string{id})
	equal(t, "key", text(r, "SyncKey"), "2")
}

func TestUnknownKey(t *testing.T) {
	a, src, _ := bench(t)
	src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	r := a.command("Sync", syncCollection("2", "42"))
	equal(t, "status", text(r, "Status"), "3")
	equal(t, "key", text(r, "SyncKey"), "0")
}

func TestUnknownFolder(t *testing.T) {
	a, _, _ := bench(t)
	a.folderSync()
	r := a.command("Sync", syncCollection("9999", "0"))
	equal(t, "status", text(r, "Status"), "12")
}

func bodyPreference(typ string) wbxml.Node {
	b := wbxml.PageAirSyncBase
	return wbxml.E(wbxml.PageAirSync, "Options", wbxml.E(b, "BodyPreference", e(b, "Type", typ), e(b, "TruncationSize", "10")),
		e(wbxml.PageAirSync, "MIMESupport", "2"))
}

func TestBody(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "Un texte bien plus long que dix octets, avec des accents éééé.")
	src.SetHTML(id, "<p>Du HTML</p>")
	a.folderSync()
	a.sync("2", bodyPreference("2"))
	r := a.sync("2", bodyPreference("2"))
	equal(t, "type", text(r.Find("Body"), "Type"), "2")
	equal(t, "truncated", text(r.Find("Body"), "Truncated"), "1")
	equal(t, "native", text(r, "NativeBodyType"), "2")

	a.keys["2"] = ""
	a.sync("2", bodyPreference("1"))
	r = a.sync("2", bodyPreference("1"))
	equal(t, "text", text(r.Find("Body"), "Type"), "1")
	if d := text(r.Find("Body"), "Data"); len(d) > 10 {
		t.Fatalf("body not truncated: %q", d)
	}

	a.keys["2"] = ""
	a.sync("2", bodyPreference("4"))
	r = a.sync("2", bodyPreference("4"))
	if d := mimeData(t, r.Find("Body")); len(d) > 10 {
		t.Fatalf("MIME not truncated: %q", d)
	}
}

func TestAttachment(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	src.AddAttachment(id, "note.txt", []byte("contenu de la pièce"))
	a.folderSync()
	a.sync("2")
	r := a.sync("2")
	ref := text(r.Find("Attachment"), "FileReference")
	equal(t, "reference", ref, id+"/2")

	p, b := wbxml.PageItemOperations, wbxml.PageAirSyncBase
	r = a.command("ItemOperations", wbxml.E(p, "ItemOperations", wbxml.E(p, "Fetch", e(p, "Store", "Mailbox"), e(b, "FileReference", ref))))
	equal(t, "status", text(r.Find("Fetch"), "Status"), "1")
	d, _ := base64.StdEncoding.DecodeString(text(r, "Data"))
	equal(t, "content", string(d), "contenu de la pièce")

	r = a.command("ItemOperations", wbxml.E(p, "ItemOperations", wbxml.E(p, "Fetch", e(p, "Store", "Mailbox"), e(b, "FileReference", ref),
		wbxml.E(p, "Options", e(p, "Range", "0-6")))))
	d, _ = base64.StdEncoding.DecodeString(text(r, "Data"))
	equal(t, "range", string(d), "contenu")
	equal(t, "total", text(r, "Total"), len("contenu de la pièce"))
}

func TestFetchMessage(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte entier")
	a.folderSync()
	p := wbxml.PageItemOperations
	r := a.command("ItemOperations", wbxml.E(p, "ItemOperations", wbxml.E(p, "Fetch", e(p, "Store", "Mailbox"),
		e(wbxml.PageAirSync, "CollectionId", "2"), e(wbxml.PageAirSync, "ServerId", id))))
	equal(t, "subject", text(r, "Subject"), "Objet")
	equal(t, "body", text(r.Find("Body"), "Data"), "texte entier")
}

func TestFetchMIMEWithoutMIMESupport(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	p, b := wbxml.PageItemOperations, wbxml.PageAirSyncBase
	r := a.command("ItemOperations", wbxml.E(p, "ItemOperations", wbxml.E(p, "Fetch", e(p, "Store", "Mailbox"),
		e(wbxml.PageAirSync, "CollectionId", "2"), e(wbxml.PageAirSync, "ServerId", id),
		wbxml.E(p, "Options", wbxml.E(b, "BodyPreference", e(b, "Type", "4"))))))
	equal(t, "type", text(r.Find("Body"), "Type"), "4")
}

// A client sends its options only on the second Sync (SOGo examples): this is not a change.
func TestFilterAnnouncedOnSecondSync(t *testing.T) {
	a, src, _ := bench(t)
	src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	p := wbxml.PageAirSync
	r := a.sync("2", wbxml.E(p, "Options", e(p, "FilterType", "5")))
	equal(t, "status", text(r, "Status"), "1")
	if len(allIDs(r, "Add")) != 1 {
		t.Fatal("the message must arrive with this Sync")
	}
}

func TestFilterChangeAfterSend(t *testing.T) {
	a, src, _ := bench(t)
	src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	p := wbxml.PageAirSync
	a.sync("2", wbxml.E(p, "Options", e(p, "FilterType", "5")))
	r := a.sync("2", wbxml.E(p, "Options", e(p, "FilterType", "3")))
	equal(t, "status", text(r, "Status"), "3")
}

func TestPing(t *testing.T) {
	a, src, _ := bench(t)
	src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	a.sync("2")
	p := wbxml.PagePing
	req := wbxml.E(p, "Ping", e(p, "HeartbeatInterval", "30"), wbxml.E(p, "Folders", wbxml.E(p, "Folder", e(p, "Id", "2"), e(p, "Class", "Email"))))

	done := make(chan *wbxml.Element, 1)
	start := time.Now()
	go func() { done <- a.command("Ping", req) }()
	time.Sleep(200 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("the Ping did not wait")
	default:
	}
	src.Add("2", "Sarah", "sarah@example.org", "Nouveau", "texte")
	select {
	case r := <-done:
		equal(t, "status", text(r, "Status"), "2")
		equal(t, "folder", text(r.Find("Folders"), "Folder"), "2")
	case <-time.After(5 * time.Second):
		t.Fatal("the Ping did not wake up")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("wake-up too slow: %s", d)
	}

	r := a.command("Ping", wbxml.E(p, "Ping", e(p, "HeartbeatInterval", "99999"), wbxml.E(p, "Folders", wbxml.E(p, "Folder", e(p, "Id", "2")))))
	equal(t, "heartbeat too long", text(r, "Status"), "5")
	equal(t, "limit", text(r, "HeartbeatInterval"), "3540")

	a.sync("2")
	start = time.Now()
	r = a.command("Ping", wbxml.E(p, "Ping", e(p, "HeartbeatInterval", "1"), wbxml.E(p, "Folders", wbxml.E(p, "Folder", e(p, "Id", "2")))))
	equal(t, "nothing new", text(r, "Status"), "1")
	if d := time.Since(start); d < 900*time.Millisecond {
		t.Fatalf("heartbeat not honoured: %s", d)
	}

	r = a.command("Ping", nil)
	equal(t, "empty Ping: takes the list back", text(r, "Status"), "1")
}

func TestPingHeartbeatTooShort(t *testing.T) {
	a, _, srv := bench(t)
	srv.MinHeartbeat = 60
	a.folderSync()
	p := wbxml.PagePing
	r := a.command("Ping", wbxml.E(p, "Ping", e(p, "HeartbeatInterval", "2"), wbxml.E(p, "Folders", wbxml.E(p, "Folder", e(p, "Id", "2")))))
	equal(t, "status", text(r, "Status"), "5")
	equal(t, "limit", text(r, "HeartbeatInterval"), "60")
}

func TestEmptyPingWithoutList(t *testing.T) {
	a, _, _ := bench(t)
	a.folderSync()
	equal(t, "status", text(a.command("Ping", nil), "Status"), "3")
}

func TestPingUnknownFolder(t *testing.T) {
	a, _, _ := bench(t)
	a.folderSync()
	p := wbxml.PagePing
	r := a.command("Ping", wbxml.E(p, "Ping", e(p, "HeartbeatInterval", "30"), wbxml.E(p, "Folders", wbxml.E(p, "Folder", e(p, "Id", "9999")))))
	equal(t, "status", text(r, "Status"), "7")
}

func TestSend(t *testing.T) {
	a, src, _ := bench(t)
	p := wbxml.PageComposeMail
	mime := []byte("From: moi@example.org\r\nTo: toi@example.org\r\nSubject: =?utf-8?Q?essai?=\r\n\r\ncorps \xe9\r\n")
	req := wbxml.E(p, "SendMail", e(p, "ClientId", "abc"), wbxml.E(p, "SaveInSentItems"), wbxml.E(p, "Mime", wbxml.Opaque(mime)))
	if r := a.command("SendMail", req); r != nil {
		t.Fatalf("empty response expected: %+v", r)
	}
	a.command("SendMail", req) // replayed
	if n := len(src.Sent); n != 1 {
		t.Fatalf("%d sends", n)
	}
	if !bytes.Equal(src.Sent[0], mime) {
		t.Fatalf("message altered: %q", src.Sent[0])
	}
}

func TestEmptySend(t *testing.T) {
	a, _, _ := bench(t)
	p := wbxml.PageComposeMail
	r := a.command("SendMail", wbxml.E(p, "SendMail", e(p, "ClientId", "x")))
	equal(t, "status", text(r, "Status"), "103")
}

func TestMove(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	a.folderSync()
	a.sync("2")
	a.sync("2")
	a.sync("257")
	a.sync("257")
	p := wbxml.PageMove
	r := a.command("MoveItems", wbxml.E(p, "MoveItems", wbxml.E(p, "Move", e(p, "SrcMsgId", id), e(p, "SrcFldId", "2"), e(p, "DstFldId", "257"))))
	equal(t, "status", text(r, "Status"), "3")
	equal(t, "new identifier", text(r, "DstMsgId"), id)
	equal(t, "folder", src.State(id).FolderID, "257")
	if r := a.sync("2"); r != nil && len(allIDs(r, "Delete")) > 0 {
		t.Fatal("the source folder sends a deletion back")
	}
	if r := a.sync("257"); r != nil && len(allIDs(r, "Add")) > 0 {
		t.Fatal("the target folder sends a duplicate add back")
	}
}

func TestSettings(t *testing.T) {
	a, _, _ := bench(t)
	p := wbxml.PageSettings
	r := a.command("Settings", wbxml.E(p, "Settings", wbxml.E(p, "DeviceInformation", wbxml.E(p, "Set", e(p, "Model", "iPhone"))),
		wbxml.E(p, "UserInformation", wbxml.E(p, "Get"))))
	equal(t, "address", text(r, "PrimarySmtpAddress"), "camille@example.org")
}

func TestUnknownCommand(t *testing.T) {
	a, _, _ := bench(t)
	res, _ := a.http("GetAttachment", nil)
	equal(t, "HTTP", res.StatusCode, 501)
}

func TestStateSurvivesRestart(t *testing.T) {
	src := NewMemory()
	id := src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	open := func() *phone {
		store, err := NewStateStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(NewServer(src, store, logger))
		t.Cleanup(ts.Close)
		return &phone{t: t, url: ts.URL + Path, reg: wbxml.DefaultRegistry(), keys: map[string]string{}}
	}
	a := open()
	a.folderSync()
	a.sync("2")
	a.sync("2")
	b := open()
	b.keys = a.keys
	if r := b.sync("2"); r != nil {
		t.Fatalf("message sent again after restart: %v", allIDs(r, "Add"))
	}
	src.MarkOnServer(id, true)
	equal(t, "delta after restart", allIDs(b.sync("2"), "Change"), []string{id})
}

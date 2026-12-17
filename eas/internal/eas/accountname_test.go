// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
)

// The console names an account by the account's own name, in lower case. A device may sign in with
// an alias of it, with the same name in another case, or with a Windows domain in front. Whatever the
// device typed, its registry line, its pending wipe and its sync state belong to the account's name:
// otherwise the console lists no device, and a wipe it asks for never reaches the phone.

// accountName is the name of Memory's mailbox (Memory.AccountAddress), whatever name opened it.
const accountName = "camille@example.org"

var otherSignIns = map[string]string{
	"alias":          "c.martin@example.org",
	"other case":     "Camille@Example.ORG",
	"domain + alias": `EXAMPLE\C.Martin@example.org`,
}

// consoleList is the device list the console reads for the account.
func consoleList(t *testing.T, srv *Server) []string {
	t.Helper()
	w := httptest.NewRecorder()
	srv.ServeAdmin(w, adminReq("GET", accountName, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("console list: HTTP %d", w.Code)
	}
	var out struct {
		Appareils []struct {
			Appareil string `json:"appareil"`
			Type     string `json:"type"`
		} `json:"appareils"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range out.Appareils {
		ids = append(ids, d.Appareil+"/"+d.Type)
	}
	return ids
}

func TestDeviceListedUnderTheAccountName(t *testing.T) {
	for name, login := range otherSignIns {
		t.Run(name, func(t *testing.T) {
			a, _, srv := bench(t)
			srv.SetRights(&fakeRights{allow: true})
			a.login = login
			a.folderSync()
			if got := consoleList(t, srv); len(got) != 1 || got[0] != "TEL1/iPhone" {
				t.Fatalf("console lists %v, want [TEL1/iPhone]", got)
			}
		})
	}
}

func TestWipeReachesADeviceSignedInByAnotherName(t *testing.T) {
	h := wbxml.PageFolderHierarchy
	p := wbxml.PageProvision
	for name, login := range otherSignIns {
		t.Run(name, func(t *testing.T) {
			a, _, srv := bench(t)
			srv.SetRights(&fakeRights{allow: true})
			if err := srv.store.SetDomainSetting("example.org", DomainSetting{AllowWipe: true}); err != nil {
				t.Fatal(err)
			}
			a.login = login
			folderSync := func() int {
				res, _ := a.http("FolderSync", wbxml.E(h, "FolderSync", e(h, "SyncKey", "0")))
				return res.StatusCode
			}
			if st := folderSync(); st != http.StatusOK {
				t.Fatalf("before any wipe: HTTP %d", st)
			}

			// The console asks for the wipe under the account's name.
			w := httptest.NewRecorder()
			srv.ServeAdmin(w, adminReq("POST", accountName, `{"appareil":"TEL1","type":"complet"}`))
			if w.Code != http.StatusNoContent {
				t.Fatalf("console wipe: HTTP %d %s", w.Code, w.Body.String())
			}

			// The device, still signing in by its own name, is sent to Provision, which carries the wipe.
			if st := folderSync(); st != statusProvisionRequired {
				t.Fatalf("with a wipe queued: HTTP %d, want 449", st)
			}
			prov := a.command("Provision", wbxml.E(p, "Provision",
				wbxml.E(p, "Policies", wbxml.E(p, "Policy", e(p, "PolicyType", "MS-EAS-Provisioning-WBXML")))))
			if prov.Find("RemoteWipe") == nil {
				t.Fatal("Provision did not carry RemoteWipe")
			}

			// Its acknowledgement clears the wipe the console asked for.
			a.command("Provision", wbxml.E(p, "Provision", wbxml.E(p, "RemoteWipe", e(p, "Status", "1"))))
			if k, err := srv.store.WipePending(accountName, "TEL1"); err != nil || k != "" {
				t.Fatalf("after the ack: wipe %q, %v", k, err)
			}
			if st := folderSync(); st != http.StatusOK {
				t.Fatalf("after the ack: HTTP %d", st)
			}
		})
	}
}

func TestStateUnderTheAccountName(t *testing.T) {
	for name, login := range otherSignIns {
		t.Run(name, func(t *testing.T) {
			a, _, srv := bench(t)
			a.login = login
			a.folderSync()
			key := a.keys["hierarchy"]
			st, err := srv.store.Read(accountName, "TEL1")
			if err != nil {
				t.Fatal(err)
			}
			if st.Key != key {
				t.Fatalf("state under the account's name has key %q, want %q", st.Key, key)
			}

			// The same device signing in by the account's own name goes on from the same state.
			a.login = ""
			if got := text(a.folderSync(), "Status"); got != "1" {
				t.Fatalf("by the account's own name: FolderSync status %s, want 1", got)
			}
		})
	}
}

// typedName is the name an older version kept a device under: the name typed, without a Windows
// domain.
func typedName(login string) string {
	if _, after, ok := strings.Cut(login, `\`); ok {
		return after
	}
	return login
}

// oldLayout moves what the store keeps for TEL1 under the account's name to the name the device
// typed, where a version before this one kept it.
func oldLayout(t *testing.T, srv *Server, typed string) {
	t.Helper()
	for _, mv := range [][2]string{
		{srv.store.path(accountName, "TEL1"), srv.store.path(typed, "TEL1")},
		{srv.store.regPath(accountName), srv.store.regPath(typed)},
	} {
		if err := os.Rename(mv[0], mv[1]); err != nil {
			t.Fatal(err)
		}
	}
}

// TestAdoptionOnFirstContact: a device kept under the name it typed goes on with its keys on its
// first contact with this version, without syncing its folders or its mailbox again.
func TestAdoptionOnFirstContact(t *testing.T) {
	for name, login := range otherSignIns {
		t.Run(name, func(t *testing.T) {
			a, src, srv := bench(t)
			srv.SetRights(&fakeRights{allow: true})
			src.Add("2", "Claire", "claire@example.org", "Objet", "texte")
			a.folderSync()
			a.sync("2")
			if r := a.sync("2"); len(allIDs(r, "Add")) != 1 {
				t.Fatal("the message did not reach the device")
			}
			typed := typedName(login)
			oldLayout(t, srv, typed)

			a.login = login
			if got := text(a.folderSync(), "Status"); got != "1" {
				t.Fatalf("FolderSync status %s, want 1", got)
			}
			if r := a.sync("2"); r != nil {
				t.Fatalf("Sync answered status %s with %d adds, want nothing new", text(r, "Status"), len(allIDs(r, "Add")))
			}
			if got := consoleList(t, srv); len(got) != 1 || got[0] != "TEL1/iPhone" {
				t.Fatalf("console lists %v, want [TEL1/iPhone]", got)
			}
			if line, key := kept(t, srv.store, typed, "TEL1"); line != nil || key != "" {
				t.Errorf("left under the typed name: line %v, key %q", line, key)
			}
		})
	}
}

// TestAdoptionCarriesAPendingWipe: a wipe pending under the typed name is still delivered.
func TestAdoptionCarriesAPendingWipe(t *testing.T) {
	a, _, srv := bench(t)
	a.folderSync()
	const login = "c.martin@example.org"
	if err := srv.store.RequestWipe(accountName, "TEL1", WipeFull); err != nil {
		t.Fatal(err)
	}
	oldLayout(t, srv, login)
	a.login = login
	h := wbxml.PageFolderHierarchy
	if res, _ := a.http("FolderSync", wbxml.E(h, "FolderSync", e(h, "SyncKey", a.keys["hierarchy"]))); res.StatusCode != statusProvisionRequired {
		t.Fatalf("HTTP %d, want 449", res.StatusCode)
	}
	p := wbxml.PageProvision
	prov := a.command("Provision", wbxml.E(p, "Provision",
		wbxml.E(p, "Policies", wbxml.E(p, "Policy", e(p, "PolicyType", "MS-EAS-Provisioning-WBXML")))))
	if prov.Find("RemoteWipe") == nil {
		t.Fatal("Provision did not carry RemoteWipe")
	}
}

// TestAdoptionFailureAnswers503: an adoption that fails turns the device away, and leaves its old
// state where it was. Going on would note the device afresh under the account's name, and its old
// state would never be adopted.
func TestAdoptionFailureAnswers503(t *testing.T) {
	a, _, srv := bench(t)
	a.folderSync()
	const login = "c.martin@example.org"
	oldLayout(t, srv, login)
	if err := os.WriteFile(srv.store.regPath(accountName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.login = login
	h := wbxml.PageFolderHierarchy
	if res, _ := a.http("FolderSync", wbxml.E(h, "FolderSync", e(h, "SyncKey", a.keys["hierarchy"]))); res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("HTTP %d, want 503", res.StatusCode)
	}
	if _, key := kept(t, srv.store, login, "TEL1"); key != a.keys["hierarchy"] {
		t.Fatalf("old state key %q, want %q", key, a.keys["hierarchy"])
	}
	// Once the fault is gone, the device's next request adopts its state.
	if err := os.Remove(srv.store.regPath(accountName)); err != nil {
		t.Fatal(err)
	}
	if got := text(a.folderSync(), "Status"); got != "1" {
		t.Fatalf("FolderSync status %s, want 1", got)
	}
}

// TestAccountNameInLowerCase: the console names the account in lower case, whatever case Zimbra gives
// the name in.
func TestAccountNameInLowerCase(t *testing.T) {
	a, src, srv := bench(t)
	srv.SetRights(&fakeRights{allow: true})
	src.AccountAddress = "Camille@Example.ORG"
	a.folderSync()
	if got := consoleList(t, srv); len(got) != 1 || got[0] != "TEL1/iPhone" {
		t.Fatalf("console lists %v, want [TEL1/iPhone]", got)
	}
}

// nameless is an account whose name the source does not give.
type nameless struct{ *Memory }

func (nameless) Access(context.Context) (Account, error) { return Account{MobileSync: true}, nil }

// TestNoAccountNameRefused: without the account's name, nothing kept for the device could be found
// again, nor a wipe reach it: the request is turned away, and nothing is written.
func TestNoAccountNameRefused(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStateStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(NewServer(nameless{NewMemory()}, store, slog.New(slog.NewTextHandler(io.Discard, nil))))
	t.Cleanup(ts.Close)
	a := &phone{t: t, url: ts.URL + Path, reg: wbxml.DefaultRegistry(), keys: map[string]string{}}
	h := wbxml.PageFolderHierarchy
	if res, _ := a.http("FolderSync", wbxml.E(h, "FolderSync", e(h, "SyncKey", "0"))); res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("HTTP %d, want 503", res.StatusCode)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("%d files written", len(entries))
	}
}

// TestPingBudgetIsTheAccounts: the Pings an account may hold are counted under its own name, so a
// device signed in by an alias does not get a budget of its own.
func TestPingBudgetIsTheAccounts(t *testing.T) {
	a, _, srv := bench(t)
	a.login = "c.martin@example.org"
	a.folderSync()
	a.sync("2")
	a.sync("2")
	srv.mu.Lock()
	srv.pingsByAccount[accountName] = maxPingsPerAccount
	srv.mu.Unlock()
	p := wbxml.PagePing
	start := time.Now()
	r := a.command("Ping", wbxml.E(p, "Ping", e(p, "HeartbeatInterval", "30"),
		wbxml.E(p, "Folders", wbxml.E(p, "Folder", e(p, "Id", "2"), e(p, "Class", "Email")))))
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the Ping waited %s: the account's budget was not applied", d)
	}
	equal(t, "status", text(r, "Status"), "1")
}

// TestLogNamesTheAccount: once the password is checked, a request's log line carries the hash of the
// account's name, not of the name typed, so a device signed in by an alias is found among the
// account's own lines.
func TestLogNamesTheAccount(t *testing.T) {
	for name, login := range otherSignIns {
		t.Run(name, func(t *testing.T) {
			store, err := NewStateStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			var logs strings.Builder
			srv := NewServer(NewMemory(), store, slog.New(slog.NewTextHandler(&logs, nil)))
			req := httptest.NewRequest(http.MethodOptions, Path, nil)
			req.SetBasicAuth(login, "secret")
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("OPTIONS: HTTP %d", w.Code)
			}
			if want := "account=" + shortHash(accountName) + " "; !strings.Contains(logs.String(), want) {
				t.Errorf("log %q, want %q", logs.String(), want)
			}
		})
	}
}

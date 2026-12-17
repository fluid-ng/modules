// SPDX-License-Identifier: AGPL-3.0-or-later

package frontapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
)

// activation asks the gateway to activate MCP for the session's account, or to deactivate it.
func (f *fixture) activation(session string, on bool) (int, string) {
	f.t.Helper()
	w := f.post(PathActivation, map[string]any{"session": session, "client": "192.0.2.7", "active": on})
	return w.Code, w.Body.String()
}

// deactivated is the answer of a deactivation, its application passwords sorted.
func deactivated(t *testing.T, body string) activationAnswer {
	t.Helper()
	var out activationAnswer
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Active || out.AppPasswords == nil {
		t.Fatalf("%v %s", err, body)
	}
	slices.Sort(out.AppPasswords)
	return out
}

// stopped is the refusal of a deactivation stopped half way: unavailable, and the application
// passwords of what it revoked, sorted. It carries no other field.
func stopped(t *testing.T, body string) []string {
	t.Helper()
	var out deactivationStopped
	dec := json.NewDecoder(strings.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil || out.Error != CodeUnavailable || out.AppPasswords == nil {
		t.Fatalf("%v %s", err, body)
	}
	slices.Sort(out.AppPasswords)
	return out.AppPasswords
}

// doorLine checks an audit line of the door written from the webmail, on the session's account.
func doorLine(t *testing.T, e audit.Event, account audit.Account, phase, result, code, detail string) {
	t.Helper()
	if e.Action != audit.ActionDoor || e.Channel != audit.ChannelWebmail || e.IP != "192.0.2.7" || e.Admin != nil ||
		e.Account == nil || *e.Account != account || e.Grant != nil || e.Phase != phase || e.Result != result ||
		e.Code != code || e.Detail != detail {
		t.Errorf("%+v", e)
	}
}

// c, whose domain is open, activates MCP: its door opens, with no grant. Activated again, it stays
// so, and says it. a, active already, keeps its grants. Each activation writes its intention, then
// its result, under one identifier.
func TestActivate(t *testing.T) {
	f := newFixture(t, nil)
	for range 2 {
		if code, body := f.activation(sessC, true); code != http.StatusOK || body != `{"active":true,"app_passwords":[],"secrets":[]}`+"\n" {
			t.Fatalf("%d %s", code, body)
		}
	}
	if out := f.list(sessC, "192.0.2.7"); !out.Door || !out.Allowed || !out.Active || len(out.Grants) != 0 {
		t.Fatalf("%+v", out)
	}
	lines := f.lines()
	if len(lines) != 4 || lines[0].ID == "" || lines[1].ID != lines[0].ID || lines[3].ID != lines[2].ID || lines[2].ID == lines[0].ID {
		t.Fatalf("%+v", lines)
	}
	c := audit.Account{ID: "acc-c", Address: "c@example.org"}
	doorLine(t, lines[0], c, audit.PhaseIntention, "", "", "MCP activation from the webmail")
	doorLine(t, lines[1], c, audit.PhaseResult, audit.ResultOK, "", "MCP activated")
	doorLine(t, lines[3], c, audit.PhaseResult, audit.ResultOK, "", "MCP already activated; the current activation and its grants stay")

	if code, body := f.activation(sessA, true); code != http.StatusOK || body != `{"active":true,"app_passwords":[],"secrets":[]}`+"\n" {
		t.Fatalf("a: %d %s", code, body)
	}
	if out := f.list(sessA, "192.0.2.7"); !out.Door || !out.Active || !slices.Equal(ids(out.Grants), sorted(f.a1.ID, f.a2.ID)) {
		t.Fatalf("a: %+v", out)
	}
	if got := f.stored(); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID, f.b1.ID)) || len(f.forgotten()) != 0 {
		t.Fatalf("%v %v", got, f.forgotten())
	}
}

// The door does not admit an account the administrator closed, nor one whose domain is closed: the
// activation is refused, door_closed, and the refusal is its result.
func TestActivateRefused(t *testing.T) {
	f := newFixture(t, nil)
	if _, err := f.store.CloseAccount("acc-b", "b@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CloseDomain("example.org"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		session string
		account audit.Account
	}{{sessB, audit.Account{ID: "acc-b", Address: "b@example.org"}}, {sessC, audit.Account{ID: "acc-c", Address: "c@example.org"}}} {
		if code, body := f.activation(c.session, true); code != http.StatusForbidden || body != `{"error":"door_closed"}`+"\n" {
			t.Fatalf("%s: %d %s", c.account.Address, code, body)
		}
		if out := f.list(c.session, "192.0.2.7"); out.Door || out.Allowed || out.Active {
			t.Fatalf("%s: %+v", c.account.Address, out)
		}
		lines := f.lines()
		last := lines[len(lines)-1]
		doorLine(t, lines[len(lines)-2], c.account, audit.PhaseIntention, "", "", "MCP activation from the webmail")
		doorLine(t, last, c.account, audit.PhaseResult, audit.ResultRefused, CodeDoorClosed, "door closed")
	}
}

// Deactivating revokes every grant of the account: their tokens forgotten, their application
// passwords named for the webmail to remove them, a line for the deactivation, then one per grant.
// The account's door is closed, and activated again, it has none of them back. Deactivating an
// account that is not active is done all the same, and says so.
func TestDeactivate(t *testing.T) {
	f := newFixture(t, nil)
	code, body := f.activation(sessA, false)
	if code != http.StatusOK || !slices.Equal(deactivated(t, body).AppPasswords, []string{"MCP — A1", "MCP — A2"}) {
		t.Fatalf("%d %s", code, body)
	}
	if got := f.stored(); !slices.Equal(got, []string{f.b1.ID}) {
		t.Fatalf("left %v", got)
	}
	if got := f.forgotten(); !slices.Equal(sorted(got...), sorted(f.a1.ID, f.a2.ID)) {
		t.Fatalf("forgot %v", got)
	}
	a := audit.Account{ID: "acc-a", Address: "a@example.org"}
	lines := f.lines()
	if len(lines) != 3 {
		t.Fatalf("%+v", lines)
	}
	doorLine(t, lines[0], a, "", audit.ResultOK, "deactivated", "MCP deactivated from the webmail; 2 grant(s) removed")
	var revoked []string
	for _, e := range lines[1:] {
		if e.Action != audit.ActionRevoke || e.Channel != audit.ChannelWebmail || e.IP != "192.0.2.7" || e.Account == nil ||
			*e.Account != a || e.Grant == nil || e.Result != audit.ResultOK || e.Code != "deactivated" ||
			e.Detail != "removed from the webmail, MCP deactivated; \"MCP — "+e.Grant.Name+"\" given back to the webmail, which removes it from the account" {
			t.Errorf("%+v", e)
		}
		revoked = append(revoked, e.Grant.ID)
	}
	if !slices.Equal(sorted(revoked...), sorted(f.a1.ID, f.a2.ID)) {
		t.Fatalf("revoked %v", revoked)
	}
	if out := f.list(sessA, "192.0.2.7"); out.Door || !out.Allowed || out.Active || len(out.Grants) != 0 {
		t.Fatalf("%+v", out)
	}

	code, body = f.activation(sessA, false)
	if code != http.StatusOK || body != `{"active":false,"app_passwords":[],"secrets":[]}`+"\n" {
		t.Fatalf("again: %d %s", code, body)
	}
	lines = f.lines()
	doorLine(t, lines[len(lines)-1], a, "", audit.ResultOK, "deactivated",
		"MCP deactivation from the webmail: it was not activated; 0 grant(s) removed")

	if code, _ := f.activation(sessA, true); code != http.StatusOK {
		t.Fatal(code)
	}
	if out := f.list(sessA, "192.0.2.7"); !out.Door || !out.Active || len(out.Grants) != 0 {
		t.Fatalf("activated again: %+v", out)
	}
}

// Closing stays possible whatever the door: an account it no longer opens deactivates, and its
// grants are revoked.
func TestDeactivateBehindAClosedDoor(t *testing.T) {
	f := newFixture(t, nil)
	f.closeByHand()
	code, body := f.activation(sessB, false)
	if code != http.StatusOK || !slices.Equal(deactivated(t, body).AppPasswords, []string{"MCP — B1"}) {
		t.Fatalf("%d %s", code, body)
	}
	if got := f.stored(); !slices.Equal(got, sorted(f.a1.ID, f.a2.ID)) || !slices.Equal(f.forgotten(), []string{f.b1.ID}) {
		t.Fatalf("%v %v", got, f.forgotten())
	}
}

// What is not a POST of the expected object is refused before mailboxd is asked, and nothing is
// done: the field is required, and a boolean.
func TestActivationInvalid(t *testing.T) {
	f := newFixture(t, nil)
	start := `{"session":"` + sessA + `","client":"192.0.2.7"`
	for name, body := range map[string]string{
		"no field":      start + `}`,
		"null":          start + `,"active":null}`,
		"string":        start + `,"active":"false"}`,
		"unknown field": start + `,"active":false,"id":"x"}`,
	} {
		if w := f.do(http.MethodPost, PathActivation, body); w.Code != http.StatusBadRequest || w.Body.String() != `{"error":"invalid"}`+"\n" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := f.do(http.MethodGet, PathActivation, ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d %s", w.Code, w.Body)
	}
	if got := f.stored(); len(f.mail.asked()) != 0 || !slices.Equal(got, sorted(f.a1.ID, f.a2.ID, f.b1.ID)) ||
		len(f.lines()) != 0 || len(f.forgotten()) != 0 {
		t.Fatalf("%v %v %v %v", f.mail.asked(), got, f.lines(), f.forgotten())
	}
}

// Activating opens: its intention not written, nothing is done. Deactivating closes: it is done
// whatever the audit log, and the process log says each line missing.
func TestActivationAuditFails(t *testing.T) {
	f := newFixture(t, failingAudit{})
	if code, body := f.activation(sessC, true); code != http.StatusServiceUnavailable || body != `{"error":"unavailable"}`+"\n" {
		t.Fatalf("%d %s", code, body)
	}
	if out := f.list(sessC, "192.0.2.7"); out.Active {
		t.Fatalf("activated: %+v", out)
	}
	if !strings.Contains(f.logs.String(), `"msg":"front: intention not written to the audit log; nothing is done","action":"mcp.door"`) {
		t.Fatalf("%s", f.logs)
	}
	code, body := f.activation(sessA, false)
	if code != http.StatusOK || !slices.Equal(deactivated(t, body).AppPasswords, []string{"MCP — A1", "MCP — A2"}) {
		t.Fatalf("%d %s", code, body)
	}
	if got := f.stored(); !slices.Equal(got, []string{f.b1.ID}) || len(f.forgotten()) != 2 {
		t.Fatalf("%v %v", got, f.forgotten())
	}
	if n := strings.Count(f.logs.String(), `"msg":"front: deactivation not written to the audit log; it is done"`); n != 3 {
		t.Fatalf("%d: %s", n, f.logs)
	}
}

// An activation the store cannot write is unavailable, its result an error. A deactivation stopped
// half way is unavailable too, and what it revoked before the stop is forgotten, written, and its
// application passwords named all the same, for the webmail to remove them: asked again, the
// deactivation names the others only.
func TestActivationStoreFails(t *testing.T) {
	t.Run("activate", func(t *testing.T) {
		f := newFixture(t, nil)
		f.fs.activate = errors.New("door.json: EROFS")
		if code, body := f.activation(sessC, true); code != http.StatusServiceUnavailable || body != `{"error":"unavailable"}`+"\n" {
			t.Fatalf("%d %s", code, body)
		}
		lines := f.lines()
		if len(lines) != 2 {
			t.Fatalf("%+v", lines)
		}
		doorLine(t, lines[1], audit.Account{ID: "acc-c", Address: "c@example.org"}, audit.PhaseResult, audit.ResultError,
			CodeUnavailable, refusals[CodeUnavailable].text)
		if !strings.Contains(f.logs.String(), `"msg":"front: MCP cannot be activated","error":"door.json: EROFS"`) {
			t.Fatalf("%s", f.logs)
		}
	})
	t.Run("deactivate", func(t *testing.T) {
		f := newFixture(t, nil)
		f.fs.deactivate = errors.New("door.json: EROFS")
		code, body := f.activation(sessA, false)
		if code != http.StatusServiceUnavailable || !slices.Equal(stopped(t, body), []string{"MCP — A1", "MCP — A2"}) {
			t.Fatalf("%d %s", code, body)
		}
		if got := f.forgotten(); !slices.Equal(sorted(got...), sorted(f.a1.ID, f.a2.ID)) {
			t.Fatalf("forgot %v", got)
		}
		lines := f.lines()
		if len(lines) != 3 {
			t.Fatalf("%+v", lines)
		}
		doorLine(t, lines[0], audit.Account{ID: "acc-a", Address: "a@example.org"}, "", audit.ResultError, CodeUnavailable,
			"MCP deactivation from the webmail, stopped: 2 grant(s) removed before the stop")
		for _, e := range lines[1:] {
			if e.Action != audit.ActionRevoke || e.Code != "deactivated" || !strings.HasSuffix(e.Detail,
				"\" given back to the webmail, which removes it from the account") {
				t.Errorf("%+v", e)
			}
		}
		if !strings.Contains(f.logs.String(), `"msg":"front: MCP cannot be deactivated","revoked":2,"error":"door.json: EROFS"`) {
			t.Fatalf("%s", f.logs)
		}
	})
	t.Run("stopped after one", func(t *testing.T) {
		f := newFixture(t, nil)
		f.fs.stopAfterOne = true
		code, body := f.activation(sessA, false)
		gone := f.forgotten()
		if code != http.StatusServiceUnavailable || len(gone) != 1 {
			t.Fatalf("%d %s %v", code, body, gone)
		}
		first, other := f.a1, f.a2
		if gone[0] == f.a2.ID {
			first, other = f.a2, f.a1
		}
		if got := stopped(t, body); !slices.Equal(got, []string{"MCP — " + first.Name}) {
			t.Fatalf("named %q", got)
		}
		if got := f.stored(); !slices.Equal(got, sorted(other.ID, f.b1.ID)) {
			t.Fatalf("left %v", got)
		}
		lines := f.lines()
		if len(lines) != 2 || lines[1].Grant == nil || lines[1].Grant.ID != first.ID {
			t.Fatalf("%+v", lines)
		}
		doorLine(t, lines[0], audit.Account{ID: "acc-a", Address: "a@example.org"}, "", audit.ResultError, CodeUnavailable,
			"MCP deactivation from the webmail, stopped: 1 grant(s) removed before the stop")
		// Asked again, the deactivation names the other one only: the webmail removed the first.
		f.fs.stopAfterOne = false
		code, body = f.activation(sessA, false)
		if code != http.StatusOK || !slices.Equal(deactivated(t, body).AppPasswords, []string{"MCP — " + other.Name}) {
			t.Fatalf("again: %d %s", code, body)
		}
	})
	t.Run("door unread before", func(t *testing.T) {
		f := newFixture(t, nil)
		f.fs.door = errors.New("door.json: EIO")
		if code, _ := f.activation(sessC, true); code != http.StatusOK {
			t.Fatal(code)
		}
		lines := f.lines()
		doorLine(t, lines[len(lines)-1], audit.Account{ID: "acc-c", Address: "c@example.org"}, audit.PhaseResult, audit.ResultOK, "",
			"MCP activated; its state before could not be read")
	})
}

// An unreadable grant file is left by a deactivation, and counted in its line: a file that cannot
// be read serves nothing.
func TestDeactivateLeavesUnreadable(t *testing.T) {
	f := newFixture(t, nil)
	if err := os.WriteFile(filepath.Join(f.dir, "grants", grant.NewToken().ID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _ := f.activation(sessA, false); code != http.StatusOK {
		t.Fatal(code)
	}
	lines := f.lines()
	doorLine(t, lines[0], audit.Account{ID: "acc-a", Address: "a@example.org"}, "", audit.ResultOK, "deactivated",
		"MCP deactivated from the webmail; 2 grant(s) removed; 1 unreadable grant file(s) in the store, left in place: none serves")
	if !strings.Contains(f.logs.String(), `"msg":"front: grants that cannot be read, left by the deactivation","unreadable":1`) {
		t.Fatalf("%s", f.logs)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

const (
	secretOne = "SECRET-never-shown-1f9c"
	secretTwo = "SECRET-never-shown-7b2d"
)

// backupsRig is a console signed in as the administrator of the server, over the settings that change as the core's do.
func backupsRig(t *testing.T) (*rig, string, *fakeSettings) {
	t.Helper()
	rg, tok := signed(t)
	rg.core.Factor["root@example.test"] = "123456"
	st := &fakeSettings{Retention: 30, Bound: "t-main", Ready: []string{"t-next"}, Left: []string{"t-old"}, SettleAfter: 2}
	rg.admin.Settings = st
	return rg, tok, st
}

// proof answers the proof that a gesture waits for.
func (rg *rig) proof() *http.Response {
	rg.t.Helper()
	_, page := rg.get("/admin/preuve")
	resp, _ := rg.post("/admin/preuve", tokenOf(rg.t, page), url.Values{"motdepasse": {"right"}, "code": {"123456"}})
	return resp
}

// noSecret fails if a secret is in a page, in what the console logged, or in what the browser was given.
func (rg *rig) noSecret(secrets ...string) {
	rg.t.Helper()
	for _, p := range []string{"/admin/reglages/sauvegardes", "/admin/reglages/magasin", "/admin/reglages", "/admin/journal", "/admin/preuve", "/admin/reglages/sauvegardes/deplacement", "/admin/"} {
		_, page := rg.get(p)
		for _, s := range secrets {
			if strings.Contains(page, s) {
				rg.t.Errorf("a secret is in %s", p)
			}
		}
	}
	for _, s := range secrets {
		if strings.Contains(rg.logs.String(), s) {
			rg.t.Errorf("a secret is in the log of the console")
		}
	}
}

// A target is added with its whole access, with a fresh proof; its secret goes to the core, and to nothing else.
func TestATargetIsAddedAndItsSecretIsNowhere(t *testing.T) {
	rg, tok, st := backupsRig(t)
	form := url.Values{"endpoint": {"https://s3.example.test"}, "region": {"eu"}, "bucket": {"new"}, "prefix": {"p/"}, "ca_pem": {"-----BEGIN CERTIFICATE-----x"},
		"access_key": {"AKIA-new"}, "secret_key": {secretOne}}
	rg.admin.Refuse["backup-target-add"] = Refusal{Status: 403, Code: "reauth"}
	if resp, _ := rg.post("/admin/reglages/sauvegardes/cible", tok, form); resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("add = %s", resp.Header.Get("Location"))
	}
	_, proof := rg.get("/admin/preuve")
	if !strings.Contains(proof, "To add this target, give your password and a code again.") || strings.Contains(proof, secretOne) {
		t.Errorf("the proof page: %.500s", proof)
	}
	rg.noSecret(secretOne)
	delete(rg.admin.Refuse, "backup-target-add")
	if resp := rg.proof(); resp.Header.Get("Location") != "/admin/reglages/sauvegardes" {
		t.Errorf("after the proof = %s", resp.Header.Get("Location"))
	}
	id, body := rg.last()
	if id != "backup-target-add" || !strings.Contains(body, `"secret_key":"`+secretOne+`"`) || !strings.Contains(body, `"bucket":"new"`) {
		t.Errorf("what the core was given: %s %s", id, body)
	}
	_, page := rg.get("/admin/reglages/sauvegardes")
	if !strings.Contains(page, "The target t-new is added") || !strings.Contains(page, "t-new") || !has(st.Ready, "t-new") {
		t.Errorf("the page after: %.900s", page)
	}
	rg.noSecret(secretOne)
	// The form is empty again after a success.
	if strings.Contains(page, `value="new"`) {
		t.Error("the form keeps what was typed after a success")
	}
}

// A refusal gives the form back with what is not a key, once, and never a key.
func TestARefusedTargetComesBackWithoutItsKeys(t *testing.T) {
	rg, tok, _ := backupsRig(t)
	form := url.Values{"endpoint": {"https://s3.example.test"}, "region": {"eu"}, "bucket": {"t-main"[2:]}, "prefix": {"p/"}, "access_key": {"AKIA-x"}, "secret_key": {secretTwo}}
	rg.admin.Refuse["backup-target-add"] = Refusal{Status: 409, Code: "known_target"}
	rg.post("/admin/reglages/sauvegardes/cible", tok, form)
	_, page := rg.get("/admin/reglages/sauvegardes")
	for _, want := range []string{"The server already holds this target.", `value="https://s3.example.test"`, `value="eu"`, `value="main"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(page, secretTwo) || strings.Contains(page, "AKIA-x") {
		t.Error("a key came back")
	}
	if _, again := rg.get("/admin/reglages/sauvegardes"); strings.Contains(again, `value="https://s3.example.test"`) {
		t.Error("the draft is given back more than once")
	}
	rg.noSecret(secretTwo)
	// Without both keys, or without the endpoint, nothing is sent.
	before := hits(rg, "backup-target-add")
	rg.post("/admin/reglages/sauvegardes/cible", tok, url.Values{"endpoint": {"https://s3.example.test"}, "region": {"eu"}, "bucket": {"b"}, "access_key": {"AK"}})
	if hits(rg, "backup-target-add") != before {
		t.Error("a target without its secret was sent")
	}
}

// The keys of a target, and of the store, go with a proof and are never given back; both are needed.
func TestTheKeysAreChangedAndNeverShown(t *testing.T) {
	rg, tok, st := backupsRig(t)
	rg.admin.Refuse["backup-target-keys"] = Refusal{Status: 403, Code: "reauth"}
	rg.post("/admin/reglages/sauvegardes/cles", tok, url.Values{"cible": {"t-next"}, "access_key": {"AK2"}, "secret_key": {secretOne}})
	delete(rg.admin.Refuse, "backup-target-keys")
	rg.proof()
	if id, body := rg.last(); id != "backup-target-keys" || !strings.Contains(body, secretOne) || !has(st.Seen, "target-keys:t-next") {
		t.Errorf("keys of a target: %s %s %v", id, body, st.Seen)
	}
	if _, page := rg.get("/admin/reglages/sauvegardes"); !strings.Contains(page, "The keys of the target t-next are changed.") {
		t.Errorf("the page after: %.700s", page)
	}
	rg.post("/admin/reglages/magasin/cles", tok, url.Values{"access_key": {"AK3"}, "secret_key": {secretTwo}})
	if id, body := rg.last(); id != "store-keys" || !strings.Contains(body, secretTwo) {
		t.Errorf("keys of the store: %s %s", id, body)
	}
	rg.noSecret(secretOne, secretTwo)
	before := hits(rg, "store-keys") + hits(rg, "backup-target-keys")
	rg.post("/admin/reglages/magasin/cles", tok, url.Values{"access_key": {"AK3"}})
	rg.post("/admin/reglages/sauvegardes/cles", tok, url.Values{"cible": {"t-next"}, "secret_key": {"x"}})
	rg.post("/admin/reglages/sauvegardes/cles", tok, url.Values{"cible": {"../x"}, "access_key": {"a"}, "secret_key": {"x"}})
	if hits(rg, "store-keys")+hits(rg, "backup-target-keys") != before {
		t.Error("keys without both, or for no target, were sent")
	}
	// The forms hide what is typed and do not let the browser keep it.
	_, page := rg.get("/admin/reglages/sauvegardes")
	if strings.Count(page, `type="password" name="secret_key" autocomplete="new-password"`) < 2 || strings.Contains(page, `type="text" name="secret_key"`) {
		t.Errorf("the secret fields: %.300s", page)
	}
}

// Putting the backup on a ready target asks a page first, then the proof; the page says what it does.
func TestTheBackupIsPutOnAReadyTarget(t *testing.T) {
	rg, tok, st := backupsRig(t)
	st.Bound = ""
	_, page := rg.get("/admin/reglages/sauvegardes/mise-en-marche/t-next")
	if !strings.Contains(page, "Putting the backup on the target t-next") || !strings.Contains(page, `name="cible" value="t-next"`) {
		t.Errorf("the page before: %.700s", page)
	}
	if resp, _ := rg.get("/admin/reglages/sauvegardes/mise-en-marche/t-unknown"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("a target that is not ready: %d", resp.StatusCode)
	}
	rg.admin.Refuse["backup-start"] = Refusal{Status: 403, Code: "reauth"}
	rg.post("/admin/reglages/sauvegardes/mise-en-marche", tok, url.Values{"cible": {"t-next"}})
	delete(rg.admin.Refuse, "backup-start")
	rg.proof()
	if id, body := rg.last(); id != "backup-start" || body != `{"target":"t-next"}` {
		t.Errorf("start = %s %s", id, body)
	}
	if _, page = rg.get("/admin/reglages/sauvegardes"); !strings.Contains(page, "The backup is on the target t-next (state: on).") || st.Bound != "t-next" {
		t.Errorf("after: %.700s", page)
	}
	// A refusal of the core is said as the console says it.
	rg.admin.Refuse["backup-start"] = Refusal{Status: 409, Code: "same_bucket"}
	rg.post("/admin/reglages/sauvegardes/mise-en-marche", tok, url.Values{"cible": {"t-old"}})
	if _, page = rg.get("/admin/reglages/sauvegardes"); !strings.Contains(page, "This is the bucket of the store or of another target") {
		t.Errorf("same_bucket: %.500s", page)
	}
}

// The move: the proof, the 202, the page that follows (the request kept in the session), the new binding that says it was
// done, and the end the agent wrote, found by the request.
func TestTheMoveIsFollowedToItsEnd(t *testing.T) {
	rg, tok, st := backupsRig(t)
	rg.admin.Refuse["backup-move"] = Refusal{Status: 403, Code: "reauth"}
	if resp, _ := rg.post("/admin/reglages/sauvegardes/deplacer", tok, url.Values{"cible": {"t-next"}}); resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("move = %s", resp.Header.Get("Location"))
	}
	delete(rg.admin.Refuse, "backup-move")
	// The proof replays the gesture; the request id it carries is the one the journal will show.
	if resp := rg.proof(); resp.Header.Get("Location") != "/admin/reglages/sauvegardes/deplacement" {
		t.Fatalf("after the proof = %s", resp.Header.Get("Location"))
	}
	if len(st.Seen) != 1 || !strings.HasPrefix(st.Seen[0], "move:t-next:c2-") {
		t.Fatalf("the move: %v", st.Seen)
	}
	rid := strings.TrimPrefix(st.Seen[0], "move:t-next:")
	// Waiting: the page reads again by itself, says what waits, and does not say it is done.
	_, page := rg.get("/admin/reglages/sauvegardes/deplacement")
	for _, want := range []string{`http-equiv="refresh" content="5"`, "was asked and goes on", "A request to move to t-next waits"} {
		if !strings.Contains(page, want) {
			t.Errorf("waiting: lacks %q: %.900s", want, page)
		}
	}
	if strings.Contains(page, "The move is done") {
		t.Error("done before the new binding")
	}
	// The binding changes: the page says it is done, reads no more, and shows the end the agent wrote under this request.
	rg.get("/admin/reglages/sauvegardes/deplacement")
	_, page = rg.get("/admin/reglages/sauvegardes/deplacement")
	if !strings.Contains(page, "The move is done: the backup now writes to the target t-next.") || strings.Contains(page, "http-equiv") || !strings.Contains(page, "done ·") || st.Bound != "t-next" {
		t.Errorf("done: %.1200s", page)
	}
	if len(st.Lines) != 1 || !strings.Contains(st.Lines[0], `"request":"`+rid+`"`) || !strings.Contains(st.Lines[0], "backup-move-end") {
		t.Errorf("the end the agent wrote is not under the request of the gesture: %v (%s)", st.Lines, rid)
	}
	if !has(st.Left, "t-main") {
		t.Error("the target left is not kept")
	}
	// What the page asks of the journal: a first page, 100 lines while it follows, 500 at the last display.
	var limits []string
	for _, r := range rg.admin.Seen {
		if strings.HasSuffix(r.URL.Path, "/journal") {
			limits = append(limits, r.URL.Query().Get("limit"))
		}
	}
	if len(limits) < 3 || limits[0] != "100" || limits[len(limits)-1] != "500" {
		t.Errorf("limits of the journal: %v", limits)
	}
	rg.noSecret(secretOne)
}

// The four ends of the follow-up: the binding is what says done, the line only how; no line is not a failure, no binding is
// not a success.
func TestTheEndsOfAMove(t *testing.T) {
	cases := map[string]struct {
		set        func(*fakeSettings)
		want, deny []string
	}{
		"the agent died after the commit": {func(s *fakeSettings) { s.Dead = true }, []string{"The move is done", "not found in the journal"}, nil},
		"interrupted":                     {func(s *fakeSettings) { s.Interrupted = true }, []string{"ended, and the backup is not on it", "interrupted"}, []string{"The move is done", "http-equiv"}},
		"stuck, past four minutes":        {func(s *fakeSettings) { s.Stuck = true }, []string{"has not come to an end that this page can see"}, []string{"The move is done", "http-equiv"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rg, tok, st := backupsRig(t)
			c.set(st)
			rg.post("/admin/reglages/sauvegardes/deplacer", tok, url.Values{"cible": {"t-next"}})
			rg.get("/admin/reglages/sauvegardes/deplacement")
			rg.advance(5 * time.Minute)
			rg.get("/admin/reglages/sauvegardes/deplacement")
			_, page := rg.get("/admin/reglages/sauvegardes/deplacement")
			for _, w := range c.want {
				if !strings.Contains(page, w) {
					t.Errorf("lacks %q: %.1200s", w, page)
				}
			}
			for _, w := range c.deny {
				if strings.Contains(page, w) {
					t.Errorf("has %q", w)
				}
			}
		})
	}
	// A page that follows nothing goes back to the backups.
	rg, _, _ := backupsRig(t)
	if resp, _ := rg.get("/admin/reglages/sauvegardes/deplacement"); resp.Header.Get("Location") != "/admin/reglages/sauvegardes" {
		t.Errorf("nothing to follow = %s", resp.Header.Get("Location"))
	}
}

// The refusals of the agent and of the move, said as the console says them; settings_down names the operator.
func TestTheRefusalsOfTheAgentAreSaid(t *testing.T) {
	rg, tok, _ := backupsRig(t)
	for _, c := range []struct {
		op, route, code, want string
		status                int
		form                  url.Values
	}{
		{"backup-move", "/admin/reglages/sauvegardes/deplacer", "settings_down", "not installed or does not answer", 503, url.Values{"cible": {"t-next"}}},
		{"backup-move", "/admin/reglages/sauvegardes/deplacer", "same_target", "on this target already", 409, url.Values{"cible": {"t-next"}}},
		{"backup-start", "/admin/reglages/sauvegardes/mise-en-marche", "state", "already running on a target", 409, url.Values{"cible": {"t-next"}}},
		{"backup-start", "/admin/reglages/sauvegardes/mise-en-marche", "settings_timeout", "may have been done", 503, url.Values{"cible": {"t-next"}}},
		{"backup-target-keys", "/admin/reglages/sauvegardes/cles", "access_failed", "could not use this access", 502, url.Values{"cible": {"t-next"}, "access_key": {"a"}, "secret_key": {"b"}}},
		{"store-keys", "/admin/reglages/magasin/cles", "other_store", "another store", 409, url.Values{"access_key": {"a"}, "secret_key": {"b"}}},
		{"backup-target-keys", "/admin/reglages/sauvegardes/cles", "busy", "busy with something else", 409, url.Values{"cible": {"t-next"}, "access_key": {"a"}, "secret_key": {"b"}}},
	} {
		rg.admin.Refuse[c.op] = Refusal{Status: c.status, Code: c.code}
		resp, _ := rg.post(c.route, tok, c.form)
		back := resp.Header.Get("Location")
		if back == "/admin/reglages/sauvegardes/deplacement" { // nothing to follow: it goes on to the backups, flash kept
			r2, _ := rg.get(back)
			back = r2.Header.Get("Location")
		}
		_, page := rg.get(back)
		if !strings.Contains(page, c.want) {
			t.Errorf("%s %s: back to %s lacks %q: %.400s", c.op, c.code, back, c.want, page)
		}
		delete(rg.admin.Refuse, c.op)
	}
	// A move that is refused leaves nothing to follow.
	rg.admin.Refuse["backup-move"] = Refusal{Status: 503, Code: "settings_down"}
	rg.post("/admin/reglages/sauvegardes/deplacer", tok, url.Values{"cible": {"t-next"}})
	if resp, _ := rg.get("/admin/reglages/sauvegardes/deplacement"); resp.Header.Get("Location") != "/admin/reglages/sauvegardes" {
		t.Errorf("a refused move is followed: %s", resp.Header.Get("Location"))
	}
}

// A move that ends before the four minutes without the binding says so at once and follows no more; and a second move that the
// core refuses does not take away the follow-up of the first.
func TestAMoveThatEndedWithoutTheBindingIsSaidAtOnce(t *testing.T) {
	rg, tok, st := backupsRig(t)
	st.Interrupted = true
	rg.post("/admin/reglages/sauvegardes/deplacer", tok, url.Values{"cible": {"t-next"}})
	rg.get("/admin/reglages/sauvegardes/deplacement")
	_, page := rg.get("/admin/reglages/sauvegardes/deplacement") // 2 reads: it settles, minutes before the follow-up is over
	if !strings.Contains(page, "ended, and the backup is not on it") || strings.Contains(page, "http-equiv") || !strings.Contains(page, "interrupted · ") || strings.Contains(page, "The move is done") {
		t.Errorf("ended: %.1200s", page)
	}
}

func TestASecondMoveRefusedKeepsTheFollowUpOfTheFirst(t *testing.T) {
	rg, tok, st := backupsRig(t)
	st.SettleAfter = 100
	rg.post("/admin/reglages/sauvegardes/deplacer", tok, url.Values{"cible": {"t-next"}})
	rg.admin.Refuse["backup-move"] = Refusal{Status: 409, Code: "busy"}
	rg.post("/admin/reglages/sauvegardes/deplacer", tok, url.Values{"cible": {"t-old"}})
	_, page := rg.get("/admin/reglages/sauvegardes/deplacement")
	if !strings.Contains(page, "move to the target t-next") || strings.Contains(page, "t-old was asked") {
		t.Errorf("the first move is no longer followed: %.800s", page)
	}
}

// The issues of the end are said in words; one that is not known is shown as the core wrote it.
func TestTheOutcomesOfAMoveAreSaid(t *testing.T) {
	l := i18n.English
	for in, want := range map[string]string{"ok": "done", "move_timeout": "the backup did not let go of its lock in time", "interrupted": "interrupted", "other": "other"} {
		got := in
		if m, ok := moveOutcomes[in]; ok {
			got = l.T(m)
		}
		if got != want {
			t.Errorf("%s = %q", in, got)
		}
	}
}

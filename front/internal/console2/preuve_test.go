// SPDX-License-Identifier: AGPL-3.0-or-later

package console2

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// closeAsksProof makes closing an account want a fresh proof, and returns the proof page it leads to.
func closeAsksProof(t *testing.T, rg *rig, tok string) string {
	t.Helper()
	rg.admin.Refuse["account-close"] = Refusal{Status: 403, Code: "reauth"}
	if resp, _ := rg.post("/admin/comptes/a1/fermer", tok, nil); resp.Header.Get("Location") != "/admin/preuve" {
		t.Fatalf("close = %s", resp.Header.Get("Location"))
	}
	_, proof := rg.get("/admin/preuve")
	return proof
}

// An administrator without a second factor, the setting off (the default), proves again with the password alone: the
// page asks no code and does not speak of one, and the gesture goes through.
func TestTheProofOfAnAdministratorWithoutASecondFactorAsksThePasswordAlone(t *testing.T) {
	rg, tok := signed(t)
	proof := closeAsksProof(t, rg, tok)
	if strings.Contains(proof, `name="code"`) || strings.Contains(proof, "and a code") || !strings.Contains(proof, "To close this, give your password again.") ||
		!strings.Contains(proof, `name="motdepasse"`) {
		t.Errorf("the proof page: %.900s", proof)
	}
	// Its confirmation page says the same.
	rg.admin.Answers["account"] = accountDoc("active", "null", `"active"`, "null", "null", "false")
	if _, page := rg.get("/admin/comptes/a1/fermer"); !strings.Contains(page, "You will be asked for your password again.") || strings.Contains(page, "and a code") {
		t.Errorf("the confirmation: %.500s", page)
	}
	delete(rg.admin.Refuse, "account-close")
	rg.admin.Answers["account-close"] = accountDoc("closed", `"2026-12-16T00:00:00Z"`, `"active"`, "null", "null", "false")
	resp, _ := rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/comptes/a1" {
		t.Errorf("the proof with the password alone = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if id, _ := rg.last(); id != "account-close" {
		t.Errorf("replay = %s", id)
	}
	// A wrong password is refused, and said so.
	rg.admin.Refuse["account-close"] = Refusal{Status: 403, Code: "reauth"}
	_, proof = rg.get("/admin/")
	rg.post("/admin/comptes/a1/fermer", tokenOf(t, proof), nil)
	_, proof = rg.get("/admin/preuve")
	if resp, page := rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"wrong"}}); resp.StatusCode != http.StatusForbidden || strings.Contains(page, `name="code"`) || !strings.Contains(page, "This password is not right.") {
		t.Errorf("a wrong password = %d %.400s", resp.StatusCode, page)
	}
}

// With a second factor, the code stays asked, and a wrong one is refused.
func TestTheProofOfAnAdministratorWithASecondFactorStillAsksTheCode(t *testing.T) {
	rg, tok := signedWithFactor(t)
	proof := closeAsksProof(t, rg, tok)
	if !strings.Contains(proof, `name="code"`) || !strings.Contains(proof, "To close this, give your password and a code again.") {
		t.Fatalf("the proof page: %.900s", proof)
	}
	rg.admin.Answers["account"] = accountDoc("active", "null", `"active"`, "null", "null", "false")
	if _, page := rg.get("/admin/comptes/a1/fermer"); !strings.Contains(page, "You will be asked for your password and a code again.") {
		t.Errorf("the confirmation: %.500s", page)
	}
	for _, form := range []url.Values{{"motdepasse": {"right"}, "code": {"000000"}}, {"motdepasse": {"right"}}, {"motdepasse": {"wrong"}, "code": {"123456"}}} {
		resp, page := rg.post("/admin/preuve", tokenOf(t, proof), form)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, `name="code"`) {
			t.Errorf("%v = %d %.300s", form, resp.StatusCode, page)
		}
		proof = page
	}
	delete(rg.admin.Refuse, "account-close")
	rg.admin.Answers["account-close"] = accountDoc("closed", `"2026-12-16T00:00:00Z"`, `"active"`, "null", "null", "false")
	if resp, _ := rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}, "code": {"123456"}}); resp.Header.Get("Location") != "/admin/comptes/a1" {
		t.Errorf("the right proof = %s", resp.Header.Get("Location"))
	}
}

// The setting on, an administrator with no factor sets one up at the sign-in: the code is then asked by the proof.
func TestTheProofAsksTheCodeOfASecondFactorSetUpAtTheSignIn(t *testing.T) {
	rg := newRig(t)
	rg.admin.Answers["domain"] = domainDoc
	rg.core.MustEnrol["root@example.test"] = true
	_, page := rg.signIn("root@example.test", "right")
	if resp, _ := rg.post("/admin/connexion/inscription", tokenOf(t, page), url.Values{"code": {"123456"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("the set-up = %d", resp.StatusCode)
	}
	_, home := rg.get("/admin/")
	if proof := closeAsksProof(t, rg, tokenOf(t, home)); !strings.Contains(proof, `name="code"`) {
		t.Errorf("the proof page after a set-up: %.600s", proof)
	}
}

// The core refuses a password alone as it does (proveAgain): "code" for an account that has a factor now, "enrol" for one
// that is asked to set one up, "invalid" for a wrong password only. A session with no factor is told what to do for the
// first two, and not of a code its page does not ask; for the third, that the password is not right. The first two are
// races: a factor set up or asked since the sign-in ends the account's tokens (the next test), so the core refuses the
// token before it reads a password. The refusal is placed at the proof alone, which is where such a race would put it.
func TestAPasswordAloneRefusedByTheCoreSaysWhatToDo(t *testing.T) {
	again := "Sign out, then sign in again"
	for _, c := range []struct {
		name, password, refuse string
		sentence, not          string
	}{
		{"factor set up in a race", "right", "code", again, "This password is not right."},
		{"factor asked in a race", "right", "enrol", again, "This password is not right."},
		{"wrong password", "wrong", "", "This password is not right.", again},
	} {
		rg, tok := signed(t)
		proof := closeAsksProof(t, rg, tok)
		rg.core.ReauthRefuse = c.refuse
		resp, page := rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {c.password}})
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(page, c.sentence) || strings.Contains(page, c.not) ||
			strings.Contains(page, `name="code"`) || strings.Contains(page, "This code is not right.") || strings.Contains(page, "Set up your second factor first.") {
			t.Errorf("%s = %d %.900s", c.name, resp.StatusCode, page)
		}
	}
}

// The real way of the case of the ticket where the setting is on and the administrator has no factor: a factor asked of the
// account since its sign-in ends its token, so the gesture and the proof lead to the sign-in, which begins the set-up.
func TestAFactorAskedSinceTheSignInLeadsToTheSignInAndItsSetUp(t *testing.T) {
	rg, tok := signed(t)
	proof := closeAsksProof(t, rg, tok)
	rg.core.MustEnrol["root@example.test"] = true
	resp, _ := rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/admin/connexion" {
		t.Fatalf("the proof = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	_, page := rg.signIn("root@example.test", "right")
	if !strings.Contains(page, "/admin/connexion/inscription") {
		t.Errorf("the sign-in does not begin the set-up: %.600s", page)
	}
	// The gesture, too, before any proof.
	rg2, tok2 := signed(t)
	rg2.core.MustEnrol["root@example.test"] = true
	rg2.admin.Refuse["account-close"] = Refusal{Status: 401, Code: "token"}
	if resp, _ := rg2.post("/admin/comptes/a1/fermer", tok2, nil); resp.Header.Get("Location") != "/admin/connexion" {
		t.Errorf("the gesture = %s", resp.Header.Get("Location"))
	}
}

// The gesture replayed after the proof, if the service asks the proof again, is told as a failure: with no second factor,
// without a code.
func TestAReplayRefusedForAProofAgainDoesNotSpeakOfACodeWithoutAFactor(t *testing.T) {
	rg, tok := signed(t)
	rg.admin.Answers["account"] = accountDoc("active", "null", `"active"`, "null", "null", "false")
	proof := closeAsksProof(t, rg, tok) // the refusal stays for the replay
	resp, _ := rg.post("/admin/preuve", tokenOf(t, proof), url.Values{"motdepasse": {"right"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("the proof = %d", resp.StatusCode)
	}
	if _, home := rg.get("/admin/comptes/a1"); !strings.Contains(home, "Give your password again to do this.") || strings.Contains(home, "and a code") {
		t.Errorf("the replay's refusal: %.900s", home)
	}
}

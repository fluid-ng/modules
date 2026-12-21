// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
)

// journald listens as journald would, and makes the commands send to it until the test ends.
func journald(t *testing.T) *net.UnixConn {
	t.Helper()
	dir, err := os.MkdirTemp("", "jd") // a short path: socket names are bounded
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "s")
	jd, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sock, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		jd.Close()
		os.RemoveAll(dir)
	})
	old := journalSocket
	journalSocket = sock
	t.Cleanup(func() { journalSocket = old })
	return jd
}

// entries reads n journald entries, as their KEY=value fields, and all of them as received.
func entries(t *testing.T, jd *net.UnixConn, n int) ([]map[string]string, string) {
	t.Helper()
	var out []map[string]string
	var all strings.Builder
	buf := make([]byte, 1<<16)
	for range n {
		_ = jd.SetReadDeadline(time.Now().Add(5 * time.Second))
		k, err := jd.Read(buf)
		if err != nil {
			t.Fatalf("journald entry %d: %v", len(out), err)
		}
		all.Write(buf[:k])
		f := map[string]string{}
		for _, l := range strings.Split(strings.TrimSuffix(string(buf[:k]), "\n"), "\n") {
			key, v, _ := strings.Cut(l, "=")
			f[key] = v
		}
		out = append(out, f)
	}
	return out, all.String()
}

func auditPath(state string) string { return filepath.Join(filepath.Dir(state), "audit.jsonl") }

// trailOf reads the audit log of a setup, checks its chain line by line, and returns its lines.
func trailOf(t *testing.T, state string) []audit.Event {
	t.Helper()
	raw, err := os.ReadFile(auditPath(state))
	if err != nil {
		t.Fatal(err)
	}
	prev := ""
	var out []audit.Event
	for i, l := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		var e audit.Event
		if err := json.Unmarshal([]byte(l), &e); err != nil || e.Prev != prev {
			t.Fatalf("line %d: %s", i, l)
		}
		sum := sha256.Sum256([]byte(l))
		prev = hex.EncodeToString(sum[:])
		out = append(out, e)
	}
	return out
}

// actsOf keeps the lines of one action.
func actsOf(lines []audit.Event, action string) []audit.Event {
	var out []audit.Event
	for _, e := range lines {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

// runner is the unix user the lines must name.
func runner(t *testing.T, sudo string) audit.Admin {
	t.Helper()
	uid := strconv.Itoa(os.Getuid())
	a := audit.Admin{ID: uid, SudoUser: sudo}
	if u, err := user.LookupId(uid); err == nil {
		a.Name = u.Username
	}
	return a
}

func jsonOf(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// A grant writes its intention before anything, then its result, with one identifier; the open of
// the setup did the same. Each line names the unix user, and SUDO_USER as declared; the intention
// counts the folders and the label, the result gives them as the store keeps them.
func TestTrailGrant(t *testing.T) {
	jd := journald(t)
	t.Setenv("SUDO_USER", "alice")
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "Boite@Example.ORG", "--name", "Claude",
		"--folder", "Inbox", "--exclude", "Inbox/Vieux", "--label", "Projet", "--since", "2026-01-02",
		"--window-days", "30", "--days", "7", "--allowed-from", "192.0.2.0/24")
	if r.code != exitOK || r.errOut != "" {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	g := named(t, state, "boite@example.org", "Claude")
	who := runner(t, "alice")
	lines := trailOf(t, state)
	if len(lines) != 4 {
		t.Fatalf("%d lines", len(lines))
	}
	for i, e := range lines {
		if e.Admin == nil || *e.Admin != who || e.ID == "" {
			t.Errorf("line %d: %s", i, jsonOf(e))
		}
	}
	open, opened, asked, given := lines[0], lines[1], lines[2], lines[3]
	if open.Phase != audit.PhaseIntention || open.Action != audit.ActionDoor || open.Detail != "opening; no shares, 365 days at most" || open.Result != "" ||
		jsonOf(open.Target) != `{"type":"domain","nom":"example.org"}` {
		t.Errorf("open: %s", jsonOf(open))
	}
	if opened.ID != open.ID || opened.Phase != audit.PhaseResult || opened.Action != audit.ActionDoor || opened.Result != audit.ResultOK ||
		opened.Detail != "door: open domains: example.org (no shares, 365 days at most)" || jsonOf(opened.Target) != jsonOf(open.Target) {
		t.Errorf("opened: %s", jsonOf(opened))
	}
	if asked.Phase != audit.PhaseIntention || asked.Action != audit.ActionGrant || asked.Result != "" ||
		jsonOf(asked.Account) != `{"adresse":"boite@example.org"}` || jsonOf(asked.Grant) != `{"nom":"Claude"}` ||
		asked.Detail != "scopes mail.search, mail.read; 1 folder(s), 1 excluded; a label; "+
			"since 2026-01-02, last 30 days; 7 day(s); accepted from 192.0.2.0/24" {
		t.Errorf("asked: %s", jsonOf(asked))
	}
	if given.ID != asked.ID || given.Phase != audit.PhaseResult || given.Action != audit.ActionGrant || given.Result != audit.ResultOK ||
		jsonOf(given.Account) != `{"id":"acct-1","adresse":"boite@example.org"}` || jsonOf(given.Grant) != `{"id":"`+g.ID+`","nom":"Claude"}` ||
		given.Detail != "scopes mail.read, mail.search; perimeter: folders 2, except 258, label 64, since 2026-01-02, "+
			"last 30 days; end "+g.Expires.UTC().Format(dateFormat)+"; accepted from 192.0.2.0/24" {
		t.Errorf("given: %s", jsonOf(given))
	}

	got, all := entries(t, jd, 4)
	if got[0]["FLUIDNG_AUDIT_CIBLE"] != "domain example.org" || got[0]["MESSAGE"] != "audit mcp.door intention" {
		t.Errorf("journald, open: %v", got[0])
	}
	for k, v := range map[string]string{"MESSAGE": "audit mcp.grant intention", "FLUIDNG_AUDIT_PHASE": "intention",
		"FLUIDNG_AUDIT_ADMIN_UID": who.ID, "FLUIDNG_AUDIT_SUDO_USER_DECLARE": "alice", "FLUIDNG_AUDIT_COMPTE": "boite@example.org"} {
		if got[2][k] != v {
			t.Errorf("journald, intention: %s = %q, want %q", k, got[2][k], v)
		}
	}
	if who.Name != "" && got[2]["FLUIDNG_AUDIT_ADMIN"] != who.Name {
		t.Errorf("journald, intention: %v", got[2])
	}
	if got[3]["MESSAGE"] != "audit mcp.grant resultat ok" || got[3]["FLUIDNG_AUDIT_AUTORISATION"] != g.ID {
		t.Errorf("journald, result: %v", got[3])
	}
	checkNoSecret(t, result{out: all}, d, state)
	checkNoSecret(t, r, d, state)
}

// A grant that fails writes its result all the same: an error, with what the terminal says. A
// signal during a question writes it before the process ends, and only once.
func TestTrailGrantFails(t *testing.T) {
	days := int(grant.DefaultLifetime / day)
	plain := fmt.Sprintf("scopes mail.search, mail.read; 0 folder(s), 0 excluded; %d day(s); accepted from everywhere", days)
	for _, c := range []struct {
		name, account string
		args          []string
		term          func(d *mailboxd, f *fakeTerm) *fakeTerm
		asked, says   string
	}{
		{"door closed", "x@other.org", nil, nil, plain, "the door is closed for x@other.org: "},
		{"no terminal", "boite@example.org", []string{"--window-days", "30"}, func(*mailboxd, *fakeTerm) *fakeTerm { return nil },
			fmt.Sprintf("scopes mail.search, mail.read; 0 folder(s), 0 excluded; last 30 days; %d day(s); accepted from everywhere", days),
			"no terminal"},
		{"password refused", "boite@example.org", []string{"--folder", "Inbox", "--folder", "Sent", "--exclude", "Inbox/Vieux", "--since", "2026-01-02"},
			func(_ *mailboxd, f *fakeTerm) *fakeTerm { f.answers[0] = "faux"; return f },
			fmt.Sprintf("scopes mail.search, mail.read; 2 folder(s), 1 excluded; since 2026-01-02; %d day(s); accepted from everywhere", days),
			"password refused for boite@example.org"},
		{"no second factor", "boite@example.org", nil, func(d *mailboxd, f *fakeTerm) *fakeTerm { d.twoFactor = false; return f },
			plain, "boite@example.org has no two-factor authentication"},
		{"interrupted at the password", "boite@example.org", nil, func(_ *mailboxd, f *fakeTerm) *fakeTerm { f.interruptAt = 1; return f },
			plain, "interrupted"},
		{"interrupted at the code", "boite@example.org", nil, func(_ *mailboxd, f *fakeTerm) *fakeTerm { f.interruptAt = 2; return f },
			plain, "interrupted"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			term := typing()
			if c.term != nil {
				term = c.term(d, term)
			}
			r := play(t, term, append([]string{"mcp", "grant", "-config", cfg, "--account", c.account, "--name", "Claude"}, c.args...)...)
			if r.code != exitRefused {
				t.Fatalf("%d %q", r.code, r.errOut)
			}
			lines := actsOf(trailOf(t, state), audit.ActionGrant)
			if len(lines) != 2 {
				t.Fatalf("%d lines", len(lines))
			}
			asked, given := lines[0], lines[1]
			if asked.Phase != audit.PhaseIntention || asked.Detail != c.asked || given.ID != asked.ID || given.Phase != audit.PhaseResult ||
				given.Result != audit.ResultError || jsonOf(given.Account) != `{"adresse":"`+c.account+`"}` ||
				jsonOf(given.Grant) != `{"nom":"Claude"}` {
				t.Fatalf("%s\n%s", jsonOf(asked), jsonOf(given))
			}
			if c.says == "interrupted" && given.Detail != "interrupted" || !strings.Contains(given.Detail, c.says) {
				t.Fatalf("detail %q", given.Detail)
			}
			checkNoSecret(t, r, d, state)
		})
	}
}

// What opens needs its line: when the intention cannot be written, grant asks nothing and reaches
// nothing, open opens nothing. What closes always acts: close and revoke are done, and fail, saying
// the act is done without its line.
func TestTrailCannotWrite(t *testing.T) {
	// A directory where the log is: no one opens it to write, root included.
	unwritable := func(t *testing.T, state string) { dirInstead(t, auditPath(state)) }
	t.Run("grant", func(t *testing.T) {
		for _, how := range []string{"a directory", "no directory"} {
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			if how == "a directory" {
				unwritable(t, state)
			} else {
				c := readConfig(t, cfg)
				c.Audit = filepath.Join(filepath.Dir(state), "none", "audit.jsonl")
				writeConfig(t, cfg, c)
			}
			before := len(d.callList())
			r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
			if r.code != exitRefused || !strings.Contains(r.errOut, "fluid-ng-gateway : journal d'audit : ") ||
				!strings.HasSuffix(r.errOut, " ; rien n'est fait\n") || len(r.term.asked) != 0 {
				t.Fatalf("%s: %d %q", how, r.code, r.errOut)
			}
			if len(d.callList()) != before || len(grants(t, state)) != 0 || len(d.appPasswords()) != 0 {
				t.Fatalf("%s: reached %v", how, d.callList()[before:])
			}
		}
	})
	t.Run("open", func(t *testing.T) {
		d := newMailboxd(t)
		cfg, state := setup(t, d)
		unwritable(t, state)
		r := play(t, nil, "mcp", "open", "-config", cfg, "--domain", "other.org")
		if r.code != exitRefused || !strings.HasSuffix(r.errOut, " ; rien n'est fait\n") || r.out != "" {
			t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
		}
		if s, _ := grant.Open(state); s != nil {
			if door, _ := s.Door(); door.Admits("acct-o", "a@other.org") {
				t.Fatal("opened")
			}
		}
	})
	t.Run("close", func(t *testing.T) {
		d := newMailboxd(t)
		cfg, state := setup(t, d)
		unwritable(t, state)
		r := play(t, nil, "mcp", "close", "-config", cfg, "--domain", "example.org")
		if r.code != exitRefused || !strings.Contains(r.out, "porte : fermée pour tous\n") ||
			!strings.HasSuffix(r.errOut, ") ; la porte est fermée\n") || !strings.Contains(r.errOut, "journal d'audit : la ligne n'a pas pu être écrite (") {
			t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
		}
		s, _ := grant.Open(state)
		if door, _ := s.Door(); door.OpensFor("acct-1", "boite@example.org") {
			t.Fatal("not closed")
		}
	})
	t.Run("revoke", func(t *testing.T) {
		d := newMailboxd(t)
		cfg, state := setup(t, d)
		one := grantNamed(t, cfg, state, "Un")
		unwritable(t, state)
		r := play(t, nil, "mcp", "revoke", "-config", cfg, "--id", one.ID)
		if r.code != exitRefused || !strings.HasSuffix(r.errOut, ") ; les fichiers sont retirés\n") || len(grants(t, state)) != 0 {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
	})
	t.Run("revoke in the account", func(t *testing.T) {
		d := newMailboxd(t)
		cfg, state := setup(t, d)
		one := grantNamed(t, cfg, state, "Un")
		unwritable(t, state)
		r := revokeIn(t, cfg, typing(), "--id", one.ID)
		if r.code != exitRefused || !strings.HasSuffix(r.errOut, ") ; la révocation est faite\n") || len(grants(t, state)) != 0 ||
			len(d.appPasswords()) != 0 {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
	})
	t.Run("revoke in the account, refused there", func(t *testing.T) {
		for _, how := range []string{"password", "revocation"} {
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			one := grantNamed(t, cfg, state, "Un")
			unwritable(t, state)
			term, says := typing(), "rien n'est révoqué dans le compte (mot de passe refusé"
			if how == "password" {
				term.answers[0] = "faux"
			} else {
				d.hooks["RevokeAppSpecificPassword"] = func(map[string]any) string { return "service.FAILURE" }
				says = "1 mot(s) de passe d'application pas révoqué(s) dans le compte"
			}
			r := revokeIn(t, cfg, term, "--id", one.ID)
			if r.code != exitRefused || !strings.Contains(r.errOut, says) || len(grants(t, state)) != 0 ||
				!strings.Contains(r.errOut, "journal d'audit : la ligne n'a pas pu être écrite (") {
				t.Fatalf("%s: %d %q", how, r.code, r.errOut)
			}
		}
	})
}

// When the result line of an act that opens cannot be written, the act is kept, and the command
// fails, saying how to undo it.
func TestTrailResultNotWritten(t *testing.T) {
	// A directory where the log is, once the intention is written: no one opens it to write, root
	// included.
	unwritable := func(t *testing.T, state string) { dirInstead(t, auditPath(state)) }
	t.Run("grant", func(t *testing.T) {
		d := newMailboxd(t)
		cfg, state := setup(t, d)
		term := typing()
		term.onShow = func() { unwritable(t, state) }
		r := play(t, term, "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
		putBack(auditPath(state))
		g := named(t, state, "boite@example.org", "Claude")
		if r.code != exitRefused || tokenRE.FindString(term.shown.String()) == "" ||
			!strings.HasSuffix(r.errOut, ") ; l'autorisation "+g.ID+" est gardée : mcp revoke --id "+g.ID+" --in-account la retire\n") {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
		if lines := trailOf(t, state); lines[len(lines)-1].Phase != audit.PhaseIntention {
			t.Fatal("a result line")
		}
		checkNoSecret(t, r, d, state)
	})
	t.Run("open", func(t *testing.T) {
		d := newMailboxd(t)
		cfg, state := setup(t, d)
		defer func(f func()) { afterIntention = f }(afterIntention)
		afterIntention = func() { unwritable(t, state) }
		r := play(t, nil, "mcp", "open", "-config", cfg, "--domain", "other.org")
		if r.code != exitRefused || !strings.HasSuffix(r.errOut, ") ; la porte est ouverte : mcp close la referme\n") {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
		s, _ := grant.Open(state)
		if door, _ := s.Door(); !door.Admits("acct-o", "a@other.org") {
			t.Fatal("not opened")
		}
	})
	t.Run("grant interrupted", func(t *testing.T) {
		d := newMailboxd(t)
		cfg, state := setup(t, d)
		defer func(f func()) { afterIntention = f }(afterIntention)
		afterIntention = func() { unwritable(t, state) }
		term := typing()
		term.interruptAt = 1
		r := play(t, term, "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
		if r.code != exitRefused || !strings.Contains(r.errOut, "fluid-ng-gateway : journal d'audit : la ligne n'a pas pu être écrite (") {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
	})
	t.Run("grant fails too", func(t *testing.T) {
		d := newMailboxd(t)
		cfg, state := setup(t, d)
		defer func(f func()) { afterIntention = f }(afterIntention)
		afterIntention = func() { unwritable(t, state) }
		r := play(t, nil, "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
		if r.code != exitRefused || !strings.Contains(r.errOut, "fluid-ng-gateway : pas de terminal") ||
			!strings.Contains(r.errOut, "\njournal d'audit : la ligne n'a pas pu être écrite (") || strings.Contains(r.errOut, "gardée") {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
	})
}

// A revocation of the files alone: one line per grant removed, and one for a request that removed
// none or stopped.
func TestTrailRevoke(t *testing.T) {
	t.Setenv("SUDO_USER", "") // the lines name no sudo user, sudo or not
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	one := grantNamed(t, cfg, state, "Un")
	two := grantNamed(t, cfg, state, "Deux")
	who := runner(t, "")
	last := func(args ...string) []audit.Event {
		t.Helper()
		before := len(actsOf(trailOf(t, state), audit.ActionRevoke))
		r := play(t, nil, append([]string{"mcp", "revoke", "-config", cfg}, args...)...)
		lines := actsOf(trailOf(t, state), audit.ActionRevoke)[before:]
		for _, e := range lines {
			if e.Phase != "" || e.Admin == nil || *e.Admin != who {
				t.Fatalf("%v: %s", args, jsonOf(e))
			}
		}
		checkNoSecret(t, r, d, state)
		return lines
	}
	line := func(e audit.Event) string {
		return jsonOf(map[string]any{"compte": e.Account, "autorisation": e.Grant, "cible": e.Target, "resultat": e.Result, "detail": e.Detail})
	}
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"--id", one.ID}, []string{`{"autorisation":{"id":"` + one.ID + `","nom":"Un"},"cible":null,"compte":{"id":"acct-1","adresse":"boite@example.org"},` +
			`"detail":"file removed; \"MCP — Un\" (app_password) stays in the account","resultat":"ok"}`}},
		{[]string{"--id", one.ID}, []string{`{"autorisation":{"id":"` + one.ID + `"},"cible":null,"compte":null,` +
			`"detail":"revocation stopped: no grant \"` + one.ID + `\"","resultat":"erreur"}`}},
		{[]string{"--account", "Boite@example.org", "--name", "Trois"}, []string{`{"autorisation":{"nom":"Trois"},"cible":null,` +
			`"compte":{"adresse":"boite@example.org"},"detail":"no grant removed","resultat":"ok"}`}},
		{[]string{"--account", "pas une adresse"}, nil},
		{[]string{"--all"}, []string{`{"autorisation":{"id":"` + two.ID + `","nom":"Deux"},"cible":null,"compte":{"id":"acct-1","adresse":"boite@example.org"},` +
			`"detail":"file removed; \"MCP — Deux\" (app_password) stays in the account","resultat":"ok"}`}},
		{[]string{"--all"}, []string{`{"autorisation":null,"cible":{"type":"grants","nom":"all"},"compte":null,` +
			`"detail":"no grant removed","resultat":"ok"}`}},
		{[]string{"--account", "boite@example.org"}, []string{`{"autorisation":null,"cible":null,"compte":{"adresse":"boite@example.org"},` +
			`"detail":"no grant removed","resultat":"ok"}`}},
	} {
		lines := last(c.args...)
		if c.want == nil {
			// An address that is none: the request as typed, and the error.
			if len(lines) != 1 || lines[0].Result != audit.ResultError || jsonOf(lines[0].Account) != `{"adresse":"pas une adresse"}` ||
				!strings.HasPrefix(lines[0].Detail, "revocation stopped: ") {
				t.Errorf("%v: %v", c.args, lines)
			}
			continue
		}
		var got []string
		for _, e := range lines {
			got = append(got, line(e))
		}
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%v:\n%s\nwant\n%s", c.args, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

// With --in-account, each target's line says what Zimbra did, after the file.
func TestTrailRevokeInAccount(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	revokeLine := func(args ...string) audit.Event {
		t.Helper()
		before := len(actsOf(trailOf(t, state), audit.ActionRevoke))
		r := revokeIn(t, cfg, typing(), args...)
		lines := actsOf(trailOf(t, state), audit.ActionRevoke)[before:]
		if len(lines) != 1 || lines[0].Admin == nil {
			t.Fatalf("%v: %d %q, %d lines", args, r.code, r.errOut, len(lines))
		}
		checkNoSecret(t, r, d, state)
		return lines[0]
	}
	one := grantNamed(t, cfg, state, "Un")
	if e := revokeLine("--id", one.ID); e.Result != audit.ResultOK || e.Detail != "file removed; revoked in the account" ||
		jsonOf(e.Account) != `{"id":"acct-1","adresse":"boite@example.org"}` || jsonOf(e.Grant) != `{"id":"`+one.ID+`","nom":"Un"}` {
		t.Errorf("revoked: %s", jsonOf(e))
	}
	two := grantNamed(t, cfg, state, "Deux")
	delete(d.asps, "MCP — Deux")
	if e := revokeLine("--id", two.ID); e.Result != audit.ResultOK || e.Detail != "file removed; was no longer in the account" {
		t.Errorf("gone: %s", jsonOf(e))
	}
	d.asps["MCP — Seul"] = "mdp-seul-9"
	if e := revokeLine("--account", "boite@example.org", "--name", "Seul"); e.Result != audit.ResultOK ||
		e.Detail != "no file; revoked in the account" || jsonOf(e.Account) != `{"adresse":"boite@example.org"}` ||
		jsonOf(e.Grant) != `{"nom":"Seul"}` {
		t.Errorf("name alone: %s", jsonOf(e))
	}
	if e := revokeLine("--account", "boite@example.org"); e.Result != audit.ResultOK || e.Detail != "no grant removed" {
		t.Errorf("nothing: %s", jsonOf(e))
	}
	// A grant of the account written under the address it had before a rename: found by the
	// account's identifier.
	s, _ := grant.Open(state)
	terms := grant.Terms{Account: "acct-1", Address: "ancienne@example.org", Name: "Ailleurs", Scopes: one.Scopes, Caps: grant.DefaultCaps}
	_, before, err := s.Create(terms, []byte("x"), grant.Span(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	d.asps["MCP — Ailleurs"] = "mdp-ailleurs-9"
	if e := revokeLine("--account", "boite@example.org", "--name", "Ailleurs"); e.Result != audit.ResultOK ||
		e.Detail != "file removed; revoked in the account" || jsonOf(e.Account) != `{"id":"acct-1","adresse":"boite@example.org"}` ||
		jsonOf(e.Grant) != `{"id":"`+before.ID+`","nom":"Ailleurs"}` {
		t.Errorf("renamed: %s", jsonOf(e))
	}
	// The core and the mailbox disagree on autre@: the grant of the account the login opens still
	// uses the name.
	terms.Name = "Garde"
	_, other, err := s.Create(terms, []byte("x"), grant.Span(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	d.set(func() { d.aliases, d.asps["MCP — Garde"] = append(d.aliases, "autre@example.org"), "mdp-garde-9" })
	if e := revokeLine("--account", "autre@example.org", "--name", "Garde"); e.Result != audit.ResultError ||
		e.Detail != "no file; not revoked, the grant "+other.ID+" still uses it" {
		t.Errorf("held: %s", jsonOf(e))
	}
}

// A door that cannot be written: close says so in its line, open in its result, each an error after
// what it was, on the domain as the door writes it. A domain or an address that is none is a usage
// error, before the log: no line.
func TestTrailDoorFails(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	before := len(trailOf(t, state))
	for _, args := range [][]string{{"open", "--domain", "pas un domaine"}, {"close", "--account", "pas une adresse"}} {
		if r := play(t, nil, append([]string{"mcp", args[0], "-config", cfg}, args[1:]...)...); r.code == exitOK {
			t.Fatalf("%v: %d", args, r.code)
		}
	}
	if n := len(trailOf(t, state)); n != before {
		t.Fatalf("%d lines for a usage error", n-before)
	}
	if r := play(t, nil, "mcp", "close", "-config", cfg, "--account", "Boite@Example.ORG"); r.code != exitOK {
		t.Fatalf("close an account: %d %q", r.code, r.errOut)
	}
	if e := actsOf(trailOf(t, state), audit.ActionDoor); jsonOf(e[len(e)-1].Target) != `{"type":"account","nom":"boite@example.org"}` {
		t.Fatalf("close an account: %s", jsonOf(e[len(e)-1]))
	}
	for _, c := range []struct {
		name   string
		asRoot bool
		jam    func(t *testing.T)
		why    string
	}{
		// The lock a directory: the door is not changed, root included.
		{"lock not taken", true, func(t *testing.T) { lockedOut(t, state) }, "lock: is a directory"},
		// The door read, then not written: its temporary file is refused.
		{"door not written", false, func(t *testing.T) {
			if err := os.Chmod(state, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(state, 0o700) })
		}, "openat .tmp-"}, // the store's temporary file, named under its directory
	} {
		t.Run(c.name, func(t *testing.T) {
			if !c.asRoot && os.Geteuid() == 0 {
				t.Skip("root writes in a directory it cannot write; the lock's case covers root")
			}
			before := len(actsOf(trailOf(t, state), audit.ActionDoor))
			c.jam(t)
			for _, verb := range []string{"close", "open"} {
				if r := play(t, nil, "mcp", verb, "-config", cfg, "--domain", "Other.ORG"); r.code != exitRefused || r.out != "" {
					t.Fatalf("%s: %d %q %q", verb, r.code, r.out, r.errOut)
				}
			}
			lines := actsOf(trailOf(t, state), audit.ActionDoor)[before:]
			target := `{"type":"domain","nom":"other.org"}`
			if len(lines) != 3 {
				t.Fatalf("%d lines", len(lines))
			}
			closed, open, opened := lines[0], lines[1], lines[2]
			if closed.Phase != "" || closed.Result != audit.ResultError || jsonOf(closed.Target) != target ||
				!strings.HasPrefix(closed.Detail, "closing: ") || strings.Contains(closed.Detail, "door:") || !strings.Contains(closed.Detail, c.why) {
				t.Errorf("closed: %s", jsonOf(closed))
			}
			if open.Phase != audit.PhaseIntention || open.Detail != "opening; no shares, 365 days at most" || opened.ID != open.ID || opened.Result != audit.ResultError ||
				jsonOf(opened.Target) != target || opened.Detail == "" || strings.HasPrefix(opened.Detail, ": ") ||
				strings.Contains(opened.Detail, "door:") || !strings.Contains(opened.Detail, c.why) {
				t.Errorf("open: %s\n%s", jsonOf(open), jsonOf(opened))
			}
		})
	}
}

// The result line of an act that opens says how long the act took; its intention, nothing.
// The first change of a door of the first format writes, in its line, the accounts that door opened
// one by one, which no longer open: once rewritten, the door no longer has them. The next change
// does not name them again.
func TestTrailDoorFirstFormat(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	const v1 = `{"domains":["example.org"],"accounts":["seul@ailleurs.example"],"accounts_by_id":[{"id":"acct-s","address":"solo@ailleurs.example"}]}`
	const named = "; first-format door rewritten, opened one by one and no longer open: seul@ailleurs.example, solo@ailleurs.example [account acct-s]"
	door := filepath.Join(state, "door.json")
	if err := os.WriteFile(door, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if r := play(t, nil, "mcp", "open", "-config", cfg, "--domain", "autre.example"); r.code != exitOK {
			t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
		}
	}
	lines := actsOf(trailOf(t, state), audit.ActionDoor)
	first, second := lines[len(lines)-3], lines[len(lines)-1]
	if first.Phase != audit.PhaseResult || !strings.HasSuffix(first.Detail, named) ||
		second.Phase != audit.PhaseResult || strings.Contains(second.Detail, "first-format door") {
		t.Fatalf("audit %s\n%s", jsonOf(first), jsonOf(second))
	}
	// A closure names them as well, in its one line.
	if err := os.WriteFile(door, []byte(v1), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := play(t, nil, "mcp", "close", "-config", cfg, "--domain", "example.org"); r.code != exitOK {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	lines = actsOf(trailOf(t, state), audit.ActionDoor)
	if last := lines[len(lines)-1]; last.Result != audit.ResultOK || !strings.HasSuffix(last.Detail, named) {
		t.Fatalf("audit %s", jsonOf(last))
	}
}

func TestTrailDuration(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	term := typing()
	term.onShow = func() { time.Sleep(30 * time.Millisecond) }
	r := play(t, term, "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
	lines := actsOf(trailOf(t, state), audit.ActionGrant)
	if r.code != exitOK || len(lines) != 2 || lines[0].DurationMS != 0 || lines[1].DurationMS < 30 {
		t.Fatalf("%d %q %v", r.code, r.errOut, lines)
	}
}

// Every line of an act that closes is written, even after one that fails; the first failure is the
// one returned.
func TestRecordAll(t *testing.T) {
	var tried []string
	fail := map[string]error{"b": errors.New("b"), "c": errors.New("c")}
	err := recordAll(func(e audit.Event) error {
		tried = append(tried, e.Detail)
		return fail[e.Detail]
	}, []audit.Event{{Detail: "a"}, {Detail: "b"}, {Detail: "c"}, {Detail: "d"}})
	if err != fail["b"] || strings.Join(tried, "") != "abcd" {
		t.Fatalf("%v %v", err, tried)
	}
}

// The unix user: the real uid and its name; SUDO_USER as declared, bounded.
func TestWhoRuns(t *testing.T) {
	t.Setenv("SUDO_USER", "")
	if a := whoRuns(); *a != runner(t, "") {
		t.Fatalf("%+v", a)
	}
	t.Setenv("SUDO_USER", strings.Repeat("é", 200))
	if a := whoRuns(); a.SudoUser != strings.Repeat("é", 128) || a.ID != strconv.Itoa(os.Getuid()) {
		t.Fatalf("%d bytes", len(a.SudoUser))
	}
}

// Without journald, the command says so once, and the file has the line; when the copy fails after
// it began, that is said, and the file has the line too.
func TestTrailJournald(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	// A cleanup, not a defer: journald's own cleanup below restores the path it found, and runs
	// before this one.
	t.Cleanup(func(s string) func() { return func() { journalSocket = s } }(journalSocket))
	journalSocket = filepath.Join(t.TempDir(), "none")
	r := play(t, nil, "mcp", "close", "-config", cfg, "--domain", "example.org")
	if r.code != exitOK || !strings.HasPrefix(r.errOut, "journal d'audit : pas de copie dans journald (") ||
		!strings.HasSuffix(r.errOut, ") ; "+auditPath(state)+" garde les lignes\n") || strings.Count(r.errOut, "\n") != 1 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	if lines := actsOf(trailOf(t, state), audit.ActionDoor); len(lines) != 3 || lines[2].Detail != "closing; door: closed to all" {
		t.Fatalf("%v", lines)
	}

	jd := journald(t)
	defer func(f func()) { afterIntention = f }(afterIntention)
	afterIntention = func() { jd.Close() }
	r = play(t, nil, "mcp", "open", "-config", cfg, "--domain", "example.org")
	if r.code != exitOK || strings.Count(r.errOut, `level=ERROR msg="audit: copy to journald failed"`) != 1 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	if lines := actsOf(trailOf(t, state), audit.ActionDoor); len(lines) != 5 || lines[4].Result != audit.ResultOK {
		t.Fatalf("%v", lines)
	}
}

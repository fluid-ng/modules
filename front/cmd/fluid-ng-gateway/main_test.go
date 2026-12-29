// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

var tokenRE = regexp.MustCompile(`zcsng_mcp_[0-9a-f]{32}_[A-Za-z0-9_-]{43}`)

// checkNoSecret: the password, the code, the application passwords and the token appear neither in
// what the command printed, nor in the state directory, where the application password is sealed,
// nor in the audit log.
func checkNoSecret(t *testing.T, r result, d *mailboxd, state string, extra ...string) {
	t.Helper()
	secrets := append([]string{mboxPassword, mboxCode}, extra...)
	for _, p := range d.appPasswords() {
		secrets = append(secrets, p)
	}
	if r.term != nil {
		for _, tok := range tokenRE.FindAllString(r.term.shown.String(), -1) {
			secrets = append(secrets, tok, tok[len("zcsng_mcp_")+33:])
		}
	}
	var files []string
	filepath.WalkDir(state, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			raw, _ := os.ReadFile(path)
			files = append(files, string(raw))
		}
		return nil
	})
	if raw, err := os.ReadFile(filepath.Join(filepath.Dir(state), "audit.jsonl")); err == nil {
		files = append(files, string(raw))
	}
	for _, s := range secrets {
		for where, text := range map[string]string{"out": r.out, "errOut": r.errOut, "files": strings.Join(files, "\n")} {
			if s != "" && leaked(text, s) {
				t.Errorf("a secret in %s", where)
			}
		}
	}
}

func grants(t *testing.T, state string) []*grant.Grant {
	t.Helper()
	s, err := grant.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	all, problems, err := s.List()
	if err != nil || len(problems) > 0 {
		t.Fatalf("%v %v", problems, err)
	}
	return all
}

// lockedOut puts a directory where the store's lock is: every change to the store then fails, root
// included (EISDIR), while its reads go on. unlocked undoes it, and so does the end of the test. It
// fails the test without stopping it, so a hook of the fake mailboxd may call it.
func lockedOut(t *testing.T, state string) {
	t.Helper()
	// The lock is put back as it was: a store whose lock is missing would make it at its next change,
	// and fail there instead, in a directory it cannot write.
	lock := filepath.Join(state, "lock")
	if f, err := os.OpenFile(lock, os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		f.Close()
	}
	dirInstead(t, lock)
}

// unlocked gives the store its lock back.
func unlocked(state string) { putBack(filepath.Join(state, "lock")) }

// notADir puts a regular file where the directory dir is: whatever goes through it then fails, root
// included (ENOTDIR). putBack undoes it, and so does the end of the test. Called again, it does
// nothing. It fails the test without stopping it, so a hook of the fake mailboxd may call it.
func notADir(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Lstat(dir + ".aside"); err == nil {
		return
	}
	t.Cleanup(func() { putBack(dir) })
	if err := os.Rename(dir, dir+".aside"); err != nil {
		t.Error(err)
		return
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Error(err)
	}
}

// dirInstead puts an empty directory where the file path is: opening it to write then fails, root
// included (EISDIR). putBack undoes it, and so does the end of the test. Called again, it does
// nothing. It fails the test without stopping it, so a hook may call it.
func dirInstead(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path + ".aside"); err == nil {
		return
	}
	t.Cleanup(func() { putBack(path) })
	if err := os.Rename(path, path+".aside"); err != nil {
		t.Error(err)
		return
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Error(err)
	}
}

// putBack puts back what notADir or dirInstead moved aside.
func putBack(path string) {
	if _, err := os.Lstat(path + ".aside"); err != nil {
		return
	}
	os.Remove(path)
	os.Rename(path+".aside", path)
}

// named finds the grant of this address and name.
func named(t *testing.T, state, address, name string) *grant.Grant {
	t.Helper()
	for _, g := range grants(t, state) {
		if g.Address == address && g.Name == name {
			return g
		}
	}
	t.Fatalf("no grant « %s » for %s", name, address)
	return nil
}

func TestGrant(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	before := time.Now().UTC().Truncate(time.Second)
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "Boite@Example.ORG", "--name", "Claude",
		"--folder", "Inbox", "--exclude", "/Inbox/Vieux/", "--label", "Projet", "--since", "2026-01-02",
		"--window-days", "30", "--days", "7", "--allowed-from", "192.0.2.7/24", "--scopes", "mail.read, mail.search,mail.read")
	if r.code != exitOK {
		t.Fatalf("%d %s", r.code, r.errOut)
	}
	shown := r.term.shown.String()
	token := tokenRE.FindString(shown)
	if token == "" || strings.Count(shown, token) != 1 || len(tokenRE.FindAllString(shown, -1)) != 1 {
		t.Fatalf("token shown: %q", shown)
	}
	if !strings.Contains(shown, "« Claude » pour boite@example.org") || !strings.Contains(shown, "Fluid-NG ne peut pas le vérifier") {
		t.Fatalf("shown %q", shown)
	}
	if len(r.term.asked) != 2 || !strings.Contains(r.term.asked[0], "boite@example.org") || !strings.Contains(r.term.asked[1], "Code") {
		t.Fatalf("asked %q", r.term.asked)
	}
	if len(r.term.given) != 2 || !r.term.cleared() {
		t.Fatal("the password or the code is not cleared")
	}
	s, _ := grant.Open(state)
	g, tok, err := s.Check(token, netip.MustParseAddr("192.0.2.200"))
	if err != nil {
		t.Fatal(err)
	}
	want := grant.Terms{Account: "acct-1", Address: "boite@example.org", Name: "Claude",
		Scopes: []tools.Scope{tools.ScopeRead, tools.ScopeSearch},
		Perimeter: perimeter.Perimeter{Folders: []string{"2"}, Exclude: []string{"258"}, TagID: "64",
			Since: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Window: 30 * day},
		Caps: grant.DefaultCaps, AllowedFrom: "192.0.2.0/24", PasswordChanged: "20261114095501.042Z", Created: g.Created}
	got, _ := json.Marshal(g.Terms)
	expected, _ := json.Marshal(want)
	if !bytes.Equal(got, expected) {
		t.Fatalf("terms\n%s\n%s", got, expected)
	}
	if g.Created.Before(before) || !g.Expires.Equal(g.Created.Add(7*day)) {
		t.Fatalf("dates %v %v", g.Created, g.Expires)
	}
	if _, _, err := s.Check(token, netip.MustParseAddr("198.51.100.1")); !errors.Is(err, grant.ErrRefused) {
		t.Fatal("the allowed network is not kept")
	}
	pw, err := s.Password(g, tok)
	asps := d.appPasswords()
	if err != nil || len(asps) != 1 || string(pw) != asps["MCP — Claude"] {
		t.Fatalf("sealed %v, %d application passwords", err, len(asps))
	}
	if live := d.live(); len(live) != 0 {
		t.Fatalf("tokens not ended: %v", live)
	}
	calls := d.callList()
	if !slices.Equal(calls, []string{"Auth", "Auth", "GetInfo", "GetInfo", "GetFolder", "GetTag", "GetAppSpecificPasswords",
		"CreateAppSpecificPassword", "Auth@7073", "GetInfo", "EndSession", "EndSession"}) {
		t.Fatalf("calls %v", calls)
	}
	if !strings.Contains(r.out, "autorisation "+g.ID+" : boite@example.org, « Claude », jusqu'au ") || r.errOut != "" {
		t.Fatalf("out %q, errOut %q", r.out, r.errOut)
	}
	checkNoSecret(t, r, d, state)

	// The whole mailbox, by default, with both scopes.
	r = play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Autre")
	if r.code != exitOK {
		t.Fatalf("%d %s", r.code, r.errOut)
	}
	other := named(t, state, "boite@example.org", "Autre")
	if len(other.Scopes) != 2 || other.Perimeter.Folders != nil || other.Perimeter.TagID != "" || other.AllowedFrom != "" ||
		!other.Expires.Equal(other.Created.Add(grant.DefaultLifetime)) {
		t.Fatalf("defaults %+v", other.Terms)
	}
	checkNoSecret(t, r, d, state)
}

// An account that gives no date of its last password change makes a grant that seals none: its
// logins compare that none, and a date the account gives later ends the grant.
func TestGrantWithoutPasswordDate(t *testing.T) {
	d := newMailboxd(t)
	d.pwDate = ""
	cfg, state := setup(t, d)
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
	if r.code != exitOK {
		t.Fatalf("%d %s", r.code, r.errOut)
	}
	if g := named(t, state, "boite@example.org", "Claude"); g.PasswordChanged != "" {
		t.Fatalf("sealed %q", g.PasswordChanged)
	}
	checkNoSecret(t, r, d, state)
}

// Whatever the command can refuse without Zimbra, it refuses before it asks anything of Zimbra, and
// before it asks for the password.
func TestGrantRefusesBeforeZimbra(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude"); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	calls := len(d.callList())
	base := []string{"mcp", "grant", "-config", cfg}
	for _, c := range []struct {
		args []string
		code int
		says string
		term *fakeTerm
	}{
		{[]string{"--account", "x@example.net", "--name", "Claude"}, exitRefused, "la porte est fermée pour x@example.net", typing()},
		{[]string{"--account", "BOITE@example.org", "--name", "Claude"}, exitRefused, "déjà une autorisation « Claude »", typing()},
		{[]string{"--account", "boite@example.org", "--name", "Neuve"}, exitRefused, "pas de terminal", nil},
		{[]string{"--account", "boite@example.org"}, exitUsage, "obligatoires", typing()},
		{[]string{"--name", "Claude"}, exitUsage, "obligatoires", typing()},
		{[]string{"--account", "boite", "--name", "N"}, exitUsage, "--account", typing()},
		{[]string{"--account", "boite@example.org", "--name", " N"}, exitUsage, "invalid", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--since", "2026-13-01"}, exitUsage, "--since", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--window-days", "-1"}, exitUsage, "--window-days", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--window-days", "36501"}, exitUsage, "--window-days", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--days", "0"}, exitUsage, "--days", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--days", "366"}, exitUsage, "--days", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--scopes", "mail.send"}, exitUsage, "scope", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--scopes", " , "}, exitUsage, "no scope", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--allowed-from", "192.0.2.0/33"}, exitUsage, "invalid", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--folder", "/"}, exitUsage, "vide", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--exclude", ""}, exitUsage, "vide", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "en-trop"}, exitUsage, "en trop", typing()},
		{[]string{"--account", "boite@example.org", "--name", "N", "--inconnu"}, exitUsage, "inconnu", typing()},
	} {
		r := play(t, c.term, append(slices.Clone(base), c.args...)...)
		if r.code != c.code || !strings.Contains(r.errOut, c.says) {
			t.Errorf("%v: %d %q", c.args, r.code, r.errOut)
		}
		if c.term != nil && len(c.term.asked) != 0 {
			t.Errorf("%v: asked %q", c.args, c.term.asked)
		}
		if n := len(d.callList()); n != calls {
			t.Errorf("%v: Zimbra was asked", c.args)
			calls = n
		}
	}
	// A file of the store that cannot be read could be a grant of that name.
	os.WriteFile(filepath.Join(state, "grants", strings.Repeat("a", 32)+".json"), []byte("{"), 0o600)
	if r := play(t, typing(), append(slices.Clone(base), "--account", "boite@example.org", "--name", "Neuve")...); r.code != exitRefused ||
		!strings.Contains(r.errOut, "illisible") || len(d.callList()) != calls {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	// Without soap in the configuration.
	raw, _ := os.ReadFile(cfg)
	var c config
	json.Unmarshal(raw, &c)
	c.SOAP = ""
	raw, _ = json.Marshal(c)
	os.WriteFile(cfg, raw, 0o600)
	if r := play(t, typing(), append(slices.Clone(base), "--account", "boite@example.org", "--name", "N")...); r.code != exitRefused ||
		!strings.Contains(r.errOut, "soap manque") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
}

// Every refusal that comes from the mailbox leaves no application password behind, no session open,
// and no grant written.
func TestGrantRefusedByTheMailbox(t *testing.T) {
	for _, c := range []struct {
		name  string
		args  []string
		setup func(d *mailboxd, state string, term *fakeTerm)
		says  string
	}{
		{"no second factor", nil, func(d *mailboxd, _ string, _ *fakeTerm) { d.twoFactor = false }, "n'a pas la double authentification"},
		{"wrong password", nil, func(_ *mailboxd, _ string, f *fakeTerm) { f.answers[0] = "faux" }, "fluid-ng-gateway : mot de passe refusé pour boite@example.org\n"},
		{"password fails otherwise", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.hooks["Auth"] = func(map[string]any) string { return "service.FAILURE" }
		}, "fluid-ng-gateway : connexion de boite@example.org : "},
		{"wrong code", nil, func(_ *mailboxd, _ string, f *fakeTerm) { f.answers[1] = "000000" }, "code refusé"},
		{"no code typed", nil, func(_ *mailboxd, _ string, f *fakeTerm) { f.answers = f.answers[:1] }, "saisie interrompue"},
		{"nothing typed", nil, func(_ *mailboxd, _ string, f *fakeTerm) { f.answers = nil }, "saisie interrompue"},
		{"unknown account", []string{"--account", "autre@example.org"}, func(_ *mailboxd, state string, _ *fakeTerm) {
			activate(t, state, "acct-2", "autre@example.org")
		}, "fluid-ng-gateway : mot de passe refusé pour autre@example.org\n"},
		{"label absent", []string{"--label", "projet"}, nil, "pas d'étiquette « projet »"},
		{"label of two", []string{"--label", "Projet"}, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.tags = append(d.tags, map[string]any{"id": "70", "name": "Projet"})
		}, "étiquettes"},
		{"label not searchable", []string{"--label", `cité "x"`}, nil, "renommez-la"},
		{"folder absent", []string{"--folder", "Inbox/Rien"}, nil, "pas de dossier « Inbox/Rien »"},
		{"folder of another case", []string{"--folder", "inbox"}, nil, "pas de dossier « inbox »"},
		{"folder twice in the tree", []string{"--folder", "Sent"}, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.root["folder"] = append(d.root["folder"].([]any), map[string]any{"id": "600", "name": "Sent", "view": "message"})
		}, "plusieurs dossiers"},
		{"trash", []string{"--folder", "Trash"}, nil, "« Trash » n'entre pas"},
		{"junk", []string{"--folder", "Inbox", "--folder", "Junk"}, nil, "« Junk » n'entre pas"},
		{"mounted share", []string{"--folder", "Partage"}, nil, "« Partage » n'entre pas"},
		{"contacts", []string{"--folder", "Contacts"}, nil, "« Contacts » n'entre pas"},
		{"excluded", []string{"--folder", "Inbox/Vieux", "--exclude", "Inbox"}, nil, "« Inbox/Vieux » n'entre pas"},
		{"exclusion absent", []string{"--exclude", "Rien"}, nil, "pas de dossier « Rien »"},
		{"nothing left", []string{"--exclude", "Inbox", "--exclude", "Sent"}, nil, "aucun dossier"},
		{"too many", nil, func(d *mailboxd, _ string, _ *fakeTerm) { d.limit = 0 }, "nombre de mots de passe d'application"},
		{"refused on the authentication port", nil, func(d *mailboxd, _ string, _ *fakeTerm) { d.refuseMTA = true }, "ne s'ouvre pas sur le port"},
		{"another account on the authentication port", nil, func(d *mailboxd, _ string, _ *fakeTerm) { d.mtaAccount = "acct-2" }, "n'ouvre pas la boîte"},
		{"token not shown", nil, func(_ *mailboxd, _ string, f *fakeTerm) { f.showErr = errors.New("terminal fermé") }, "l'autorisation est retirée"},
		{"door closed meanwhile", nil, func(d *mailboxd, state string, _ *fakeTerm) {
			d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string {
				s, _ := grant.Open(state)
				s.CloseAccount("acct-1", "boite@example.org")
				return ""
			}
		}, "la porte s'est fermée"},
		{"name taken meanwhile", nil, func(d *mailboxd, state string, _ *fakeTerm) {
			d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string {
				s, _ := grant.Open(state)
				terms := grant.Terms{Account: "acct-1", Address: "ailleurs@example.org", Name: "Claude",
					Scopes: []tools.Scope{tools.ScopeRead}, Caps: grant.DefaultCaps}
				if _, _, err := s.Create(terms, []byte("x"), grant.Span(time.Hour)); err != nil {
					d.t.Error(err)
				}
				return ""
			}
		}, "pendant la commande"},
		{"session lost", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.hooks["GetFolder"] = func(map[string]any) string { return "service.AUTH_EXPIRED" }
		}, "dossiers"},
		{"account without identifier", nil, func(d *mailboxd, _ string, _ *fakeTerm) { d.id = "" }, "sans identifiant"},
		{"account of an unreadable address", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.hooks["GetInfo"] = func(map[string]any) string { d.name = "illisible"; return "" }
		}, "d'adresse illisible"},
		// An identifier the store refuses is never active: the door refuses it, before Zimbra.
		{"identifier the store refuses", nil, func(d *mailboxd, _ string, _ *fakeTerm) { d.id = "a b" }, "la porte est fermée pour boite@example.org"},
		{"door unreadable before the account is known", nil, func(d *mailboxd, state string, _ *fakeTerm) {
			d.hooks["GetInfo"] = func(map[string]any) string {
				os.WriteFile(filepath.Join(state, "door.json"), []byte("{"), 0o600)
				return ""
			}
		}, "porte illisible"},
		{"door unreadable once the password is made", nil, func(d *mailboxd, state string, _ *fakeTerm) {
			d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string {
				os.WriteFile(filepath.Join(state, "door.json"), []byte("{"), 0o600)
				return ""
			}
		}, "écriture de l'autorisation"},
		{"GetInfo fails", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.hooks["GetInfo"] = func(map[string]any) string { return "service.FAILURE" }
		}, "GetInfo"},
		{"mailbox not opened", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.hooks["GetInfo"] = func(body map[string]any) string {
				if body["sections"] == "prefs,attrs" {
					return "service.FAILURE"
				}
				return ""
			}
		}, "ouverture de la boîte"},
		{"code fails otherwise", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.hooks["Auth"] = func(body map[string]any) string {
				if body["twoFactorCode"] != nil {
					return "service.FAILURE"
				}
				return ""
			}
		}, "fluid-ng-gateway : code : "},
		// Created, its answer lost: nothing says it is this command's. Fresh, it may be another
		// request's, and is left; older, by mailboxd's clock, it is revoked.
		{"created, answer lost", nil, func(d *mailboxd, _ string, _ *fakeTerm) { d.createThenFail = true },
			"« MCP — Claude » a peut-être été créé, et n'est pas retiré : il peut être celui d'une autre demande. " +
				"Inutilisable, puisque personne n'en a la valeur, il sera retiré de lui-même, passé dix minutes, " +
				"par une prochaine demande de ce nom ou à une prochaine visite de Réglages › Sécurité dans le webmail\n"},
		{"created, answer lost, mailboxd's clock behind", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.createThenFail, d.stamp = true, time.Now().Add(-issue.Fresh-time.Minute).UnixMilli()
		}, "« MCP — Claude » est retiré du compte"},
		{"created, answer lost, list fails", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.createThenFail = true
			n := 0
			d.hooks["GetAppSpecificPasswords"] = func(map[string]any) string {
				if n++; n == 2 {
					delete(d.asps, "MCP — Claude") // what the administrator does, told so
					return "service.FAILURE"
				}
				return ""
			}
		}, "« MCP — Claude » a peut-être été créé"},
		{"creation fails", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string { return "service.FAILURE" }
		}, "création de « MCP — Claude »"},
		// The domain's ceiling is checked before the application password is created.
		{"over the ceiling", []string{"--days", "30"}, func(_ *mailboxd, state string, _ *fakeTerm) {
			s, err := grant.Open(state)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := s.ChangePolicy("example.org", func(p grant.Policy) grant.Policy { p.MaxDays = 7; return p }); err != nil {
				t.Fatal(err)
			}
		}, "fluid-ng-gateway : la durée dépasse le plafond du domaine de boite@example.org\n"},
		// The date of the last password change is sealed as the account gives it: one of another
		// form refuses the grant before the application password is created.
		{"password date of another form", nil, func(d *mailboxd, _ string, _ *fakeTerm) { d.pwDate = "2026-11-14T09:55:01Z" },
			"fluid-ng-gateway : la date du dernier changement de mot de passe de boite@example.org a une forme inattendue : " +
				"changez le mot de passe du compte, puis recommencez\n"},
		// The proof reads it again with the application password, as each login of the grant will.
		{"password changed meanwhile", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string { d.pwDate = "20261120134354.566Z"; return "" }
		}, "le mot de passe de boite@example.org a changé pendant la commande"},
		// None is a value as well: an account that gave none, and gives one at the proof, changed.
		{"password date appeared meanwhile", nil, func(d *mailboxd, _ string, _ *fakeTerm) {
			d.pwDate = ""
			d.hooks["CreateAppSpecificPassword"] = func(map[string]any) string { d.pwDate = "20261120134354.566Z"; return "" }
		}, "le mot de passe de boite@example.org a changé pendant la commande"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			term := typing()
			if c.setup != nil {
				c.setup(d, state, term)
			}
			args := append([]string{"mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude"}, c.args...)
			r := play(t, term, args...)
			if r.code != exitRefused || !strings.Contains(r.errOut, c.says) {
				t.Fatalf("%d %q", r.code, r.errOut)
			}
			// What is left goes of itself: nobody is asked to remove it by hand.
			if strings.Contains(r.errOut, "a peut-être été créé, et n'est pas retiré") && strings.Contains(r.errOut, "retirez-le") {
				t.Fatalf("asked to remove it by hand: %q", r.errOut)
			}
			if asps := d.appPasswords(); c.name == "created, answer lost" {
				if len(asps) != 1 || asps["MCP — Claude"] == "" {
					t.Fatalf("not left: %v", asps)
				}
			} else if len(asps) != 0 {
				t.Fatalf("application passwords left: %v", slices.Collect(func(yield func(string) bool) {
					for k := range asps {
						yield(k)
					}
				}))
			}
			if live := d.live(); len(live) != 0 {
				t.Fatalf("tokens not ended: %v", live)
			}
			if (c.name == "identifier the store refuses" || c.name == "over the ceiling" || c.name == "password date of another form") &&
				slices.Contains(d.callList(), "CreateAppSpecificPassword") {
				t.Fatal("terms the store refuses reached Zimbra")
			}
			// Nothing created, nothing to revoke: the list says so, and the command says nothing of it.
			if c.name == "creation fails" && (slices.Contains(d.callList(), "RevokeAppSpecificPassword") || strings.Contains(r.errOut, "retiré du compte")) {
				t.Fatalf("revoked what was never created: %q", r.errOut)
			}
			for _, g := range grants(t, state) {
				if g.Address == "boite@example.org" {
					t.Fatalf("a grant written: %+v", g)
				}
			}
			if tokenRE.MatchString(r.term.shown.String()) && c.name != "token not shown" {
				t.Fatal("a token shown")
			}
			if !r.term.cleared() {
				t.Fatal("the password or the code is not cleared")
			}
			checkNoSecret(t, r, d, state)
		})
	}
}

// An application password of the grant's name, without a grant, is what an earlier grant left: it
// is revoked, and the new one takes the name.
func TestGrantRevokesWhatIsLeft(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	d.asps["MCP — Claude"] = "ancien-mot-de-passe"
	d.created["MCP — Claude"] = time.Now().Add(-issue.Fresh - 10*time.Second).UnixMilli()
	d.asps["Thunderbird"] = "autre-mot-de-passe"
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
	if r.code != exitOK || !strings.Contains(r.out, "« MCP — Claude », laissé par une autorisation retirée, est révoqué") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	asps := d.appPasswords()
	if asps["MCP — Claude"] == "ancien-mot-de-passe" || asps["MCP — Claude"] == "" || asps["Thunderbird"] != "autre-mot-de-passe" {
		t.Fatal("not replaced")
	}
	checkNoSecret(t, r, d, state, "ancien-mot-de-passe")
}

// An application password « MCP — <name> » that no grant holds, created less than ten minutes ago, or
// at a date the list does not give or that is still to come, may be another request's, in the
// middle of its writing (the webmail, another command): it is left as it is, and the grant refused
// before anything is created.
func TestGrantLeavesAFreshLeftover(t *testing.T) {
	for name, created := range map[string]int64{
		"fresh":   time.Now().Add(-issue.Fresh + 10*time.Second).UnixMilli(),
		"no date": -1,
		"to come": time.Now().Add(time.Hour).UnixMilli(),
	} {
		t.Run(name, func(t *testing.T) {
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			d.asps["MCP — Claude"] = "celui-d-une-autre-demande"
			d.created["MCP — Claude"] = created
			r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
			if r.code != exitRefused || !strings.Contains(r.errOut, "« MCP — Claude », sans autorisation, a moins de dix minutes : "+
				"une autre demande l'écrit peut-être ; réessayez dans dix minutes, ou choisissez un autre nom\n") {
				t.Fatalf("%d %q", r.code, r.errOut)
			}
			if asps := d.appPasswords(); len(asps) != 1 || asps["MCP — Claude"] != "celui-d-une-autre-demande" {
				t.Fatalf("touched: %v", asps)
			}
			for _, call := range d.callList() {
				if call == "CreateAppSpecificPassword" || call == "RevokeAppSpecificPassword" {
					t.Fatalf("%s: %v", call, d.callList())
				}
			}
			if len(grants(t, state)) != 0 || len(d.live()) != 0 {
				t.Fatalf("left: %v %v", grants(t, state), d.live())
			}
		})
	}
}

// A creation whose answer was lost leaves « MCP — <name> »: the same name asked again at once is
// refused, told to wait or to choose another name, and leaves it; another name is granted.
func TestGrantAfterALeftover(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	d.createThenFail = true
	grantAs := func(name string) result {
		return play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", name)
	}
	if r := grantAs("Claude"); r.code != exitRefused || !strings.Contains(r.errOut, "a peut-être été créé, et n'est pas retiré") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	d.createThenFail = false
	left := d.appPasswords()["MCP — Claude"]
	if left == "" {
		t.Fatal("not left")
	}
	r := grantAs("Claude")
	if r.code != exitRefused || !strings.Contains(r.errOut, "a moins de dix minutes : une autre demande l'écrit peut-être ; "+
		"réessayez dans dix minutes, ou choisissez un autre nom") {
		t.Fatalf("same name: %d %q", r.code, r.errOut)
	}
	if d.appPasswords()["MCP — Claude"] != left || len(grants(t, state)) != 0 {
		t.Fatalf("the same name touched: %v %v", d.appPasswords(), grants(t, state))
	}
	if r := grantAs("Autre"); r.code != exitOK {
		t.Fatalf("another name: %d %q", r.code, r.errOut)
	}
	asps, all := d.appPasswords(), grants(t, state)
	if len(all) != 1 || all[0].Name != "Autre" || asps["MCP — Claude"] != left || asps["MCP — Autre"] == "" {
		t.Fatalf("another name: %v %+v", asps, all)
	}
	if live := d.live(); len(live) != 0 {
		t.Fatalf("tokens not ended: %v", live)
	}
}

// A grant of that name for the same account under another address is found once the account is
// known: nothing is created, and its application password is left alone.
func TestGrantSeesTheAccountUnderAnotherAddress(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	s, _ := grant.Open(state)
	terms := grant.Terms{Account: "acct-1", Address: "ancienne@example.org", Name: "Claude", Scopes: []tools.Scope{tools.ScopeRead}, Caps: grant.DefaultCaps}
	if _, _, err := s.Create(terms, []byte("x"), grant.Span(time.Hour)); err != nil {
		t.Fatal(err)
	}
	d.asps["MCP — Claude"] = "celui-de-l-autorisation"
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
	if r.code != exitRefused || !strings.Contains(r.errOut, "ancienne@example.org a déjà une autorisation « Claude »") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	if d.appPasswords()["MCP — Claude"] != "celui-de-l-autorisation" || slices.Contains(d.callList(), "CreateAppSpecificPassword") {
		t.Fatal("the grant's application password was touched")
	}
	if len(d.live()) != 0 {
		t.Fatal("session not ended")
	}
}

// Logged in by another of its addresses, the account is granted under its own, and the door is
// checked for that one.
func TestGrantByAnotherAddress(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	d.set(func() { d.aliases = []string{"alias@example.org"} })
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "alias@example.org", "--name", "Claude")
	if r.code != exitOK || !strings.Contains(r.out, "alias@example.org est une autre adresse de boite@example.org") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if all := grants(t, state); len(all) != 1 || all[0].Address != "boite@example.org" {
		t.Fatalf("%+v", all)
	}
	d.set(func() { d.name = "boite@ferme.example" })
	r = play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "alias@example.org", "--name", "Autre")
	if r.code != exitRefused || !strings.Contains(r.errOut, "la porte est fermée pour boite@ferme.example") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	if len(d.appPasswords()) != 1 || len(d.live()) != 0 {
		t.Fatal("something left")
	}
}

func TestAdminCommands(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	cmd := func(args ...string) result {
		t.Helper()
		return play(t, nil, append([]string{"mcp", args[0], "-config", cfg}, args[1:]...)...)
	}
	r := cmd("list")
	if r.code != exitOK || r.out != "porte : domaines ouverts : example.org (sans partages, 365 jours au plus) ; comptes activés : boite@example.org [compte acct-1]\naucune autorisation\n" {
		t.Fatalf("%d %q", r.code, r.out)
	}
	for _, name := range []string{"Un", "Deux"} {
		if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", name,
			"--folder", "Inbox/Projets", "--label", "a,b", "--window-days", "10"); r.code != exitOK {
			t.Fatal(r.errOut)
		}
	}
	// Another account: its own application passwords.
	d.set(func() {
		d.name, d.id, d.asps, d.created = "autre@example.org", "acct-2", map[string]string{}, map[string]int64{}
	})
	activate(t, state, "acct-2", "autre@example.org")
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "autre@example.org", "--name", "Un",
		"--allowed-from", "2001:db8::1/32", "--since", "2026-03-04"); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	if n := len(grants(t, state)); n != 3 {
		t.Fatalf("%d grants", n)
	}
	// all: in the order of the list, the two of boite in the order of their identifiers.
	all := []*grant.Grant{named(t, state, "autre@example.org", "Un"), named(t, state, "boite@example.org", "Un"),
		named(t, state, "boite@example.org", "Deux")}
	if all[1].Perimeter.TagID != "65" {
		t.Fatalf("%+v", all[1].Terms)
	}
	s, _ := grant.Open(state)
	s.MarkDead(all[1].ID, "account.AUTH_FAILED")

	r = cmd("list")
	lines := strings.Split(r.out, "\n")
	if r.code != exitOK || len(lines) != 14 || lines[0] != "porte : domaines ouverts : example.org (sans partages, 365 jours au plus) ; "+
		"comptes activés : autre@example.org [compte acct-2], boite@example.org [compte acct-1]" {
		t.Fatalf("%d %q", r.code, r.out)
	}
	for _, want := range []string{
		all[0].ID + "  autre@example.org  « Un »  vivante",
		"    compte acct-2 ; portées mail.read, mail.search ; périmètre : depuis le 2026-03-04",
		"    accepté depuis 2001:db8::/32 ; plafonds 60 appels par minute, 50000000 octets par jour",
		all[1].ID + "  boite@example.org  « Un »  morte (account.AUTH_FAILED)",
		"    compte acct-1 ; portées mail.read, mail.search ; périmètre : dossiers 257, étiquette 65, 10 derniers jours",
		"    accepté de partout ; plafonds 60 appels par minute, 50000000 octets par jour",
		all[2].ID + "  boite@example.org  « Deux »  vivante",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("no line %q in\n%s", want, r.out)
		}
	}
	if !strings.Contains(r.out, "    créée "+all[2].Created.Format(dateFormat)+" ; fin "+all[2].Expires.Format(dateFormat)+" ; jamais utilisée") {
		t.Errorf("dates:\n%s", r.out)
	}

	// The door.
	// An account named is read in the core, and the door keeps it by its identifier. Closed, it is
	// no longer active, and its grants are revoked, dead or live.
	const org = "example.org (sans partages, 365 jours au plus)"
	const active = " ; comptes activés : autre@example.org [compte acct-2]"
	r = cmd("close", "--account", "Boite@example.org")
	if r.code != exitOK || !strings.Contains(r.out, "porte : domaines ouverts : "+org+active+" ; fermés un par un : boite@example.org [compte acct-1]\n") ||
		!strings.Contains(r.out, "retirée, compte fermé : "+all[1].ID+"  boite@example.org  « Un »\n") ||
		!strings.Contains(r.out, "retirée, compte fermé : "+all[2].ID+"  boite@example.org  « Deux »\n") ||
		!strings.Contains(r.out, "leurs mots de passe d'application « MCP — » restent dans les comptes") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if left := grants(t, state); len(left) != 1 || left[0].ID != all[0].ID {
		t.Fatalf("grants left %+v", left)
	}
	if calls := d.zmprovCallsNow(); !slices.Equal(calls[len(calls)-1], []string{"-l", "ga", "boite@example.org", "zimbraId"}) {
		t.Fatalf("zmprov %q", calls)
	}
	// No account opens alone: open --account lifts a closure, and nothing else.
	r = cmd("open", "--account", "x@ailleurs.example")
	if r.code != exitOK || !strings.Contains(r.out, "x@ailleurs.example n'était pas fermé un par un : rien à rouvrir\n") ||
		!strings.Contains(r.out, "porte : domaines ouverts : "+org+active+" ; fermés un par un : boite@example.org [compte acct-1]\n") ||
		strings.Contains(r.out, "retirée") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	// A domain opens under its policy. The same opening again is nothing; another is refused, and
	// names the command that changes a policy.
	const ailleurs = "ailleurs.example (partages permis, 180 jours au plus)"
	r = cmd("open", "--domain", "Ailleurs.example", "--shares", "--max", "180d")
	if r.code != exitOK || !strings.Contains(r.out, "porte : domaines ouverts : "+ailleurs+", "+org+active+" ; fermés un par un : ") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if r := cmd("open", "--domain", "ailleurs.example", "--max", "180", "--shares"); r.code != exitOK {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	for _, args := range [][]string{{"open", "--domain", "ailleurs.example"}, {"open", "--domain", "ailleurs.example", "--shares"}} {
		if r := cmd(args...); r.code != exitRefused || r.out != "" ||
			r.errOut != "fluid-ng-gateway : ailleurs.example est déjà ouvert, sous une autre politique (partages permis, 180 jours au plus) : "+
				"mcp policy --domain ailleurs.example la change\n" {
			t.Fatalf("%v: %d %q %q", args, r.code, r.out, r.errOut)
		}
	}
	r = cmd("open", "--domain", "example.org")
	if r.code != exitOK || !strings.Contains(r.out, "restent fermés, un par un : boite@example.org") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	// policy changes what it names, and says what was. Withdrawn, the shares revoke the grants of
	// the domain that reach them, and the command names each, with the audit line of its reason.
	activate(t, state, "acct-x", "x@ailleurs.example")
	ss, err := grant.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	_, shared, err := ss.Create(grant.Terms{Account: "acct-x", Address: "x@ailleurs.example", Name: "Partages",
		Scopes: []tools.Scope{tools.ScopeSearch}, Caps: grant.DefaultCaps, Shares: true}, []byte("abcdefghijklmnop"), grant.Span(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	r = cmd("policy", "--domain", "ailleurs.example", "--shares=false")
	if r.code != exitOK || !strings.Contains(r.out, "ailleurs.example : sans partages, 180 jours au plus ; jusqu'ici partages permis, 180 jours au plus\n") ||
		!strings.Contains(r.out, "retirée, le domaine ne propose plus les partages : "+shared.ID+"  x@ailleurs.example  « Partages »\n") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if slices.ContainsFunc(grants(t, state), func(g *grant.Grant) bool { return g.ID == shared.ID }) {
		t.Fatal("the grant reaching the shares stays")
	}
	if !slices.ContainsFunc(trailOf(t, state), func(e audit.Event) bool {
		return e.Code == string(grant.RevokedDomainPolicy) && e.Grant != nil && e.Grant.ID == shared.ID && e.Result == audit.ResultOK
	}) {
		t.Fatal("no audit line of the revocation")
	}
	r = cmd("policy", "--domain", "ailleurs.example", "--max", "30d")
	if r.code != exitOK || !strings.Contains(r.out, "ailleurs.example : sans partages, 30 jours au plus ; jusqu'ici sans partages, 180 jours au plus\n") ||
		!strings.Contains(r.out, "porte : domaines ouverts : ailleurs.example (sans partages, 30 jours au plus), "+org) {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if r := cmd("policy", "--domain", "jamais.example", "--max", "30"); r.code != exitRefused ||
		r.errOut != "fluid-ng-gateway : jamais.example n'est pas ouvert : mcp open --domain jamais.example l'ouvre, avec sa politique\n" {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	// Closing a domain deactivates its accounts, and says so.
	activate(t, state, "acct-x", "x@ailleurs.example")
	r = cmd("close", "--domain", "ailleurs.example")
	if r.code != exitOK || !strings.Contains(r.out, "désactivés aussi : x@ailleurs.example (leur utilisateur réactive le MCP quand le domaine rouvre)\n") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	r = cmd("close", "--domain", "example.org")
	if r.code != exitOK || !strings.Contains(r.out, "désactivés aussi : autre@example.org (") ||
		!strings.Contains(r.out, "porte : fermée pour tous ; fermés un par un : boite@example.org [compte acct-1]\n") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if r := cmd("list"); !strings.HasPrefix(r.out, "porte : fermée pour tous ; fermés un par un") {
		t.Fatalf("%q", r.out)
	}
	for _, args := range [][]string{{"open", "--domain", "a b"}, {"close", "--account", "a"}, {"policy", "--domain", "a b", "--max", "3"}} {
		if r := cmd(args...); r.code != exitRefused {
			t.Errorf("%v: %d", args, r.code)
		}
	}
	for _, args := range [][]string{{"open"}, {"close", "--domain", "a.b", "--account", "a@b.c"}, {"open", "--account", "a@b.c", "--shares"},
		{"open", "--account", "a@b.c", "--max", "30"}, {"open", "--domain", "a.b", "--max", "0"}, {"open", "--domain", "a.b", "--max", "366d"},
		{"open", "--domain", "a.b", "--max", "-3"}, {"open", "--domain", "a.b", "--max", "30j"}, {"open", "--domain", "a.b", "--max", "d"},
		{"policy", "--domain", "a.b"}, {"policy", "--max", "30"}, {"policy", "--domain", "a.b", "--account", "a@b.c", "--max", "3"},
		{"close", "--domain", "a.b", "--shares"}, {"close", "--domain", "a.b", "--max", "30"}} {
		if r := cmd(args...); r.code != exitUsage {
			t.Errorf("%v: %d %q", args, r.code, r.errOut)
		}
	}
	if d, err := grant.Open(state); err != nil {
		t.Fatal(err)
	} else if door, _ := d.Door(); len(door.Domains) != 0 {
		t.Fatalf("a refused command opened: %+v", door)
	}

	// Revocation, of grants written again: the closures above revoked the first ones.
	if _, err := s.OpenDomain("example.org", grant.DefaultPolicy()); err != nil {
		t.Fatal(err)
	}
	s.ReopenAccount("acct-1", "boite@example.org")
	all = nil
	for _, w := range []grant.Terms{{Account: "acct-2", Address: "autre@example.org", Name: "Un"},
		{Account: "acct-1", Address: "boite@example.org", Name: "Un"}, {Account: "acct-1", Address: "boite@example.org", Name: "Deux"}} {
		activate(t, state, w.Account, w.Address)
		w.Scopes, w.Caps = []tools.Scope{tools.ScopeRead}, grant.DefaultCaps
		_, g, err := s.Create(w, []byte("x"), grant.Span(grant.DefaultLifetime))
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, g)
	}
	r = cmd("revoke", "--id", all[1].ID)
	if r.code != exitOK || !strings.Contains(r.out, "retirée : "+all[1].ID+"  boite@example.org  « Un »") ||
		!strings.Contains(r.out, "« MCP — Un » reste dans le compte boite@example.org : ") ||
		!strings.Contains(r.out, " ; mcp revoke --account 'boite@example.org' --name 'Un' --in-account\n") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if r := cmd("revoke", "--id", all[1].ID); r.code != exitRefused || !strings.Contains(r.errOut, "aucune autorisation") || r.out != "" {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	os.WriteFile(filepath.Join(state, "grants", strings.Repeat("b", 32)+".json"), []byte("{"), 0o600)
	r = cmd("revoke", "--account", "BOITE@example.org")
	if r.code != exitOK || !strings.Contains(r.out, "retirée : "+all[2].ID) || !strings.Contains(r.out, "laissé, illisible") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if r := cmd("revoke", "--account", "boite@example.org"); !strings.Contains(r.out, "laissé, illisible") || strings.Contains(r.out, "retirée") {
		t.Fatalf("%q", r.out)
	}
	if r := cmd("list"); !strings.Contains(r.out, "illisible : ") || !strings.Contains(r.out, all[0].ID) {
		t.Fatalf("%q", r.out)
	}
	r = cmd("revoke", "--all")
	if r.code != exitOK || !strings.Contains(r.out, "retirée : "+all[0].ID) {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if r := cmd("revoke", "--all"); r.out != "aucune autorisation retirée\n" {
		t.Fatalf("%q", r.out)
	}
	if entries, _ := os.ReadDir(filepath.Join(state, "grants")); len(entries) != 0 {
		t.Fatal("files left")
	}
	for _, args := range [][]string{{"revoke"}, {"revoke", "--id", "x", "--all"}, {"revoke", "--account", "a@b.c", "--id", "y"}} {
		if r := cmd(args...); r.code != exitUsage || !strings.Contains(r.errOut, "une option et une seule") {
			t.Errorf("%v: %d %q", args, r.code, r.errOut)
		}
	}
	for args, says := range map[string]string{
		"--name N":                            "une option et une seule",
		"--id x --name N":                     "--name va avec --account",
		"--all --name N":                      "--name va avec --account",
		"--all --in-account":                  "--in-account va avec --id ou --account",
		"--id x --account a@b.c --in-account": "une option et une seule",
	} {
		if r := cmd(append([]string{"revoke"}, strings.Fields(args)...)...); r.code != exitUsage || !strings.Contains(r.errOut, says) {
			t.Errorf("%s: %d %q", args, r.code, r.errOut)
		}
	}
	if r := cmd("revoke", "--account", "pas une adresse"); r.code != exitRefused {
		t.Fatalf("%d", r.code)
	}
	if r := cmd("revoke", "--account", "pas une adresse", "--name", "N"); r.code != exitRefused {
		t.Fatalf("%d", r.code)
	}
	checkNoSecret(t, r, d, state)
}

// revokeIn plays mcp revoke with --in-account, the mailbox's password and code typed.
func revokeIn(t *testing.T, cfg string, term *fakeTerm, args ...string) result {
	t.Helper()
	return play(t, term, append([]string{"mcp", "revoke", "-config", cfg, "--in-account"}, args...)...)
}

// grantNamed gives boite@example.org a grant of that name, and returns it.
func grantNamed(t *testing.T, cfg, state, name string) *grant.Grant {
	t.Helper()
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", name); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	return named(t, state, "boite@example.org", name)
}

// With --in-account, the grant's file goes first, then its application password, the one created
// with it, in one session of the account.
func TestRevokeInAccount(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	one := grantNamed(t, cfg, state, "Un")
	grantNamed(t, cfg, state, "Deux")
	grantNamed(t, cfg, state, "Trois")
	d.asps["Autre"] = "garde"
	before := len(d.callList())
	r := revokeIn(t, cfg, typing(), "--id", one.ID)
	if r.code != exitOK || !strings.Contains(r.out, "retirée : "+one.ID) || !strings.Contains(r.out, "« MCP — Un » : révoqué dans le compte boite@example.org\n") ||
		strings.Contains(r.out, "reste dans le compte") || r.errOut != "" {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if _, ok := d.appPasswords()["MCP — Un"]; ok || len(d.appPasswords()) != 3 || len(grants(t, state)) != 2 {
		t.Fatalf("%v", d.appPasswords())
	}
	if !r.term.cleared() || len(d.live()) != 0 {
		t.Fatal("secrets not cleared, or session left")
	}
	if calls := d.callList()[before:]; !slices.Equal(calls, []string{"Auth", "Auth", "GetInfo", "ListMcpSecrets", "GetAppSpecificPasswords", "RevokeAppSpecificPassword", "EndSession"}) {
		t.Fatalf("%v", calls)
	}
	checkNoSecret(t, r, d, state)

	// --account: every grant of the mailbox, one session, name by name; a name gone is said.
	delete(d.asps, "MCP — Deux")
	before = len(d.callList())
	r = revokeIn(t, cfg, typing(), "--account", "BOITE@example.org")
	if r.code != exitOK || !strings.Contains(r.out, "« MCP — Deux » : n'est plus dans le compte\n") ||
		!strings.Contains(r.out, "« MCP — Trois » : révoqué dans le compte boite@example.org\n") || r.errOut != "" {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if n := countOf(d.callList()[before:], "Auth"); n != 2 || len(grants(t, state)) != 0 || len(d.appPasswords()) != 1 {
		t.Fatalf("%d logins, %v", n, d.appPasswords())
	}

	// Nothing left to revoke: nothing is asked.
	r = revokeIn(t, cfg, typing(), "--account", "boite@example.org")
	if r.code != exitOK || r.out != "aucune autorisation retirée\n" || len(r.term.asked) != 0 {
		t.Fatalf("%d %q %q", r.code, r.out, r.term.asked)
	}
	r = revokeIn(t, cfg, typing(), "--id", one.ID)
	if r.code != exitRefused || !strings.Contains(r.errOut, "aucune autorisation") || len(r.term.asked) != 0 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
}

// After a revocation of the file alone, the command it prints revokes the application password,
// by the grant's name; a name another grant still uses is not revoked.
func TestRevokeByName(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	one := grantNamed(t, cfg, state, "L'un")
	r := play(t, nil, "mcp", "revoke", "-config", cfg, "--id", one.ID)
	if r.code != exitOK || !strings.Contains(r.out, ` ; mcp revoke --account 'boite@example.org' --name 'L'\''un' --in-account`+"\n") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if _, ok := d.appPasswords()["MCP — L'un"]; !ok {
		t.Fatal("revoked without --in-account")
	}
	r = revokeIn(t, cfg, typing(), "--account", "boite@example.org", "--name", "L'un")
	// No file is left: the command says so, then what it did in the account.
	if r.code != exitOK || r.out != "aucune autorisation retirée\n« MCP — L'un » : révoqué dans le compte boite@example.org\n" {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if len(d.appPasswords()) != 0 {
		t.Fatalf("%v", d.appPasswords())
	}
	r = revokeIn(t, cfg, typing(), "--account", "boite@example.org", "--name", "L'un")
	if r.code != exitOK || r.out != "aucune autorisation retirée\n« MCP — L'un » : n'est plus dans le compte\n" {
		t.Fatalf("%d %q", r.code, r.out)
	}

	// --name with a file: that grant only, then its password.
	grantNamed(t, cfg, state, "Un")
	two := grantNamed(t, cfg, state, "Deux")
	un := named(t, state, "boite@example.org", "Un")
	r = revokeIn(t, cfg, typing(), "--account", "boite@example.org", "--name", "Un")
	if r.code != exitOK || r.out != "retirée : "+un.ID+"  boite@example.org  « Un »\n« MCP — Un » : révoqué dans le compte boite@example.org\n" ||
		len(grants(t, state)) != 1 || grants(t, state)[0].ID != two.ID {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if r := play(t, nil, "mcp", "revoke", "-config", cfg, "--account", "boite@example.org", "--name", "Un"); r.code != exitOK ||
		r.out != "aucune autorisation retirée\n" {
		t.Fatalf("%d %q", r.code, r.out)
	}

	// A grant of the account written under the address it had before a rename: the account is read
	// by its identifier, so its grant is found, removed, then its password revoked.
	s, _ := grant.Open(state)
	terms := grant.Terms{Account: "acct-1", Address: "ancienne@example.org", Name: "Ailleurs",
		Scopes: []tools.Scope{tools.ScopeRead}, Caps: grant.DefaultCaps}
	_, before, err := s.Create(terms, []byte("x"), grant.Span(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	d.asps["MCP — Ailleurs"] = "sert"
	r = revokeIn(t, cfg, typing(), "--account", "boite@example.org", "--name", "Ailleurs")
	if r.code != exitOK || r.out != "retirée : "+before.ID+"  ancienne@example.org  « Ailleurs »\n« MCP — Ailleurs » : révoqué dans le compte boite@example.org\n" ||
		d.appPasswords()["MCP — Ailleurs"] != "" {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}

	// The core and the mailbox disagree: zmprov reads autre@ as acct-2, which has no grant
	// « Garde », but the login with that address opens acct-1, whose grant « Garde » still uses the
	// name. It is kept.
	terms.Name = "Garde"
	_, held, err := s.Create(terms, []byte("x"), grant.Span(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	d.set(func() { d.aliases, d.asps["MCP — Garde"] = append(d.aliases, "autre@example.org"), "sert" })
	r = revokeIn(t, cfg, typing(), "--account", "autre@example.org", "--name", "Garde")
	if r.code != exitRefused || !strings.Contains(r.errOut, "« MCP — Garde » : pas révoqué, l'autorisation "+held.ID+" s'en sert encore") ||
		d.appPasswords()["MCP — Garde"] != "sert" {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	d.set(func() { d.aliases = d.aliases[:len(d.aliases)-1] })

	// A grant of the same name on another account does not hold it: each account has its own list.
	terms = grant.Terms{Account: "acct-9", Address: "autre@example.org", Name: "Neuf",
		Scopes: []tools.Scope{tools.ScopeRead}, Caps: grant.DefaultCaps}
	if err := s.Activate("acct-9", "autre@example.org"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Create(terms, []byte("x"), grant.Span(time.Hour)); err != nil {
		t.Fatal(err)
	}
	d.asps["MCP — Neuf"] = "neuf"
	r = revokeIn(t, cfg, typing(), "--account", "boite@example.org", "--name", "Neuf")
	if r.code != exitOK || !strings.Contains(r.out, "« MCP — Neuf » : révoqué dans le compte boite@example.org\n") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
}

// --name names a grant, never an application password: the command revokes only « MCP — <name> ». An
// application password of the account outside that prefix, a phone's or a mail client's, is out of
// its reach whatever is typed.
func TestRevokeByNameKeepsOtherPasswords(t *testing.T) {
	d := newMailboxd(t)
	cfg, _ := setup(t, d)
	d.asps["Téléphone"] = "telephone"
	before := len(d.callList())
	r := revokeIn(t, cfg, typing(), "--account", "boite@example.org", "--name", "Téléphone")
	if r.code != exitOK || r.out != "aucune autorisation retirée\n« MCP — Téléphone » : n'est plus dans le compte\n" {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if d.appPasswords()["Téléphone"] != "telephone" || slices.Contains(d.callList()[before:], "RevokeAppSpecificPassword") {
		t.Fatalf("%v %v", d.appPasswords(), d.callList()[before:])
	}
}

// When the cut in Zimbra fails, the file is gone all the same, and the command says what is left.
func TestRevokeInAccountFails(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(d *mailboxd, f *fakeTerm)
		says  string // on the terminal, in French
		logs  string // in the audit log, in English
	}{
		{"wrong password", func(_ *mailboxd, f *fakeTerm) { f.answers[0] = "faux" }, "rien n'est révoqué dans le compte (mot de passe refusé pour boite@example.org)",
			"nothing is revoked in the account (password refused for boite@example.org)"},
		{"wrong code", func(_ *mailboxd, f *fakeTerm) { f.answers[1] = "000000" }, "code refusé", "code refused"},
		{"nothing typed", func(_ *mailboxd, f *fakeTerm) { f.answers = nil }, "saisie interrompue", "input interrupted"},
		{"interrupted at the password", func(_ *mailboxd, f *fakeTerm) { f.interruptAt = 1 }, "fluid-ng-gateway : rien n'est révoqué dans le compte (interrompu)",
			"nothing is revoked in the account (interrupted)"},
		{"interrupted at the code", func(_ *mailboxd, f *fakeTerm) { f.interruptAt = 2 }, "fluid-ng-gateway : rien n'est révoqué dans le compte (interrompu)",
			"nothing is revoked in the account (interrupted)"},
		{"GetInfo fails", func(d *mailboxd, _ *fakeTerm) {
			d.hooks["GetInfo"] = func(map[string]any) string { return "service.FAILURE" }
		}, "GetInfo", "GetInfo"},
		{"list fails", func(d *mailboxd, _ *fakeTerm) {
			d.hooks["GetAppSpecificPasswords"] = func(map[string]any) string { return "service.FAILURE" }
		}, "mots de passe d'application", "application passwords"},
		{"revocation fails", func(d *mailboxd, _ *fakeTerm) {
			d.hooks["RevokeAppSpecificPassword"] = func(map[string]any) string { return "service.FAILURE" }
		}, "« MCP — Un » : la révocation a échoué, il reste dans le compte", "the revocation failed, it stays in the account"},
		{"revocation fails, list unreadable after", func(d *mailboxd, _ *fakeTerm) {
			d.hooks["RevokeAppSpecificPassword"] = func(map[string]any) string { return "service.FAILURE" }
			n := 0
			d.hooks["GetAppSpecificPasswords"] = func(map[string]any) string {
				if n++; n == 2 {
					return "service.FAILURE"
				}
				return ""
			}
		}, "« MCP — Un » : la révocation n'a pas abouti (zimbra: service.FAILURE: service.FAILURE), et la liste du compte est illisible",
			"the revocation did not succeed (zimbra: service.FAILURE: service.FAILURE), and the account's list is unreadable"},
		{"another account now", func(d *mailboxd, _ *fakeTerm) { d.id = "acct-2" },
			"« MCP — Un » : pas révoqué, l'autorisation était sur le compte acct-1, et boite@example.org ouvre maintenant le compte acct-2",
			"not revoked, the grant was on the account acct-1, and boite@example.org now opens the account acct-2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			one := grantNamed(t, cfg, state, "Un")
			term := typing()
			c.setup(d, term)
			r := revokeIn(t, cfg, term, "--id", one.ID)
			if r.code != exitRefused || !strings.Contains(r.errOut, c.says) || !strings.Contains(r.errOut, "le fichier de l'autorisation est déjà retiré") ||
				len(grants(t, state)) != 0 {
				t.Fatalf("%d %q", r.code, r.errOut)
			}
			if _, ok := d.appPasswords()["MCP — Un"]; !ok {
				t.Fatal("revoked")
			}
			if !r.term.cleared() || len(d.live()) != 0 {
				t.Fatal("secrets not cleared, or session left")
			}
			// One line for the grant, an error, written once, a signal's included.
			lines := actsOf(trailOf(t, state), audit.ActionRevoke)
			if len(lines) != 1 || lines[0].Result != audit.ResultError || lines[0].Grant.ID != one.ID ||
				!strings.HasPrefix(lines[0].Detail, "file removed; ") || !strings.Contains(lines[0].Detail, c.logs) {
				t.Fatalf("%d lines: %v", len(lines), lines)
			}
			checkNoSecret(t, r, d, state)
		})
	}
	// Revoked, but its answer lost: the account's list says it is gone, and the command says so.
	// Another application password in the list is not taken for it.
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	one := grantNamed(t, cfg, state, "Un")
	d.asps["Autre"] = "garde"
	d.revokeThenFail = true
	r := revokeIn(t, cfg, typing(), "--id", one.ID)
	if r.code != exitOK || !strings.Contains(r.out, "« MCP — Un » : révoqué dans le compte boite@example.org, sans réponse à la révocation") ||
		len(d.appPasswords()) != 1 || len(grants(t, state)) != 0 {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}

	// Before it removes anything: the configuration, the terminal, the state directory.
	d = newMailboxd(t)
	cfg, state = setup(t, d)
	one = grantNamed(t, cfg, state, "Un")
	if r := revokeIn(t, cfg, nil, "--id", one.ID); r.code != exitRefused || !strings.Contains(r.errOut, "pas de terminal") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	c := readConfig(t, cfg)
	c.SOAP = ""
	writeConfig(t, cfg, c)
	if r := revokeIn(t, cfg, typing(), "--id", one.ID); r.code != exitRefused || !strings.Contains(r.errOut, "soap manque") || len(r.term.asked) != 0 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	c.SOAP = d.srv.URL
	c.CAFile = filepath.Join(t.TempDir(), "absent.pem")
	writeConfig(t, cfg, c)
	if r := revokeIn(t, cfg, typing(), "--id", one.ID); r.code != exitRefused || !strings.Contains(r.errOut, "ca_file") || len(r.term.asked) != 0 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	c.State = filepath.Join(t.TempDir(), "absent")
	writeConfig(t, cfg, c)
	if r := revokeIn(t, cfg, typing(), "--id", one.ID); r.code != exitRefused || !strings.Contains(r.errOut, "répertoire d'état") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	if len(grants(t, state)) != 1 {
		t.Fatal("removed before the checks")
	}
	// A grant the store cannot take back: nothing is asked, nothing is revoked in the account.
	c = readConfig(t, cfg)
	c.CAFile, c.State = filepath.Join(filepath.Dir(cfg), "ca.pem"), state
	writeConfig(t, cfg, c)
	notTaken := func(t *testing.T, r result, why string) {
		t.Helper()
		if r.code != exitRefused || len(r.term.asked) != 0 || d.appPasswords()["MCP — Un"] == "" ||
			!strings.Contains(r.errOut, why) || len(grants(t, state)) != 1 {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
	}
	t.Run("lock not taken", func(t *testing.T) {
		lockedOut(t, state)
		notTaken(t, revokeIn(t, cfg, typing(), "--account", "boite@example.org", "--name", "Un"), "lock: is a directory")
	})
	t.Run("file not removed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root removes from a directory it cannot write; the lock's case covers root")
		}
		dir := filepath.Join(state, "grants")
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
		os.Chmod(dir, 0o500)
		notTaken(t, revokeIn(t, cfg, typing(), "--account", "boite@example.org", "--name", "Un"), "permission denied")
	})
	// The store cannot be read once the file is removed: what is left is said.
	dir := filepath.Join(state, "grants")
	d.hooks["GetAppSpecificPasswords"] = func(map[string]any) string { notADir(t, dir); return "" }
	if r := revokeIn(t, cfg, typing(), "--id", one.ID); r.code != exitRefused || !strings.Contains(r.errOut, "« MCP — Un » reste dans le compte") ||
		!strings.Contains(r.errOut, "déjà retiré") || !strings.Contains(r.errOut, "not a directory") || d.appPasswords()["MCP — Un"] == "" {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	putBack(dir)
	delete(d.hooks, "GetAppSpecificPasswords")
	one = grantNamed(t, cfg, state, "Un2")
	// An account without a second factor has its session at once: the cut goes on.
	d.twoFactor = false
	if r := revokeIn(t, cfg, &fakeTerm{answers: []string{mboxPassword}}, "--id", one.ID); r.code != exitOK ||
		!strings.Contains(r.out, "« MCP — Un2 » : révoqué") || len(d.live()) != 0 {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
}

func countOf(s []string, v string) int {
	n := 0
	for _, x := range s {
		if x == v {
			n++
		}
	}
	return n
}

// What list says of a grant used, expired, or with folders left out, and of a door it cannot read.
func TestListDetails(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude",
		"--exclude", "Inbox/Vieux", "--exclude", "Sent", "--days", "1"); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	s, err := grant.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	g := named(t, state, "boite@example.org", "Claude")
	if err := s.Touch(g.ID, netip.MustParseAddr("192.0.2.4")); err != nil {
		t.Fatal(err)
	}
	g = named(t, state, "boite@example.org", "Claude")
	var out strings.Builder
	if err := list(s, french, &out, g.Expires.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  « Claude »  vivante\n", "périmètre : sauf 258, 5\n",
		"; dernier usage " + g.LastUsed.UTC().Format(dateFormat) + " depuis 192.0.2.4\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	out.Reset()
	list(s, french, &out, g.Expires)
	if !strings.Contains(out.String(), "  « Claude »  expirée\n") {
		t.Errorf("not expired:\n%s", out.String())
	}
	os.WriteFile(filepath.Join(state, "door.json"), []byte("{"), 0o600)
	r := play(t, nil, "mcp", "list", "-config", cfg)
	if r.code != exitOK || !strings.HasPrefix(r.out, "porte : illisible, fermée pour tous (") || !strings.Contains(r.out, g.ID) {
		t.Fatalf("%d %q", r.code, r.out)
	}
	// A door that cannot be read is not rewritten by a command.
	if r := play(t, nil, "mcp", "open", "-config", cfg, "--domain", "example.org"); r.code != exitRefused {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if raw, _ := os.ReadFile(filepath.Join(state, "door.json")); string(raw) != "{" {
		t.Fatal("rewritten")
	}
	// Grants that cannot be listed. grants/ a file: the store that is open cannot list, and a command
	// cannot open it.
	grants := filepath.Join(state, "grants")
	notADir(t, grants)
	if err := list(s, french, &out, fixed); err == nil || !strings.Contains(err.Error(), "grants: not a directory") {
		t.Fatalf("listed: %v", err)
	}
	if r := play(t, nil, "mcp", "list", "-config", cfg); r.code != exitRefused || !strings.Contains(r.errOut, "grants is not a directory") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	putBack(grants)
	// The command whose store opened, then cannot list.
	t.Run("list, directory unreadable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a directory it cannot read, and nothing else fails a listing once the store is open")
		}
		t.Cleanup(func() { os.Chmod(grants, 0o700) })
		os.Chmod(grants, 0)
		if r := play(t, nil, "mcp", "list", "-config", cfg); r.code != exitRefused || !strings.Contains(r.errOut, "grants: permission denied") {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
	})
	// grant lists once its intention is written, before it asks anything.
	os.WriteFile(filepath.Join(state, "door.json"), []byte(`{"version":2,"domains":[{"name":"example.org","max_days":365}]}`), 0o600)
	activate(t, state, "acct-1", "boite@example.org")
	was := afterIntention
	t.Cleanup(func() { afterIntention = was })
	afterIntention = func() { notADir(t, grants) }
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "N"); r.code != exitRefused ||
		!strings.Contains(r.errOut, "grants: not a directory") || len(r.term.asked) != 0 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	afterIntention = was
	putBack(grants)
	// A grant on the whole mail.
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Tout"); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	out.Reset()
	list(s, french, &out, fixed)
	if !strings.Contains(out.String(), "périmètre : tout le courrier\n") {
		t.Errorf("no whole mail in\n%s", out.String())
	}
	// A state directory that cannot be used.
	c := readConfig(t, cfg)
	c.State = filepath.Join(t.TempDir(), "absent")
	writeConfig(t, cfg, c)
	if r := play(t, nil, "mcp", "list", "-config", cfg); r.code != exitRefused || !strings.Contains(r.errOut, "répertoire d'état") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "N"); r.code != exitRefused ||
		!strings.Contains(r.errOut, "répertoire d'état") || len(r.term.asked) != 0 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
}

// What the command says when Zimbra fails it on the way out: the session not ended, an application
// password it could not take back.
func TestGrantCleanupFailures(t *testing.T) {
	grantClaude := func(cfg string) result {
		return play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
	}
	d := newMailboxd(t)
	cfg, _ := setup(t, d)
	d.hooks["EndSession"] = func(map[string]any) string { return "service.FAILURE" }
	if r := grantClaude(cfg); r.code != exitOK || !strings.Contains(r.errOut, "n'a pas pu être fermée") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	// An error of the mail package is said in the language of the command, not left in English.
	d = newMailboxd(t)
	cfg, _ = setup(t, d)
	d.hooks["EndSession"] = func(map[string]any) string { return "service.PERM_DENIED" }
	if r := grantClaude(cfg); r.code != exitOK || !strings.Contains(r.errOut, "n'a pas pu être fermée : droit refusé") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	d = newMailboxd(t)
	cfg, _ = setup(t, d)
	d.refuseMTA = true
	d.hooks["RevokeAppSpecificPassword"] = func(map[string]any) string { return "service.FAILURE" }
	if r := grantClaude(cfg); r.code != exitRefused || !strings.Contains(r.errOut, "« MCP — Claude » n'a pas pu être retiré du compte (") ||
		!strings.Contains(r.errOut, "). Inutilisable, puisque personne n'en a la valeur, il sera retiré de lui-même, passé dix minutes, "+
			"par une prochaine demande de ce nom ou à une prochaine visite de Réglages › Sécurité dans le webmail\n") ||
		strings.Contains(r.errOut, "retirez-le") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	d = newMailboxd(t)
	cfg, _ = setup(t, d)
	d.asps["MCP — Claude"] = "laisse"
	d.hooks["RevokeAppSpecificPassword"] = func(map[string]any) string { return "service.FAILURE" }
	if r := grantClaude(cfg); r.code != exitRefused || slices.Contains(d.callList(), "CreateAppSpecificPassword") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	d = newMailboxd(t)
	cfg, _ = setup(t, d)
	d.hooks["GetAppSpecificPasswords"] = func(map[string]any) string { return "service.FAILURE" }
	if r := grantClaude(cfg); r.code != exitRefused || slices.Contains(d.callList(), "CreateAppSpecificPassword") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	if len(d.live()) != 0 {
		t.Fatal("session left")
	}
}

// A redirection of mailboxd is not followed: the mailbox's password would go with it.
func TestGrantFollowsNoRedirect(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	elsewhere := newMailboxd(t)
	d.redirect = elsewhere.srv.URL
	r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
	if r.code != exitRefused || len(elsewhere.callList()) != 0 || len(grants(t, state)) != 0 {
		t.Fatalf("%d %q %v", r.code, r.errOut, elsewhere.callList())
	}
	checkNoSecret(t, r, d, state)
}

// A token the terminal could not show, of a grant the store could not take back: the command says
// how to revoke it, and the application password is gone from the account.
func TestGrantNotShownNorRevoked(t *testing.T) {
	for _, c := range []struct {
		name   string
		asRoot bool
		jam    func(t *testing.T, state string)
		mend   func(state string)
		why    string
	}{
		{"lock not taken", true, func(t *testing.T, state string) { lockedOut(t, state) }, unlocked, "lock: is a directory"},
		{"file not removed", false, func(t *testing.T, state string) {
			dir := filepath.Join(state, "grants")
			t.Cleanup(func() { os.Chmod(dir, 0o700) })
			os.Chmod(dir, 0o500)
		}, func(state string) { os.Chmod(filepath.Join(state, "grants"), 0o700) }, "permission denied"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !c.asRoot && os.Geteuid() == 0 {
				t.Skip("root removes from a directory it cannot write; the lock's case covers root")
			}
			d := newMailboxd(t)
			cfg, state := setup(t, d)
			term := typing()
			term.showErr = errors.New("terminal fermé")
			term.onShow = func() { c.jam(t, state) }
			r := play(t, term, "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Claude")
			c.mend(state)
			all := grants(t, state)
			if r.code != exitRefused || len(all) != 1 || !strings.Contains(r.errOut, "mcp revoke --id "+all[0].ID) ||
				!strings.Contains(r.errOut, c.why) || len(d.appPasswords()) != 0 || tokenRE.MatchString(r.out+r.errOut) {
				t.Fatalf("%d %q %d", r.code, r.errOut, len(all))
			}
			checkNoSecret(t, r, d, state)
		})
	}
}

func TestTLSTo(t *testing.T) {
	c := config{ServerName: "zimbra.example"}
	for base, want := range map[string]string{"https://127.0.0.1:7073": "zimbra.example", "https://[::1]:443": "zimbra.example",
		"https://localhost": "zimbra.example", "https://mail.example.org": "", "https://10.0.0.1": ""} {
		tc, err := c.tlsTo(base)
		if err != nil || tc.ServerName != want || tc.MinVersion != tls.VersionTLS12 || tc.InsecureSkipVerify || tc.RootCAs != nil {
			t.Errorf("%s: %+v %v", base, tc, err)
		}
	}
}

// The authority and the certificate's name the configuration gives are those the command trusts.
func TestGrantTLS(t *testing.T) {
	d := newMailboxd(t)
	cfg, _ := setup(t, d)
	c := readConfig(t, cfg)
	n := 0
	grantWith := func(c config) result {
		writeConfig(t, cfg, c)
		n++
		return play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "N"+strconv.Itoa(n))
	}
	bad := c
	bad.ServerName = "autre.example"
	if r := grantWith(bad); r.code != exitRefused || !strings.Contains(r.errOut, "autre.example") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	good := c
	good.ServerName = "example.com" // on the test server's certificate
	if r := grantWith(good); r.code != exitOK {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	none := c
	none.CAFile = ""
	if r := grantWith(none); r.code != exitRefused || !strings.Contains(r.errOut, "certificate") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	// What the configuration cannot reach is refused before anything is asked.
	missing := c
	missing.CAFile = filepath.Join(t.TempDir(), "absent.pem")
	empty := c
	empty.CAFile = filepath.Join(t.TempDir(), "vide.pem")
	os.WriteFile(empty.CAFile, []byte("rien"), 0o600)
	far := c
	far.MTAAuth = "https://mail.example.org:7073"
	broken := c
	broken.MTAAuth = "https://[::1"
	for _, x := range []struct {
		c    config
		want string
	}{{missing, "ca_file"}, {empty, "aucun certificat"}, {far, "loopback"}, {broken, "::1"}} {
		if r := grantWith(x.c); r.code != exitRefused || !strings.Contains(r.errOut, x.want) || len(r.term.asked) != 0 {
			t.Fatalf("%s: %d %q %q", x.want, r.code, r.errOut, r.term.asked)
		}
	}
	if len(d.live()) != 0 {
		t.Fatal("session left")
	}
}

func TestPlan(t *testing.T) {
	o := grantOptions{account: "a@example.org", name: "N", scopes: "mail.read", days: 365, windowDays: maxWindowDays}
	p, err := o.plan(french)
	if err != nil || p.lifetime != grant.MaxLifetime || p.terms.Perimeter.Window != maxWindowDays*day {
		t.Fatalf("%+v %v", p, err)
	}
	if p.terms.Account != accountPending || p.terms.Caps != grant.DefaultCaps {
		t.Fatalf("%+v", p.terms)
	}
	o.days, o.windowDays = 1, 0
	if p, err := o.plan(french); err != nil || p.lifetime != day || p.terms.Perimeter.Window != 0 {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"mcp"}, {"grant"}, {"mcp", "inconnue"}, {"autre", "list"}} {
		r := play(t, nil, args...)
		if r.code != exitUsage || !strings.Contains(r.errOut, "usage :") {
			t.Errorf("%v: %d %q", args, r.code, r.errOut)
		}
	}
	if r := play(t, nil, "mcp", "list", "-config", filepath.Join(t.TempDir(), "absent.json")); r.code != exitRefused ||
		!strings.Contains(r.errOut, "configuration") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
}

// TestUsageInEnglish: English is what main speaks when FLUID_NG_LANG names no language we have; the
// context of the usage key never shows, in either language.
func TestUsageInEnglish(t *testing.T) {
	for _, l := range []*i18n.Lang{nil, i18n.English, french} {
		var out, errOut bytes.Buffer
		if code := run(l, nil, &out, &errOut, nil); code != exitUsage || strings.Contains(errOut.String(), "|usage") {
			t.Fatalf("%v: %d %q", l, code, errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run(i18n.English, nil, &out, &errOut, nil); !strings.HasPrefix(errOut.String(), "usage:\n") ||
		!strings.Contains(errOut.String(), "("+defaultConfig+" by default)") {
		t.Fatalf("%d %q", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	absent := filepath.Join(t.TempDir(), "absent.json")
	if code := run(i18n.English, []string{"mcp", "list", "-config", absent}, &out, &errOut, nil); code != exitRefused ||
		!strings.Contains(errOut.String(), "configuration: ") {
		t.Fatalf("%d %q", code, errOut.String())
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent.json")
	if c, err := loadConfig(missing, false); err != nil || *c != (config{MTAAuth: defaultAuth, State: defaultState, Audit: defaultAudit,
		Zmprov: "/opt/zimbra/bin/zmprov", ZimbraUser: "zimbra"}) {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := loadConfig(missing, true); err == nil {
		t.Fatal("an explicit file missing")
	}
	write := func(raw string, mode os.FileMode) string {
		p := filepath.Join(dir, "c.json")
		os.Remove(p)
		os.WriteFile(p, []byte(raw), 0o600)
		os.Chmod(p, mode)
		return p
	}
	c, err := loadConfig(write(`{"soap":"https://mail.example.org/","state":"/s","mta_auth":"https://127.0.0.1:7073","audit":"/a"}`, 0o640), true)
	if err != nil || *c != (config{SOAP: "https://mail.example.org/", MTAAuth: defaultAuth, State: "/s", Audit: "/a",
		Zmprov: defaultZmprov, ZimbraUser: defaultZimbraUser}) {
		t.Fatalf("%+v %v", c, err)
	}
	c, err = loadConfig(write(`{"soap":"https://mail.example.org","mta_auth":"","state":"","audit":"","zmprov":"","zimbra_user":""}`, 0o600), false)
	if err != nil || c.MTAAuth != defaultAuth || c.State != defaultState || c.Audit != defaultAudit ||
		c.Zmprov != defaultZmprov || c.ZimbraUser != defaultZimbraUser {
		t.Fatalf("%+v %v", c, err)
	}
	c, err = loadConfig(write("{\"zmprov\":\"/usr/local/bin/zmprov\",\"zimbra_user\":\"zcs\"}\n", 0o600), true)
	if err != nil || c.Zmprov != "/usr/local/bin/zmprov" || c.ZimbraUser != "zcs" {
		t.Fatalf("%+v %v", c, err)
	}
	big := `{"soap":"https://a.b","state":"/` + strings.Repeat("a", maxConfig) + `"}`
	if _, err := loadConfig(write(big, 0o600), true); err == nil || !strings.Contains(err.Error(), "is over") {
		t.Fatalf("a file too large: %v", err)
	}
	for raw, mode := range map[string]os.FileMode{
		`{"soap":"https://a.b"}`:           0o620,
		`{"soap":"https://a.b"} `:          0o602,
		`{"soap":"http://a.b"}`:            0o600,
		`{"soap":"https://"}`:              0o600,
		`{"soap":"https://u:p@a.b"}`:       0o600,
		`{"soap":"https://a.b","autre":1}`: 0o600,
		`{"soap":"https://a.b"} {}`:        0o600,
		`{"soap":"https://a.b"}]`:          0o600,
		`{"soap":"https://a.b"}}`:          0o600,
		`{"soap":"https://a.b"} x`:         0o600,
		`{"soap":`:                         0o600,
		`{"zmprov":"zmprov"}`:              0o600,
		`{"zmprov":"bin/zmprov"}`:          0o600,
		`{"zimbra_user":"-c"}`:             0o600,
		`{"zimbra_user":"a b"}`:            0o600,
	} {
		if _, err := loadConfig(write(raw, mode), true); err == nil {
			t.Errorf("%.40s (%v) accepted", raw, mode)
		}
	}
	// A directory is refused for what it is, before it is read.
	os.Mkdir(filepath.Join(dir, "d.json"), 0o700)
	if _, err := loadConfig(filepath.Join(dir, "d.json"), true); err == nil || !strings.Contains(err.Error(), "must be a file") {
		t.Fatalf("a directory: %v", err)
	}
}

func TestReadLine(t *testing.T) {
	for in, want := range map[string]string{"secret\n": "secret", "secret\r": "secret", "\n": "", "a b\nc": "a b",
		strings.Repeat("x", maxLine) + "\n": strings.Repeat("x", maxLine)} {
		got, err := readLine(strings.NewReader(in))
		if err != nil || string(got) != want {
			t.Errorf("%.20q: %q %v", in, got, err)
		}
		if cap(got) != maxLine {
			t.Errorf("%.20q: capacity %d, the line grew into a copy", in, cap(got))
		}
	}
	for in, want := range map[string]string{"": "input interrupted", "secret": "input interrupted",
		strings.Repeat("x", maxLine+1) + "\n": errLineTooLong.Error()} {
		if got, err := readLine(&endOnce{t: t, r: strings.NewReader(in)}); err == nil || err.Error() != want || got != nil {
			t.Errorf("%.20q: %q %v", in, got, err)
		}
	}
	// What was read before a failure is cleared.
	r := &failing{data: []byte("secret")}
	if _, err := readLine(r); err == nil || !strings.Contains(err.Error(), "lost") {
		t.Fatal(err)
	}
	if !r.lineCleared() {
		t.Fatal("the partial line is not cleared")
	}
	long := &failing{data: bytes.Repeat([]byte("y"), maxLine+1)}
	if _, err := readLine(long); !errors.Is(err, errLineTooLong) || !long.lineCleared() {
		t.Fatal(err)
	}
}

// failing gives its data one byte at a time, then fails. It keeps the slices it was given, to see
// whether the line behind them was cleared.
// endOnce fails the test if it is read again after an error: readLine stops at the first.
type endOnce struct {
	t     *testing.T
	r     io.Reader
	ended bool
}

func (e *endOnce) Read(p []byte) (int, error) {
	if e.ended {
		e.t.Fatal("read again after an error")
	}
	n, err := e.r.Read(p)
	e.ended = err != nil
	return n, err
}

type failing struct {
	data []byte
	seen [][]byte
}

func (f *failing) Read(p []byte) (int, error) {
	f.seen = append(f.seen, p)
	if len(f.data) == 0 {
		return 0, errors.New("terminal lost")
	}
	p[0] = f.data[0]
	f.data = f.data[1:]
	return 1, nil
}

// lineCleared: the one-byte buffer readLine reads into is zero once it has returned.
func (f *failing) lineCleared() bool {
	for _, p := range f.seen {
		if p[0] != 0 {
			return false
		}
	}
	return true
}

// The list says what the door does: once the domain's ceiling is lowered, a grant's end is the
// bound, its end date beside, and past the bound it is refused; a grant reaching shares its domain
// no longer offers is refused, its revocation not done. Both as Check refuses them.
func TestListUnderTheDomainPolicy(t *testing.T) {
	d := newMailboxd(t)
	cfg, dir := setup(t, d)
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Long", "--days", "90"); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	if r := play(t, nil, "mcp", "policy", "-config", cfg, "--domain", "example.org", "--max", "7d"); r.code != exitOK {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	g := named(t, dir, "boite@example.org", "Long")
	s, err := grant.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	door, err := s.Door()
	if err != nil {
		t.Fatal(err)
	}
	end := door.End(g)
	if !end.Before(g.Expires) {
		t.Fatalf("end %v, expires %v", end, g.Expires)
	}
	r := play(t, nil, "mcp", "list", "-config", cfg)
	if r.code != exitOK || !strings.Contains(r.out, g.ID+"  boite@example.org  « Long »  vivante\n") ||
		!strings.Contains(r.out, " ; fin "+end.UTC().Format(dateFormat)+" (plafond du domaine ; échéance "+g.Expires.UTC().Format(dateFormat)+") ; ") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	var out strings.Builder
	if err := list(s, french, &out, end); err != nil || !strings.Contains(out.String(), g.ID+"  boite@example.org  « Long »  refusée, au-delà du plafond du domaine\n") {
		t.Fatalf("%v %q", err, out.String())
	}
	if got := state(french, g, end.Add(-time.Second), &door); got != "vivante" {
		t.Fatalf("before the bound: %q", got)
	}
	shared := *g
	shared.Shares = true
	if got := state(french, &shared, end.Add(-time.Second), &door); got != "refusée, le domaine ne propose plus les partages" {
		t.Fatalf("shares: %q", got)
	}
}

// leaked says whether a secret is in a text. A code of a few digits, in texts that hold hashes and random identifiers in hexadecimal, would be
// found by chance now and then (a run of six digits inside a digest): it counts only where no digit of a digest touches it, so that a leak next
// to a letter that is not one (an escaped line break, « code%3D421337 ») is still seen. Any other secret is looked for as it is.
func leaked(text, secret string) bool {
	if len(secret) >= 12 || strings.Trim(secret, "0123456789") != "" {
		return strings.Contains(text, secret)
	}
	word := func(b byte) bool { return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' } // a digit of a digest: hexadecimal, in lower case
	for from := 0; from < len(text); {
		i := strings.Index(text[from:], secret)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(secret)
		if (i == 0 || !word(text[i-1])) && (end == len(text) || !word(text[end])) {
			return true
		}
		from = i + 1
	}
	return false
}

// The code of the second factor is a leak where it stands alone, and not inside a digest that happens to hold its digits.
func TestACodeIsOnlyLeakedAsAWordOfItsOwn(t *testing.T) {
	for _, c := range []struct {
		text string
		want bool
	}{
		{`code 421337 given`, true},
		{`{"code":"421337"}`, true},
		{`421337`, true},
		{`"h":"9f0421337aa1c2"`, false},
		{`id 0421337`, false},
		{`421337a`, false},
		{`a 9421337 then 421337.`, true},
		{`{"ligne":"{\\"detail\\":\\"x\\n421337\\"}"}`, true},
		{`GET /?code%3D421337 HTTP`, true},
		{`"h":"9f0a421337"`, false},
		{`nothing`, false},
	} {
		if got := leaked(c.text, mboxCode); got != c.want {
			t.Errorf("%q: %v, want %v", c.text, got, c.want)
		}
	}
	if !leaked("x mta-abc", "mta-") || !leaked("x"+mboxPassword+"y", mboxPassword) {
		t.Error("a secret that is not a short code is looked for as it is")
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
)

// The program that reads an account: zmprov itself as the Zimbra user, su to that user otherwise,
// the key always an argument of its own, never in the text su's shell reads.
func TestLookupCommand(t *testing.T) {
	// The reading itself: an option after the user's name is su's, but after "--".
	options, rest := suArguments([]string{"-", "zimbra", "-c", "s", "/z", "-l", "ga"})
	if !slices.Equal(options, []string{"-c", "s", "-l"}) || !slices.Equal(rest, []string{"-", "zimbra", "/z", "ga"}) {
		t.Fatalf("lecture de su : %q, %q", options, rest)
	}
	cfg := &config{Zmprov: "/opt/zimbra/bin/zmprov", ZimbraUser: "zimbra"}
	key := `x"; rm -rf /; echo "@example.org`
	name, args := lookupCommand(cfg, key, "zimbra")
	if name != "/opt/zimbra/bin/zmprov" || !slices.Equal(args, []string{"-l", "ga", key, "zimbraId"}) {
		t.Fatalf("%s %q", name, args)
	}
	name, args = lookupCommand(cfg, key, "root")
	if name != "su" || !slices.Equal(args, []string{"-", "zimbra", "-c", `exec "$0" "$@"`, "--", "/opt/zimbra/bin/zmprov", "-l", "ga", key, "zimbraId"}) {
		t.Fatalf("%s %q", name, args)
	}
	// Read as su reads them, the options are -c and its script, no other: the shell gets zmprov and
	// all its arguments, -l included.
	options, rest = suArguments(args)
	if !slices.Equal(options, []string{"-c", `exec "$0" "$@"`}) ||
		!slices.Equal(rest, []string{"-", "zimbra", "/opt/zimbra/bin/zmprov", "-l", "ga", key, "zimbraId"}) {
		t.Fatalf("su lit %q, puis %q", options, rest)
	}
	for _, bad := range []string{"", "-x", "--help", "a b@c.d", "a\nb", "a\tb", "a\x00b", "\xff", strings.Repeat("a", 321)} {
		if lookupKey(bad) == nil {
			t.Errorf("key %q accepted", bad)
		}
	}
	for _, good := range []string{"boite@example.org", "8c8a5c4e-1f43-4a1b-9e8e-1a2b3c4d5e6f", "é@b.c"} {
		if err := lookupKey(good); err != nil {
			t.Errorf("key %q: %v", good, err)
		}
	}
}

// What zmprov ga prints: a name and an identifier, once each; other lines are left.
func TestParseAccount(t *testing.T) {
	a, err := parseAccount("# name Boite@Example.org\r\nzimbraId: acct-1\r\nzimbraMailDeliveryAddress: x@example.org\n\n")
	if err != nil || a != (coreAccount{id: "acct-1", name: "boite@example.org"}) {
		t.Fatalf("%+v %v", a, err)
	}
	for _, out := range []string{
		"",
		"zimbraId: acct-1\n",
		"# name boite@example.org\n",
		"# name boite@example.org\nzimbraId: acct-1\nzimbraId: acct-2\n",
		"# name boite@example.org\n# name autre@example.org\nzimbraId: acct-1\n",
		"# name pas une adresse\nzimbraId: acct-1\n",
		"# name boite@example.org\nzimbraId: -acct\n",
		"# name boite@example.org\nzimbraId: a b\n",
		"# name boite@example.org\nzimbraId: " + strings.Repeat("a", 129) + "\n",
		"ERROR: account.NO_SUCH_ACCOUNT (no such account: x)\n",
	} {
		if a, err := parseAccount(out); err == nil {
			t.Errorf("%q read as %+v", out, a)
		}
	}
}

// An account the administrator names is read in the core: an alias names the account it is an alias
// of, the door keeps that account by its identifier, and revoke takes the grants of that identifier.
// An account the core does not give is a refusal: the door is not changed, nothing is removed.
func TestDoorAndRevokeByIdentifier(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	cmd := func(args ...string) result {
		t.Helper()
		return play(t, nil, append([]string{"mcp", args[0], "-config", cfg}, args[1:]...)...)
	}
	doorFile := filepath.Join(state, "door.json")
	readDoor := func() grant.Door {
		t.Helper()
		s, _ := grant.Open(state)
		door, err := s.Door()
		if err != nil {
			t.Fatal(err)
		}
		return door
	}
	d.set(func() { d.aliases = []string{"alias@example.org"} })
	r := cmd("close", "--account", "Alias@example.org")
	if r.code != exitOK || !strings.Contains(r.out, "alias@example.org est une autre adresse de boite@example.org : la porte le garde par son identifiant (compte acct-1)\n") ||
		!slices.Equal(readDoor().ClosedByID, []grant.Account{{ID: "acct-1", Address: "boite@example.org"}}) {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if readDoor().OpensFor("acct-1", "boite@example.org") || len(readDoor().Active) != 0 {
		t.Fatalf("closed, still active: %+v", readDoor())
	}
	// Reopened, the account is not active: its user activates it again.
	r = cmd("open", "--account", "alias@example.org")
	if r.code != exitOK || len(readDoor().ClosedByID) != 0 || len(readDoor().Active) != 0 ||
		!strings.Contains(r.out, "le compte s'ouvre quand son utilisateur active le MCP, dans un domaine ouvert\n") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	r = cmd("open", "--account", "boite@example.org")
	if r.code != exitOK || !strings.Contains(r.out, "boite@example.org n'était pas fermé un par un : rien à rouvrir\n") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	activate(t, state, "acct-1", "boite@example.org")

	// An account the core does not give, or a zmprov that fails: refused, nothing changed, and the
	// command says what cuts without reading the account.
	one := grantNamed(t, cfg, state, "Un") // before the door is read: a grant is listed in it
	before, _ := os.ReadFile(doorFile)
	r = cmd("close", "--account", "inconnu@example.org")
	if r.code != exitRefused || !strings.Contains(r.errOut, "zmprov ne lit pas le compte inconnu@example.org : ERROR: account.NO_SUCH_ACCOUNT") ||
		!strings.Contains(r.errOut, "la porte n'est pas changée : mcp close --domain, ou mcp revoke --id, coupent sans lire le compte") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if after, _ := os.ReadFile(doorFile); string(after) != string(before) {
		t.Fatalf("door changed: %s", after)
	}
	d.set(func() { d.zmprovDown = "ERROR: service.FAILURE (system failure: ldap down)" })
	for _, args := range [][]string{{"close", "--account", "boite@example.org"}, {"open", "--account", "boite@example.org"},
		{"revoke", "--account", "boite@example.org"}, {"revoke", "--account", "boite@example.org", "--name", "Un"}} {
		r := cmd(args...)
		if r.code != exitRefused || !strings.Contains(r.errOut, "ldap down") || strings.Contains(r.out, "retirée") {
			t.Errorf("%v: %d %q %q", args, r.code, r.out, r.errOut)
		}
		if args[0] == "revoke" && !strings.Contains(r.errOut, "rien n'est retiré : mcp revoke --id (mcp list donne les identifiants), ou --all, retirent sans lire le compte") {
			t.Errorf("%v: %q", args, r.errOut)
		}
	}
	if after, _ := os.ReadFile(doorFile); string(after) != string(before) {
		t.Fatalf("door changed: %s", after)
	}
	if g := grants(t, state); len(g) != 1 || g[0].ID != one.ID {
		t.Fatal("removed without the account read")
	}
	// grant reads the account before it asks anything.
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "boite@example.org", "--name", "Deux"); r.code != exitRefused ||
		!strings.Contains(r.errOut, "zmprov ne lit pas le compte boite@example.org : ERROR: service.FAILURE (system failure: ldap down) ; rien n'est demandé") ||
		len(r.term.asked) != 0 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	// What zmprov prints must be one account, the one asked for when asked by its identifier.
	d.set(func() {
		d.zmprovDown, d.zmprovSays = "", "# name boite@example.org\nzimbraId: acct-1\nzimbraId: acct-2\n"
	})
	if r := cmd("revoke", "--account", "boite@example.org"); r.code != exitRefused || !strings.Contains(r.errOut, "pas un nom et un identifiant") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	// Past 64 KiB, what zmprov prints is not read.
	d.set(func() { d.zmprovSays = strings.Repeat("x", 64<<10) + "\n# name boite@example.org\nzimbraId: acct-1\n" })
	if r := cmd("revoke", "--account", "boite@example.org"); r.code != exitRefused || !strings.Contains(r.errOut, "pas un nom et un identifiant") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	d.set(func() { d.zmprovSays = "" })

	// No account opens alone: its domain closed, its grant revoked, grant reads the account, and
	// stops at the door. Opened again and activated, by its identifier, it goes on.
	if r := cmd("close", "--domain", "example.org"); r.code != exitOK ||
		!strings.Contains(r.out, "retirée, domaine fermé : "+one.ID+"  boite@example.org  « Un »\n") || len(grants(t, state)) != 0 {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "alias@example.org", "--name", "Deux"); r.code != exitRefused ||
		!strings.Contains(r.errOut, "la porte est fermée pour boite@example.org : son domaine s'ouvre par mcp open --domain, puis son utilisateur active le MCP dans ses préférences") ||
		len(r.term.asked) != 0 {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
	if r := cmd("open", "--domain", "example.org"); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	activate(t, state, "acct-1", "boite@example.org")
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "alias@example.org", "--name", "Deux"); r.code != exitOK ||
		!strings.Contains(r.out, "alias@example.org est une autre adresse de boite@example.org : l'autorisation est écrite pour boite@example.org") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	// Through the alias, revoke takes the grants of the account.
	r = cmd("revoke", "--account", "alias@example.org")
	if r.code != exitOK || !strings.Contains(r.out, "alias@example.org est une autre adresse de boite@example.org : ses autorisations sont celles du compte acct-1\n") ||
		!strings.Contains(r.out, "retirée : ") || !strings.Contains(r.out, "  boite@example.org  « Deux »") || strings.Contains(r.out, one.ID) ||
		len(grants(t, state)) != 0 {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
}

// close --domain X deactivates, by their identifier, the accounts renamed into X since their grant
// or their activation, and revokes their grants, as those of the accounts of X: each live grant's
// account and each account activated whose address written is outside X is read in the core by its
// identifier. One that cannot be read is named, and never taken for an account outside X.
func TestCloseDomainCatchesRenamed(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	cmd := func(args ...string) result {
		t.Helper()
		return play(t, nil, append([]string{"mcp", args[0], "-config", cfg}, args[1:]...)...)
	}
	doorOf := func() grant.Door {
		t.Helper()
		s, _ := grant.Open(state)
		door, err := s.Door()
		if err != nil {
			t.Fatal(err)
		}
		return door
	}
	moved := grantNamed(t, cfg, state, "Un") // acct-1, written boite@example.org
	// A second account, granted at autre@example.org, that stays in example.org.
	d.set(func() {
		d.name, d.id, d.asps, d.created = "autre@example.org", "acct-2", map[string]string{}, map[string]int64{}
	})
	activate(t, state, "acct-2", "autre@example.org")
	if r := play(t, typing(), "mcp", "grant", "-config", cfg, "--account", "autre@example.org", "--name", "Reste"); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	d.set(func() { d.name, d.id = "boite@example.org", "acct-1" })
	// A third, activated at y@example.org, without a grant.
	activate(t, state, "acct-y", "y@example.org")
	// A grant no longer live, of an account no longer active, is not read: an account renamed since
	// cannot use it.
	activate(t, state, "acct-d", "d@example.org")
	s0, _ := grant.Open(state)
	if _, dead, err := s0.Create(grant.Terms{Account: "acct-d", Address: "d@example.org", Name: "Morte", Scopes: moved.Scopes, Caps: grant.DefaultCaps},
		[]byte("x"), grant.Span(grant.DefaultLifetime)); err != nil || s0.MarkDead(dead.ID, "account.AUTH_FAILED") != nil {
		t.Fatal(err)
	}
	// Inactive by a door of the first format, which opened it alone, its grant left: a closure by a
	// command would have revoked it.
	if err := os.Remove(activationPath(state, "acct-d")); err != nil {
		t.Fatal(err)
	}
	d.set(func() { d.others["d@ailleurs.example"] = "acct-d" })
	// A fourth, granted in the domain closed itself: closed by the domain, never read.
	s, _ := grant.Open(state)
	if _, _, err := s.Create(grant.Terms{Account: "acct-z", Address: "z@ailleurs.example", Name: "Z", Scopes: moved.Scopes, Caps: grant.DefaultCaps},
		[]byte("x"), grant.Span(grant.DefaultLifetime)); err == nil {
		t.Fatal("created behind a closed door")
	}
	s.OpenDomain("ailleurs.example", grant.DefaultPolicy())
	s.Activate("acct-z", "z@ailleurs.example")
	if _, _, err := s.Create(grant.Terms{Account: "acct-z", Address: "z@ailleurs.example", Name: "Z", Scopes: moved.Scopes, Caps: grant.DefaultCaps},
		[]byte("x"), grant.Span(grant.DefaultLifetime)); err != nil {
		t.Fatal(err)
	}

	// acct-1 and acct-y are renamed from example.org into ailleurs.example.
	d.set(func() {
		delete(d.others, "boite@example.org")
		delete(d.others, "y@example.org")
		d.others["boite@ailleurs.example"], d.others["y@ailleurs.example"] = "acct-1", "acct-y"
		d.name = "boite@ailleurs.example"
	})
	// acct-1 has a grant written since, under its new name: the domain closes that one, and the
	// account, which has another outside it, is read all the same.
	after, _, err := s.Create(grant.Terms{Account: "acct-1", Address: "boite@ailleurs.example", Name: "Après", Scopes: moved.Scopes, Caps: grant.DefaultCaps},
		[]byte("x"), grant.Span(grant.DefaultLifetime))
	if err != nil {
		t.Fatal(err)
	}
	d.set(func() { d.zmprovCalls = nil })
	r := cmd("close", "--domain", "ailleurs.example")
	if r.code != exitOK || !strings.Contains(r.out, "désactivé aussi, renommé dans ailleurs.example : boite@ailleurs.example (compte acct-1, écrit boite@example.org)\n") ||
		!strings.Contains(r.out, "désactivé aussi, renommé dans ailleurs.example : y@ailleurs.example (compte acct-y, écrit y@example.org)\n") ||
		!strings.Contains(r.out, "désactivés aussi : z@ailleurs.example (leur utilisateur réactive le MCP quand le domaine rouvre)\n") ||
		!strings.Contains(r.out, "retirée, domaine fermé : "+after.ID+"  boite@ailleurs.example  « Après »\n") ||
		!strings.Contains(r.out, "retirée, domaine fermé : "+moved.ID+"  boite@example.org  « Un »\n") ||
		!strings.Contains(r.out, "  z@ailleurs.example  « Z »\n") || strings.Count(r.out, "retirée, domaine fermé : ") != 3 ||
		!strings.Contains(r.out, "leurs mots de passe d'application « MCP — » restent dans les comptes") ||
		strings.Count(r.out, "désactivé aussi") != 2 || strings.Contains(r.out, "non relu") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	door := doorOf()
	if door.OpensFor("acct-1", "boite@example.org") || door.OpensFor("acct-y", "y@example.org") || !door.OpensFor("acct-2", "autre@example.org") ||
		door.OpensFor("acct-z", "z@ailleurs.example") {
		t.Fatalf("door %+v", door)
	}
	// Deactivated, not closed: the domain reopened, each activates again, without the administrator.
	if len(door.ClosedByID) != 0 || len(door.Active) != 1 || door.Active[0].Account != (grant.Account{ID: "acct-2", Address: "autre@example.org"}) {
		t.Fatalf("door %+v", door)
	}
	left := grants(t, state)
	if len(left) != 2 || left[0].Account != "acct-2" || left[1].Account != "acct-d" {
		t.Fatalf("grants left %+v", left)
	}
	// One line for the closure, then one per grant revoked, with its reason.
	trail := trailOf(t, state)
	lines := trail[len(trail)-4:]
	if lines[0].Action != audit.ActionDoor || lines[0].Result != audit.ResultOK || !strings.Contains(lines[0].Detail, "closing; door: ") {
		t.Fatalf("audit %s", jsonOf(lines[0]))
	}
	for _, l := range lines[1:] {
		if l.Action != audit.ActionRevoke || l.Code != string(grant.RevokedDomainClosed) || l.Result != audit.ResultOK || l.Grant == nil ||
			l.Detail != "file removed, domain closed; \"MCP — "+l.Grant.Name+"\" (app_password) stays in the account" {
			t.Fatalf("audit %s", jsonOf(l))
		}
	}
	var keys []string
	for _, c := range d.zmprovCallsNow() {
		keys = append(keys, c[2])
	}
	if slices.Sort(keys); !slices.Equal(keys, []string{"acct-1", "acct-2", "acct-y"}) {
		t.Fatalf("zmprov read %q", keys)
	}
	// Deactivated, their grants revoked: nothing of them to read again.
	d.set(func() { d.zmprovCalls = nil })
	r = cmd("close", "--domain", "ailleurs.example")
	if calls := d.zmprovCallsNow(); r.code != exitOK || len(calls) != 1 || calls[0][2] != "acct-2" {
		t.Fatalf("%d %q %q", r.code, r.out, calls)
	}

	// Asked by its identifier, zmprov must give that account: another is not read.
	d.set(func() { d.zmprovSays = "# name autre@ailleurs.example\nzimbraId: acct-other\n" })
	if r := cmd("close", "--domain", "ailleurs.example"); r.code != exitRefused ||
		!strings.Contains(r.out, "non relu : le compte acct-2 (autre@example.org), son domaine d'aujourd'hui n'est pas connu : zmprov ne lit pas le compte acct-2 : il rend le compte acct-other\n") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	d.set(func() { d.zmprovSays = "" })
	if !doorOf().OpensFor("acct-2", "autre@example.org") {
		t.Fatal("closed on another account's word")
	}

	// An account the core does not give any more: named, left as the door had it, and the command
	// fails so that the administrator looks.
	d.set(func() { delete(d.others, "autre@example.org") })
	if r := cmd("close", "--domain", "ailleurs.example"); r.code != exitRefused ||
		!strings.Contains(r.out, "non relu : le compte acct-2 (autre@example.org), son domaine d'aujourd'hui n'est pas connu : ") ||
		!strings.Contains(r.errOut, "1 compte(s) non relu(s) dans le cœur, peut-être renommé(s) dans ailleurs.example : mcp close --account, ou mcp revoke --id, pour chacun") ||
		!strings.Contains(r.out, "porte : ") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if !doorOf().OpensFor("acct-2", "autre@example.org") {
		t.Fatal("an account not read was closed as if read")
	}
	trail = trailOf(t, state)
	if last := trail[len(trail)-1]; last.Result != audit.ResultError || !strings.Contains(last.Detail, "closing; door: ") || !strings.Contains(last.Detail, "not read again") {
		t.Fatalf("audit %s", jsonOf(last))
	}

	// Activated in example.org, renamed into ailleurs.example, both open: closing ailleurs.example
	// revoked the grant written for example.org, and reopening it gives that grant back to nobody.
	d.set(func() { d.others["autre@example.org"] = "acct-2" })
	if r := cmd("open", "--domain", "ailleurs.example"); r.code != exitOK {
		t.Fatal(r.errOut)
	}
	activate(t, state, "acct-1", "boite@ailleurs.example")
	if s.Holds(moved.ID) || s.Holds(after.ID) || !doorOf().OpensFor("acct-1", "boite@ailleurs.example") {
		t.Fatal("a grant revoked came back")
	}
}

// list says which grant is of no current activation: its file is there, and it never serves again.
func TestListSaysEarlierActivation(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	old := grantNamed(t, cfg, state, "Un")
	if err := os.WriteFile(filepath.Join(state, "door.json"), []byte(`{"domains":["example.org"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	activate(t, state, "acct-1", "boite@example.org")
	fresh := grantNamed(t, cfg, state, "Deux")
	r := play(t, nil, "mcp", "list", "-config", cfg)
	if r.code != exitOK ||
		!strings.Contains(r.out, old.ID+"  boite@example.org  « Un »  refusée, hors de l'activation en cours du compte : elle ne servira plus\n") ||
		!strings.Contains(r.out, fresh.ID+"  boite@example.org  « Deux »  vivante\n") {
		t.Fatalf("%d %q", r.code, r.out)
	}
}

// A door that cannot be read, or an account's activation, refuses the grants it judges: the list
// says so, and never calls them live. An activation that cannot be read is named, with what removing
// it does, and the others are listed all the same.
func TestListSaysUnreadableDoor(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	g := grantNamed(t, cfg, state, "Un")
	activate(t, state, "acct-2", "autre@example.org")
	list := func() result {
		t.Helper()
		r := play(t, nil, "mcp", "list", "-config", cfg)
		if r.code != exitOK {
			t.Fatalf("%d %q", r.code, r.errOut)
		}
		return r
	}
	mine := activationPath(state, "acct-1")
	raw, _ := os.ReadFile(mine)
	os.WriteFile(mine, []byte("{"), 0o600)
	name := filepath.Base(mine)
	if r := list(); !strings.Contains(r.out, " ; comptes activés : autre@example.org [compte acct-2] ; activations illisibles : 1\n") ||
		!strings.Contains(r.out, "activation illisible : activations/"+name+": grant: corrupt file "+name+": unexpected EOF "+
			"(son compte reste fermé ; retirer ce fichier le désactive)\n") ||
		!strings.Contains(r.out, g.ID+"  boite@example.org  « Un »  activation de son compte illisible : refusée tant qu'elle l'est\n") {
		t.Fatalf("%q", r.out)
	}
	os.WriteFile(mine, raw, 0o600)
	door := filepath.Join(state, "door.json")
	good, _ := os.ReadFile(door)
	os.WriteFile(door, []byte("{"), 0o600)
	if r := list(); !strings.HasPrefix(r.out, "porte : illisible, fermée pour tous (") ||
		!strings.Contains(r.out, g.ID+"  boite@example.org  « Un »  porte illisible : refusée tant qu'elle l'est\n") ||
		strings.Contains(r.out, "vivante") {
		t.Fatalf("%q", r.out)
	}
	os.WriteFile(door, good, 0o600)
	if r := list(); !strings.Contains(r.out, g.ID+"  boite@example.org  « Un »  vivante\n") {
		t.Fatalf("%q", r.out)
	}
}

// A closure of one account that door.json, at its bound, cannot hold is refused, and removes
// nothing; the refusal names what cuts the account without growing the file, and that works.
func TestCloseAccountAtTheDoorsBound(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	cmd := func(args ...string) result {
		t.Helper()
		return play(t, nil, append([]string{"mcp", args[0], "-config", cfg}, args[1:]...)...)
	}
	one := grantNamed(t, cfg, state, "Un")
	// Closures one by one up to the bound, written compact: readable, but the store's own writing,
	// indented, no longer fits.
	doorFile := filepath.Join(state, "door.json")
	raw, err := os.ReadFile(doorFile)
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSuffix(strings.TrimSpace(string(raw)), "}")
	var closed []string
	size := len(head) + len(`,"closed_by_id":[]}`) - 1 // less the comma before the first
	for i := 0; ; i++ {
		next := fmt.Sprintf(`{"id":"acct-c%06d","address":"c%06d@example.net"}`, i, i)
		if size+1+len(next) > 1<<20 {
			break
		}
		closed, size = append(closed, next), size+1+len(next)
	}
	full := []byte(head + `,"closed_by_id":[` + strings.Join(closed, ",") + "]}")
	if err := os.WriteFile(doorFile, full, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := cmd("list"); r.code != exitOK {
		t.Fatalf("the door at its bound is not read: %d %q", r.code, r.errOut)
	}

	r := cmd("close", "--account", "boite@example.org")
	if r.code != exitRefused || !strings.Contains(r.errOut, "the change would write a file larger than the store reads") ||
		!strings.Contains(r.errOut, "la fermeture n'est pas faite, rien n'est retiré. mcp revoke --account boite@example.org "+
			"retire ses autorisations sans grossir door.json, le compte restant activé ; mcp open --account") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if after, _ := os.ReadFile(doorFile); string(after) != string(full) {
		t.Fatal("door changed")
	}
	if g := grants(t, state); len(g) != 1 || g[0].ID != one.ID {
		t.Fatal("removed by a refused closure")
	}
	// What the refusal names cuts the account.
	if r := cmd("revoke", "--account", "boite@example.org"); r.code != exitOK || len(grants(t, state)) != 0 {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
}

// A file a closure could not read is named with the command that removes it: by its identifier
// when its name is one, which removes it, unread; with every grant otherwise. An identifier not
// written as the store writes them is refused, and touches nothing.
func TestRevokeUnreadableByID(t *testing.T) {
	d := newMailboxd(t)
	cfg, state := setup(t, d)
	cmd := func(args ...string) result {
		t.Helper()
		return play(t, nil, append([]string{"mcp", args[0], "-config", cfg}, args[1:]...)...)
	}
	one := grantNamed(t, cfg, state, "Un")
	bad := strings.Repeat("b", 32)
	grants := filepath.Join(state, "grants")
	os.WriteFile(filepath.Join(grants, bad+".json"), []byte("{"), 0o600)
	os.WriteFile(filepath.Join(grants, "Notes.json"), []byte("{"), 0o600)
	byID := "(mcp revoke --id " + bad + " le retire)"
	r := cmd("close", "--account", "boite@example.org")
	if r.code != exitOK || !strings.Contains(r.out, "retirée, compte fermé : "+one.ID) ||
		!strings.Contains(r.out, "laissé, illisible : "+bad+".json: grant: corrupt file "+bad+": unexpected EOF "+byID+"\n") ||
		!strings.Contains(r.out, "Notes.json: grant: no such grant (mcp revoke --all le retire)\n") {
		t.Fatalf("%d %q", r.code, r.out)
	}
	if r := cmd("list"); !strings.Contains(r.out, "illisible : "+bad+".json: grant: corrupt file "+bad+": unexpected EOF "+byID+"\n") {
		t.Fatalf("%q", r.out)
	}

	// Malformed identifiers: refused before the store is opened.
	snapshot := func() string {
		t.Helper()
		var b strings.Builder
		for _, dir := range []string{filepath.Dir(state), state, grants} {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				info, _ := e.Info()
				fmt.Fprintf(&b, "%s/%s %d %v\n", dir, e.Name(), info.Size(), info.ModTime())
			}
		}
		return b.String()
	}
	os.WriteFile(filepath.Join(filepath.Dir(state), bad+".json"), []byte("{}"), 0o600) // a decoy, outside the store
	before := snapshot()
	for _, id := range []string{"../" + bad, "../../" + bad, "grants/" + bad, strings.ToUpper(bad), bad[:31], bad + "b", "Notes", bad + ".json", " " + bad} {
		r := cmd("revoke", "--id", id)
		if r.code != exitUsage || r.out != "" || !strings.Contains(r.errOut, "--id prend l'identifiant d'une autorisation, 32 chiffres hexadécimaux minuscules") {
			t.Errorf("%q: %d %q %q", id, r.code, r.out, r.errOut)
		}
	}
	if after := snapshot(); after != before {
		t.Fatalf("touched:\n%s\nwas:\n%s", after, before)
	}

	// The command the closure gave removes the file, unread, and the audit log says so.
	r = cmd("revoke", "--id", bad)
	if r.code != exitOK || !strings.HasPrefix(r.out, "retiré, illisible : "+bad+" (grant: corrupt file "+bad+": unexpected EOF)\n") ||
		!strings.Contains(r.out, "la page Applications connectées du webmail retire celui qu'aucune autorisation ne tient") {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	if _, err := os.Stat(filepath.Join(grants, bad+".json")); !os.IsNotExist(err) {
		t.Fatalf("still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(grants, "Notes.json")); err != nil {
		t.Fatalf("another file removed: %v", err)
	}
	lines := actsOf(trailOf(t, state), audit.ActionRevoke)
	last := lines[len(lines)-1]
	if last.Grant == nil || last.Grant.ID != bad || last.Result != audit.ResultOK ||
		last.Detail != "unreadable file removed (grant: corrupt file "+bad+": unexpected EOF); its application password, if it has one, stays in the account" {
		t.Fatalf("%+v", last)
	}
	if r := cmd("revoke", "--id", bad); r.code != exitRefused || !strings.Contains(r.errOut, "aucune autorisation") {
		t.Fatalf("%d %q", r.code, r.errOut)
	}
}

// suArguments reads su's arguments as getopt_long does by default: an option wherever it stands,
// until "--", which ends them; -c, -g, -G, -s and -w take the next argument as their value. It
// gives the options, each followed by its value, and the other arguments, in their order.
func suArguments(args []string) (options, rest []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return options, append(rest, args[i+1:]...)
		case a == "-" || !strings.HasPrefix(a, "-"):
			rest = append(rest, a)
		case strings.Contains("cgGsw", strings.TrimPrefix(a, "-")) && len(a) == 2 && i+1 < len(args):
			options = append(options, a, args[i+1])
			i++
		default:
			options = append(options, a)
		}
	}
	return options, rest
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/modules"
)

const (
	gestureModule = "gateway-testmodule"
	gestureSum    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	gestureUID    = 4242
)

// modulesSetup writes a configuration on the Go core, its state and audit log in a test's directory;
// the vouching of a module gives the test module's manifest, as its package under /usr/lib would
// (the VM tests the real one), with sum as its digest, or fails with refused.
func modulesSetup(t *testing.T) (configPath, state string, sum *string, refused *error) {
	t.Helper()
	dir := t.TempDir()
	state = filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath = filepath.Join(dir, "gateway.json")
	writeConfig(t, configPath, config{Core: coreGo, CoreSocket: filepath.Join(dir, "core.sock"), State: state,
		Audit: filepath.Join(dir, "audit.jsonl"), Zmprov: filepath.Join(dir, "no-zmprov"), ZimbraUser: currentUser(),
		ModulesKeys: filepath.Join(dir, "keys")})
	raw, err := os.ReadFile("../../internal/gateway/modules/testdata/module.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := modules.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	sum, refused = new(string), new(error)
	*sum = gestureSum
	former := vouchCandidate
	vouchCandidate = func(cfg *config, _ *modules.State, id string) (modules.Manifest, string, uint32, error) {
		if cfg.ModulesKeys == "" {
			t.Error("vouched without modules_keys")
		}
		if *refused != nil {
			return modules.Manifest{}, "", 0, *refused
		}
		if id != m.ID {
			return modules.Manifest{}, "", 0, modules.ErrManifest
		}
		return m, *sum, gestureUID, nil
	}
	t.Cleanup(func() { vouchCandidate = former })
	return configPath, state, sum, refused
}

// stateOf is the modules' state of a setup, as the gateway reads it.
func stateOf(t *testing.T, state string) *modules.State {
	t.Helper()
	s, err := grant.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	files, err := s.Files(modules.StateDirs...)
	if err != nil {
		t.Fatal(err)
	}
	return modules.NewState(files)
}

func recordOf(t *testing.T, state string) *modules.Record {
	t.Helper()
	r, err := stateOf(t, state).Record(gestureModule)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func approvedOf(t *testing.T, state string) string {
	t.Helper()
	r := recordOf(t, state)
	if r == nil {
		return "inactive"
	}
	return scopesText(r.Approved)
}

// An activation approves the required scopes and those named, keeps at the next one those approved
// before that the manifest still has, and writes its intention, then its result. A scope its
// manifest has not, or a vouching that fails, writes nothing but the lines that say so.
func TestModulesActivate(t *testing.T) {
	cfg, state, _, refused := modulesSetup(t)
	r := play(t, nil, "modules", "activate", "-config", cfg, gestureModule, "contacts.read")
	if r.code != exitOK || r.out != "module gateway-testmodule actif : uid 4242 ; portées approuvées : "+
		"mail.search,mail.read,contacts.read\n" {
		t.Fatalf("%d %q %q", r.code, r.out, r.errOut)
	}
	rec := recordOf(t, state)
	if rec == nil || rec.ManifestSHA != gestureSum || rec.UID != gestureUID || rec.Gesture != "activate" ||
		rec.At.IsZero() {
		t.Fatalf("%+v", rec)
	}
	lines := actsOf(trailOf(t, state), audit.ActionModuleActivate)
	if len(lines) != 2 || lines[0].Phase != audit.PhaseIntention || lines[1].ID != lines[0].ID ||
		lines[0].Detail != "activating; scopes named: contacts.read" || lines[1].Result != audit.ResultOK ||
		lines[1].Detail != "version 0.1.0, manifest sha256 "+gestureSum+", uid 4242; approved: mail.search,mail.read,"+
			"contacts.read" || jsonOf(lines[1].Target) != `{"type":"module","nom":"gateway-testmodule"}` ||
		lines[0].Admin == nil || *lines[0].Admin != runner(t, os.Getenv("SUDO_USER")) {
		t.Fatalf("%s", jsonOf(lines))
	}
	if r := play(t, nil, "modules", "activate", "-config", cfg, gestureModule); r.code != exitOK ||
		approvedOf(t, state) != "mail.search,mail.read,contacts.read" {
		t.Fatalf("again: %d %q %s", r.code, r.errOut, approvedOf(t, state))
	}

	// A scope known, not in the manifest: refused, the activation as it was.
	before := *recordOf(t, state)
	r = play(t, nil, "modules", "activate", "-config", cfg, gestureModule, "calendar.read")
	if r.code != exitRefused || !strings.Contains(r.errOut, "calendar.read n’est pas une portée de son manifeste") ||
		r.out != "" {
		t.Fatalf("not in the manifest: %d %q", r.code, r.errOut)
	}
	if after := recordOf(t, state); !after.At.Equal(before.At) {
		t.Fatalf("written: %+v", after)
	}
	*refused = modules.ErrSignature
	r = play(t, nil, "modules", "activate", "-config", cfg, gestureModule)
	if r.code != exitRefused || !strings.Contains(r.errOut, "module gateway-testmodule refusé : ") {
		t.Fatalf("not signed: %d %q", r.code, r.errOut)
	}
	lines = actsOf(trailOf(t, state), audit.ActionModuleActivate)
	if len(lines) != 8 || lines[5].Result != audit.ResultError || lines[7].Result != audit.ResultError ||
		!strings.Contains(lines[7].Detail, "signature") {
		t.Fatalf("%s", jsonOf(lines[4:]))
	}
}

// A command written wrong is no act: usage, and no line.
func TestModulesUsage(t *testing.T) {
	cfg, state, _, _ := modulesSetup(t)
	for _, args := range [][]string{
		{"activate"}, {"activate", "Gateway-TestModule"}, {"activate", gestureModule, "mail.write"},
		{"approve", gestureModule}, {"withdraw", gestureModule, "mail.read", "mail.read"},
		{"available", gestureModule, "example.org"}, {"available", gestureModule, "example.org", "yes"},
		{"available", gestureModule, "pas un domaine", "+"}, {"remove"}, {"remove", gestureModule, "again"},
		{"off", "now"}, {"list", "all"}, {"require-second-factor", "example.org"},
		{"require-second-factor", "example.org", "true"}, {"require-second-factor", "a@example.org", "on"},
	} {
		r := play(t, nil, append([]string{"modules", args[0], "-config", cfg}, args[1:]...)...)
		if r.code != exitUsage || r.out != "" {
			t.Errorf("%v: %d %q %q", args, r.code, r.out, r.errOut)
		}
	}
	if r := play(t, nil, "modules", "start", "-config", cfg); r.code != exitUsage ||
		!strings.Contains(r.errOut, "fluid-ng-gateway modules require-second-factor") {
		t.Errorf("no such gesture: %d %q", r.code, r.errOut)
	}
	if _, err := os.Stat(auditPath(state)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a line for a usage error: %v", err)
	}
}

// Scopes approved, withdrawn: what the gateway reads at the next call. Approving takes the manifest
// activated alone; neither gesture acts on a module not active.
func TestModulesScopes(t *testing.T) {
	cfg, state, sum, _ := modulesSetup(t)
	if r := play(t, nil, "modules", "approve", "-config", cfg, gestureModule, "contacts.read"); r.code != exitRefused ||
		!strings.Contains(r.errOut, "le module gateway-testmodule n’est pas actif (modules activate)") {
		t.Fatalf("not active: %d %q", r.code, r.errOut)
	}
	if r := play(t, nil, "modules", "withdraw", "-config", cfg, gestureModule, "mail.read"); r.code != exitRefused ||
		recordOf(t, state) != nil {
		t.Fatalf("not active: %d %q", r.code, r.errOut)
	}
	play(t, nil, "modules", "activate", "-config", cfg, gestureModule)
	r := play(t, nil, "modules", "withdraw", "-config", cfg, gestureModule, "mail.read", "contacts.read")
	if r.code != exitOK || r.out != "module gateway-testmodule : portées approuvées : mail.search\n" ||
		approvedOf(t, state) != "mail.search" || recordOf(t, state).Gesture != "withdraw" {
		t.Fatalf("withdraw: %d %q %q %s", r.code, r.out, r.errOut, approvedOf(t, state))
	}
	r = play(t, nil, "modules", "approve", "-config", cfg, gestureModule, "user.confirm", "mail.read")
	if r.code != exitOK || approvedOf(t, state) != "mail.search,mail.read,user.confirm" {
		t.Fatalf("approve: %d %q %s", r.code, r.errOut, approvedOf(t, state))
	}
	*sum = strings.Repeat("f", 64)
	r = play(t, nil, "modules", "approve", "-config", cfg, gestureModule, "contacts.read")
	if r.code != exitRefused || !strings.Contains(r.errOut, "son manifeste a changé depuis son activation") ||
		approvedOf(t, state) != "mail.search,mail.read,user.confirm" {
		t.Fatalf("another manifest: %d %q", r.code, r.errOut)
	}
	trail := trailOf(t, state)
	withdrawn := actsOf(trail, audit.ActionModuleWithdrawScopes)
	if len(withdrawn) != 2 || withdrawn[0].Result != audit.ResultError || withdrawn[1].Phase != "" ||
		withdrawn[1].Result != audit.ResultOK ||
		withdrawn[1].Detail != "withdrawing: mail.read,contacts.read; approved: mail.search" {
		t.Fatalf("%s", jsonOf(withdrawn))
	}
	approved := actsOf(trail, audit.ActionModuleApprove)
	if len(approved) != 6 || approved[3].Detail != "approved: mail.search,mail.read,user.confirm" ||
		approved[5].Result != audit.ResultError {
		t.Fatalf("%s", jsonOf(approved))
	}
}

// A module offered to a domain or an account: + and ! open, with their intention; - and none close,
// with one line. list says it all.
func TestModulesAvailable(t *testing.T) {
	cfg, state, _, _ := modulesSetup(t)
	s := stateOf(t, state)
	steps := []struct {
		args []string
		out  string
	}{
		{[]string{"Example.ORG", "+"}, "module gateway-testmodule : + pour example.org (avant : none)\n"},
		{[]string{"User@Example.org", "-"}, "module gateway-testmodule : - pour user@example.org (avant : none)\n"},
		{[]string{"example.org", "!"}, "module gateway-testmodule : ! pour example.org (avant : +)\n"},
	}
	for _, st := range steps {
		r := play(t, nil, append([]string{"modules", "available", "-config", cfg, gestureModule}, st.args...)...)
		if r.code != exitOK || r.out != st.out {
			t.Fatalf("%v: %d %q %q", st.args, r.code, r.out, r.errOut)
		}
	}
	if a, ok, err := s.Available(gestureModule, "user@example.org"); a != modules.OffOffer || !ok || err != nil {
		t.Fatalf("the account: %q %v %v", a, ok, err)
	}
	if a, _, _ := s.Available(gestureModule, "other@example.org"); a != modules.Mandatory {
		t.Fatalf("the domain: %q", a)
	}
	play(t, nil, "modules", "activate", "-config", cfg, gestureModule)
	r := play(t, nil, "modules", "list", "-config", cfg)
	want := []string{"modules : pas de coupure",
		"gateway-testmodule  uid 4242  portées approuvées : mail.search,mail.read",
		"    manifeste sha256 " + gestureSum + " ; activate le ",
		"example.org  gateway-testmodule  !",
		"user@example.org  gateway-testmodule  -",
		"aucun domaine ne demande de second facteur au consentement", ""}
	got := strings.Split(r.out, "\n")
	if r.code != exitOK || len(got) != len(want) || !strings.HasPrefix(got[2], want[2]) {
		t.Fatalf("list: %d %q", r.code, r.out)
	}
	got[2] = want[2]
	if !slices.Equal(got, want) {
		t.Fatalf("list: %q", r.out)
	}
	r = play(t, nil, "modules", "available", "-config", cfg, gestureModule, "user@example.org", "none")
	if r.code != exitOK {
		t.Fatalf("none: %d %q", r.code, r.errOut)
	}
	if a, _, _ := s.Available(gestureModule, "user@example.org"); a != modules.Mandatory {
		t.Fatalf("the account's line stays: %q", a)
	}
	lines := actsOf(trailOf(t, state), audit.ActionModuleAvailable)
	if len(lines) != 6 || lines[0].Phase != audit.PhaseIntention ||
		lines[1].Detail != "domain example.org: + (before: none)" ||
		lines[2].Phase != "" || lines[2].Account == nil || lines[2].Account.Address != "user@example.org" ||
		lines[2].Detail != "account user@example.org: - (before: none)" || lines[3].Phase != audit.PhaseIntention ||
		lines[5].Phase != "" || lines[5].Detail != "account user@example.org: none (before: -)" {
		t.Fatalf("%s", jsonOf(lines))
	}
}

// The cut of every module, ended: list says each; the cut writes one line, its end an intention
// and a result. With the audit log not writable, the cut is done and said; its end is not done.
func TestModulesCut(t *testing.T) {
	cfg, state, _, _ := modulesSetup(t)
	s := stateOf(t, state)
	if r := play(t, nil, "modules", "off", "-config", cfg); r.code != exitOK ||
		r.out != "tous les modules sont coupés : modules on lève la coupure\n" {
		t.Fatalf("off: %d %q %q", r.code, r.out, r.errOut)
	}
	if off, err := s.Off(); !off || err != nil {
		t.Fatalf("not cut: %v", err)
	}
	if r := play(t, nil, "modules", "list", "-config", cfg); !strings.HasPrefix(r.out,
		"modules : tous sont coupés (modules on lève la coupure)\naucun module actif\naucune offre : ") {
		t.Fatalf("list: %q", r.out)
	}
	r := play(t, nil, "modules", "on", "-config", cfg)
	if r.code != exitOK || r.out != "les modules ne sont plus coupés\n" {
		t.Fatalf("on: %d %q %q", r.code, r.out, r.errOut)
	}
	trail := trailOf(t, state)
	cut, ended := actsOf(trail, audit.ActionModuleOff), actsOf(trail, audit.ActionModuleOn)
	if len(cut) != 1 || cut[0].Detail != "cutting every module; not cut before" || len(ended) != 2 ||
		ended[0].Phase != audit.PhaseIntention || ended[1].Detail != "cut before" {
		t.Fatalf("%s\n%s", jsonOf(cut), jsonOf(ended))
	}

	dirInstead(t, auditPath(state))
	r = play(t, nil, "modules", "off", "-config", cfg)
	if off, _ := s.Off(); r.code != exitRefused || !off ||
		!strings.Contains(r.errOut, "journal d'audit : la ligne n'a pas pu être écrite (") ||
		!strings.HasSuffix(r.errOut, ") ; tous les modules sont coupés\n") {
		t.Fatalf("off, no log: %d %q", r.code, r.errOut)
	}
	r = play(t, nil, "modules", "on", "-config", cfg)
	if off, _ := s.Off(); r.code != exitRefused || !off || !strings.HasSuffix(r.errOut, " ; rien n'est fait\n") {
		t.Fatalf("on, no log: %d %q", r.code, r.errOut)
	}
}

// A domain asks for no second factor at a consent until the gesture says so; asking it
// closes, with one line, no longer asking opens, with its intention. The second factor's line
// goes, and the domain is as before.
func TestModulesSecondFactor(t *testing.T) {
	cfg, state, _, _ := modulesSetup(t)
	s := stateOf(t, state)
	if rules, err := s.Domain("example.org"); rules.RequireSecondFactor || err != nil {
		t.Fatalf("by default: %+v %v", rules, err)
	}
	r := play(t, nil, "modules", "require-second-factor", "-config", cfg, "Example.ORG", "on")
	if r.code != exitOK || r.out != "domaine example.org : un consentement demande un second facteur\n" {
		t.Fatalf("on: %d %q %q", r.code, r.out, r.errOut)
	}
	if rules, _ := s.Domain("example.org"); !rules.RequireSecondFactor {
		t.Fatal("not asked")
	}
	if r := play(t, nil, "modules", "list", "-config", cfg); !strings.HasSuffix(r.out,
		"second facteur au consentement : example.org\n") {
		t.Fatalf("list: %q", r.out)
	}
	r = play(t, nil, "modules", "require-second-factor", "-config", cfg, "example.org", "off")
	if r.code != exitOK || !strings.Contains(r.out, "un mot de passe récent, sans second facteur") {
		t.Fatalf("off: %d %q %q", r.code, r.out, r.errOut)
	}
	rules, err := s.Domains()
	if err != nil || len(rules) != 0 {
		t.Fatalf("the line stays: %+v %v", rules, err)
	}
	lines := actsOf(trailOf(t, state), audit.ActionModuleSecondFactor)
	if len(lines) != 3 || lines[0].Phase != "" || lines[0].Detail != "require_second_factor: on (before: off)" ||
		jsonOf(lines[0].Target) != `{"type":"domain","nom":"example.org"}` || lines[1].Phase != audit.PhaseIntention ||
		lines[2].Detail != "require_second_factor: off (before: on)" {
		t.Fatalf("%s", jsonOf(lines))
	}
}

// A module removed: its activation goes; removed again, it was not active. Without modules_keys,
// no module is activated.
func TestModulesRemove(t *testing.T) {
	cfg, state, _, _ := modulesSetup(t)
	play(t, nil, "modules", "activate", "-config", cfg, gestureModule)
	r := play(t, nil, "modules", "remove", "-config", cfg, gestureModule)
	if r.code != exitOK || recordOf(t, state) != nil ||
		r.out != "module gateway-testmodule retiré : ses tickets sont refusés à leur prochain appel\n" {
		t.Fatalf("remove: %d %q %q", r.code, r.out, r.errOut)
	}
	if r := play(t, nil, "modules", "remove", "-config", cfg, gestureModule); r.code != exitOK ||
		r.out != "le module gateway-testmodule n’était pas actif\n" {
		t.Fatalf("again: %d %q", r.code, r.out)
	}
	lines := actsOf(trailOf(t, state), audit.ActionModuleRemove)
	if len(lines) != 2 || lines[0].Detail != "removed" || lines[1].Detail != "not active" ||
		lines[1].Result != audit.ResultOK {
		t.Fatalf("%s", jsonOf(lines))
	}

	// The command's own vouching, without modules_keys: modulesSetup puts the test's back.
	vouchCandidate = realVouch
	c := readConfig(t, cfg)
	c.ModulesKeys = ""
	writeConfig(t, cfg, c)
	r = play(t, nil, "modules", "activate", "-config", cfg, gestureModule)
	if r.code != exitRefused || !strings.Contains(r.errOut, "modules_keys manque : aucune signature de module") ||
		recordOf(t, state) != nil {
		t.Fatalf("no keys: %d %q", r.code, r.errOut)
	}
	var results []string
	for _, e := range actsOf(trailOf(t, state), audit.ActionModuleActivate) {
		results = append(results, e.Result)
	}
	if !slices.Equal(results, []string{"", audit.ResultOK, "", audit.ResultError}) {
		t.Fatalf("activations: %q", results)
	}
}

// realVouch is the vouching the command has outside the tests.
var realVouch = vouchCandidate

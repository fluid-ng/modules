// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/sieverules"
)

// rulesStore is a logged in store whose core has Sieve scripts (none), the tree of folders of the tests with a folder under the inbox, a folder in
// the trash and the labels.
func rulesStore(t *testing.T, setup ...func(*fakeCore)) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f := newStore(t)
	tagsWorld(f)
	f.SieveOn = true
	f.Mailboxes = append(f.Mailboxes, box("u-clients", "Clients", ptr("u-inbox"), "", 8, 0, 0), box("u-old", "Old", ptr("u-trash"), "", 9, 0, 0),
		box("u-banque", "Banque", ptr("u-clients"), "", 10, 0, 0))
	for _, fn := range setup {
		fn(f)
	}
	ctx := ctxFrom("192.0.2.7")
	tok, err := s.Login(ctx, "a@example.org", "right", mail.Device{})
	if err != nil {
		t.Fatal(err)
	}
	return s, f, mail.WithToken(ctx, tok)
}

func (f *fakeCore) addScript(name, content string, active bool) string {
	f.madeScripts++
	id := "sc" + string(rune('a'+f.madeScripts))
	b := sieveBlobOf(content)
	if f.Blobs == nil {
		f.Blobs = map[string]string{}
	}
	f.Blobs[b] = content
	f.Sieve = append(f.Sieve, fakeScript{ID: id, Name: name, Blob: b, Active: active})
	return id
}

func (f *fakeCore) scriptText(id string) string {
	for _, s := range f.Sieve {
		if s.ID == id {
			return f.Blobs[s.Blob]
		}
	}
	return ""
}

func aRule(name, folder string) mail.Rule {
	return mail.Rule{Name: name, Active: true, All: true, Folder: folder,
		Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "banque.example"}}}
}

func TestRulesOfAnAccountWithoutScriptsOrWithoutTheCapability(t *testing.T) {
	s, _, ctx := rulesStore(t)
	rules, err := s.Rules(ctx, mail.Incoming)
	if err != nil || len(rules) != 0 {
		t.Errorf("Rules = %v, %v", rules, err)
	}
	if _, err := s.Rules(ctx, mail.Outgoing); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("the rules of sent mail are not offered: %v", err)
	}
	s2, f2 := newStore(t)
	gestesWorld(f2)
	ctx2 := ctxFrom("192.0.2.7")
	tok, _ := s2.Login(ctx2, "a@example.org", "right", mail.Device{})
	if _, err := s2.Rules(mail.WithToken(ctx2, tok), mail.Incoming); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("without the capability: %v", err)
	}
	if !s.SieveRules() {
		t.Error("the rules of the core are a script")
	}
}

func TestTheFirstRuleMakesTheScriptAndActivatesIt(t *testing.T) {
	s, f, ctx := rulesStore(t)
	r := aRule("Banque", "INBOX/Clients/Banque")
	r.Flagged, r.Tag, r.Stop = true, "Planning", true
	if err := s.SaveRule(ctx, mail.Incoming, "", r); err != nil {
		t.Fatal(err)
	}
	if len(f.Sieve) != 1 || f.Sieve[0].Name != "fluid-ng" || !f.Sieve[0].Active {
		t.Fatalf("scripts = %+v", f.Sieve)
	}
	text := f.scriptText(f.Sieve[0].ID)
	for _, want := range []string{"# fluid-ng:rules 1", "# rule:[Banque]", `addflag ["\\Flagged", "planning"];`, `fileinto :create "INBOX/Clients/Banque";`, "stop;", `require ["fileinto", "mailbox", "imap4flags"]`} {
		if !strings.Contains(text, want) {
			t.Errorf("the script lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "mailboxid") {
		t.Errorf("a rule names its folder, never its identifier:\n%s", text)
	}
	got, err := s.Rules(ctx, mail.Incoming)
	if err != nil || len(got) != 1 || got[0].Name != "Banque" || got[0].Tag != "Planning" || !got[0].Flagged || got[0].Folder != "INBOX/Clients/Banque" {
		t.Errorf("Rules = %+v, %v: the label is read by its name", got, err)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Banque", "")); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("a name taken: %v", err)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", mail.Rule{Name: "Etiquette", Active: true, All: true, Tag: "Nope"}); !errors.Is(err, errRuleNoTag) {
		t.Errorf("a label that is not: %v", err)
	}
}

func TestARuleIsReplacedInPlaceMovedTurnedOffAndDeleted(t *testing.T) {
	s, f, ctx := rulesStore(t)
	for _, n := range []string{"A", "B", "C"} {
		if err := s.SaveRule(ctx, mail.Incoming, "", aRule(n, "Archive")); err != nil {
			t.Fatal(err)
		}
	}
	names := func() string {
		l, _ := s.Rules(ctx, mail.Incoming)
		var out []string
		for _, r := range l {
			out = append(out, r.Name)
		}
		return strings.Join(out, ",")
	}
	if err := s.SaveRule(ctx, mail.Incoming, "B", aRule("B2", "Archive")); err != nil || names() != "A,B2,C" {
		t.Errorf("replaced in place: %s, %v", names(), err)
	}
	if err := s.MoveRule(ctx, mail.Incoming, "C", -1); err != nil || names() != "A,C,B2" {
		t.Errorf("moved up: %s, %v", names(), err)
	}
	if err := s.MoveRule(ctx, mail.Incoming, "A", -1); err != nil || names() != "A,C,B2" {
		t.Errorf("the first does not go higher: %s, %v", names(), err)
	}
	if err := s.ActivateRule(ctx, mail.Incoming, "C", false); err != nil {
		t.Fatal(err)
	}
	if text := f.scriptText(f.Sieve[0].ID); !strings.Contains(text, "allof (false, ") {
		t.Errorf("a rule turned off keeps its test behind a false:\n%s", text)
	}
	l, _ := s.Rules(ctx, mail.Incoming)
	if l[1].Name != "C" || l[1].Active || l[1].Folder != "Archive" || len(l[1].Conditions) != 1 {
		t.Errorf("read back: %+v", l[1])
	}
	if err := s.ActivateRule(ctx, mail.Incoming, "C", true); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRule(ctx, mail.Incoming, "A"); err != nil || names() != "C,B2" {
		t.Errorf("deleted: %s, %v", names(), err)
	}
	if err := s.DeleteRule(ctx, mail.Incoming, "Z"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a rule that is not: %v", err)
	}
	if n := len(f.SieveSets); n != 8 {
		t.Errorf("%d SieveScript/set: one for each gesture that changes something, none for the one that does not", n)
	}
}

const foreignScript = `# Écrit à la main
require ["fileinto", "envelope", "imap4flags"];

# rule:[Liste]
if header :contains "list-id" "x" { fileinto "Listes"; }

if anyof (envelope :is "from" "x@example.org", hasflag "\\Seen") {
    keep;   # un commentaire dans le bloc
}

keep;
`

func TestAScriptWrittenElsewhereIsTakenOverIntact(t *testing.T) {
	s, f, ctx := rulesStore(t)
	id := f.addScript("Mon script", foreignScript, true)
	rules, err := s.Rules(ctx, mail.Incoming)
	if err != nil || len(rules) != 3 {
		t.Fatalf("Rules = %+v, %v", rules, err)
	}
	if !rules[0].Advanced || rules[0].Name != "Liste" || len(rules[0].Unknown) != 1 || rules[1].Name != "Rule 2" || rules[2].Name != "Rule 3" {
		t.Errorf("blocks that are not represented are advanced rules, named: %+v", rules)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Banque", "Archive")); err != nil {
		t.Fatal(err)
	}
	if len(f.Sieve) != 1 || f.Sieve[0].ID != id || !f.Sieve[0].Active {
		t.Fatalf("the script that runs is changed, not another made: %+v", f.Sieve)
	}
	text := f.scriptText(id)
	for _, want := range []string{"# Écrit à la main", `if header :contains "list-id" "x" { fileinto "Listes"; }`, "    keep;   # un commentaire dans le bloc\n}", "# rule:[Rule 2]", `"envelope"`, "# rule:[Banque]"} {
		if !strings.Contains(text, want) {
			t.Errorf("the script lacks %q:\n%s", want, text)
		}
	}
	if err := s.MoveRule(ctx, mail.Incoming, "Banque", -3); err != nil {
		t.Fatal(err)
	}
	if err := s.ActivateRule(ctx, mail.Incoming, "Liste", false); !errors.Is(err, errRuleAdvanced) {
		t.Errorf("a block written elsewhere is not turned off: %v", err)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "Liste", aRule("Liste", "Archive")); !errors.Is(err, errRuleAdvanced) {
		t.Errorf("nor replaced: %v", err)
	}
	if err := s.DeleteRule(ctx, mail.Incoming, "Rule 3"); err != nil {
		t.Fatal(err)
	}
	text = f.scriptText(id)
	if !strings.Contains(text, `if header :contains "list-id" "x" { fileinto "Listes"; }`) || strings.Contains(text, "\nkeep;\n") {
		t.Errorf("one block is gone, the others as they were:\n%s", text)
	}
}

func TestAScriptThatDoesNotReadIsNotTouched(t *testing.T) {
	s, f, ctx := rulesStore(t)
	f.addScript("Cassé", "if header :is \"a\" {", true)
	if _, err := s.Rules(ctx, mail.Incoming); !errors.Is(err, errRulesBroken) {
		t.Errorf("Rules = %v", err)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("A", "")); !errors.Is(err, errRulesBroken) || len(f.SieveSets) != 0 {
		t.Errorf("SaveRule = %v, %d writes", err, len(f.SieveSets))
	}
}

func TestTheScriptThatRunsIsTheOneRead(t *testing.T) {
	s, f, ctx := rulesStore(t)
	f.addScript("Un", "if true { keep; }", false)
	f.addScript("fluid-ng", "# fluid-ng:rules 1\n# rule:[Mien]\nif true {\n    stop;\n}\n", false)
	f.addScript("Trois", "if true { discard; }", false)
	l, _ := s.Rules(ctx, mail.Incoming)
	if len(l) != 1 || l[0].Name != "Mien" {
		t.Errorf("with none active, the webmail's own: %+v", l)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("B", "")); err != nil {
		t.Fatal(err)
	}
	active := ""
	for _, sc := range f.Sieve {
		if sc.Active {
			active = sc.Name
		}
	}
	if active != "fluid-ng" || len(f.Sieve) != 3 {
		t.Errorf("the webmail's script is made the one that runs, nothing else is made: %s, %d scripts", active, len(f.Sieve))
	}
}

func TestTheWritingRefusesWhatChangedMeanwhile(t *testing.T) {
	s, f, ctx := rulesStore(t)
	f.addScript("fluid-ng", "# fluid-ng:rules 1\nif true {\n    stop;\n}\n", true)
	st, err := s.loadRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Sieve[0].Blob = sieveBlobOf("if true { keep; }") // another client wrote it
	f.Blobs[f.Sieve[0].Blob] = "if true { keep; }"
	r := aRule("X", "")
	st.sc.Items = append(st.sc.Items, itemOf(r))
	if err := s.writeScript(ctx, st); !errors.Is(err, errRulesChanged) {
		t.Errorf("writeScript = %v", err)
	}
	if f.scriptText(f.Sieve[0].ID) != "if true { keep; }" {
		t.Error("what another client wrote is overwritten")
	}
}

func TestWhatTheCoreRefusesInTheRulesIsSaid(t *testing.T) {
	s, f, ctx := rulesStore(t)
	if err := s.SaveRule(ctx, mail.Incoming, "", mail.Rule{Name: "R", Active: true, All: true, Redirect: "x@example.org"}); !errors.Is(err, errRuleNotWritable) || len(f.Sieve) != 0 {
		t.Errorf("a redirection: %v", err)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", mail.Rule{Name: "D", Active: true, All: true, Conditions: []mail.Condition{{Field: mail.FieldDate, Comparison: mail.CompBefore, Value: "2026-01-01"}}}); !errors.Is(err, errRuleNotWritable) {
		t.Errorf("a date: %v", err)
	}
	long := aRule("Long", "")
	long.Conditions[0].Value = strings.Repeat("x", 70000)
	if err := s.SaveRule(ctx, mail.Incoming, "", long); !errors.Is(err, errRulesTooLarge) || len(f.SieveSets) != 0 {
		t.Errorf("a script over 64 KiB is said before the call: %v", err)
	}
	for _, v := range []string{"a\nb", "a\x00b"} {
		bad := aRule("Bad", "")
		bad.Conditions[0].Value = v
		if err := s.SaveRule(ctx, mail.Incoming, "", bad); !errors.Is(err, errRuleNotWritable) {
			t.Errorf("%q: %v", v, err)
		}
	}
	// What the core finds wrong in a script all the same.
	f.addScript("Autre", "if true { keep; }", false)
	for i := 0; i < 16; i++ {
		f.Sieve = append(f.Sieve, fakeScript{ID: "x" + string(rune('a'+i)), Name: "n" + string(rune('a'+i))})
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Plein", "")); !errors.Is(err, errRulesFull) {
		t.Errorf("sixteen scripts: %v", err)
	}
}

func TestARuleDoesNotFileIntoTheTrashOrTheJunkFolder(t *testing.T) {
	s, f, ctx := rulesStore(t, func(f *fakeCore) { f.addScript("fluid-ng", "# fluid-ng:rules 1\n", true) })
	for _, p := range []string{"Trash", "Junk", "Trash/Old", "trash/old"} {
		if err := s.SaveRule(ctx, mail.Incoming, "", aRule("T", p)); !errors.Is(err, errRuleTarget) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Ok", "Archive")); err != nil {
		t.Errorf("Archive: %v", err)
	}
	_ = f
}

func TestTheNamesFoldersAreFiledUnder(t *testing.T) {
	s, _, ctx := rulesStore(t)
	folders, err := s.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range folders {
		got[d.Short+"|"+d.ID] = d.RulePath
	}
	want := map[string]string{"Banque|u-banque": "INBOX/Clients/Banque", "Clients|u-clients": "INBOX/Clients", "Work|u-work": "Work", "Alpha|u-alpha": "Work/Alpha"}
	for k, v := range want {
		if p, ok := got[k]; ok && p != v {
			t.Errorf("%s: %q, want %q", k, p, v)
		}
	}
	for k, p := range got {
		if strings.HasPrefix(k, "Old|") && p != "" {
			t.Errorf("a folder in the trash has no name to file under: %q", p)
		}
		if strings.HasPrefix(k, "Trash|") && p != "" || strings.HasPrefix(k, "Junk|") && p != "" {
			t.Errorf("the trash and the junk folder are not filed into: %s %q", k, p)
		}
		if strings.HasPrefix(k, "Inbox|") && p != "INBOX" {
			t.Errorf("the inbox is INBOX: %q", p)
		}
	}
	if got["Banque|u-banque"] == "" {
		t.Errorf("a folder under a folder under the inbox: %v", got)
	}
	// The front's own path, which the moves of folders read, is not changed.
	for _, d := range folders {
		if d.ID == "u-clients" && d.Path != "/Clients" {
			t.Errorf("Path = %q", d.Path)
		}
	}
}

func rulesOf(t *testing.T, s *Store, ctx context.Context) map[string]mail.Rule {
	t.Helper()
	l, err := s.Rules(ctx, mail.Incoming)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]mail.Rule{}
	for _, r := range l {
		out[r.Name] = r
	}
	return out
}

func TestTheRulesFollowARenamedOrMovedFolder(t *testing.T) {
	s, _, ctx := rulesStore(t)
	for n, p := range map[string]string{"Dessus": "INBOX/Clients", "Dessous": "INBOX/Clients/Banque", "Ailleurs": "Work"} {
		if err := s.SaveRule(ctx, mail.Incoming, "", aRule(n, p)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RenameFolder(ctx, "u-clients", "Clientele"); err != nil {
		t.Fatal(err)
	}
	r := rulesOf(t, s, ctx)
	if r["Dessus"].Folder != "INBOX/Clientele" || r["Dessous"].Folder != "INBOX/Clientele/Banque" || r["Ailleurs"].Folder != "Work" || !r["Dessus"].Active {
		t.Errorf("after the rename: %+v", r)
	}
	if err := s.MoveFolder(ctx, "u-banque", "u-work"); err != nil {
		t.Fatal(err)
	}
	if r = rulesOf(t, s, ctx); r["Dessous"].Folder != "Work/Banque" || !r["Dessous"].Active {
		t.Errorf("after the move: %+v", r["Dessous"])
	}
}

func TestTheRulesStopWhenAFolderGoesToTheTrashOrIsDestroyed(t *testing.T) {
	s, f, ctx := rulesStore(t)
	for n, p := range map[string]string{"Clients": "INBOX/Clients", "Banque": "INBOX/Clients/Banque", "Travail": "Work", "Autre": "Archive"} {
		if err := s.SaveRule(ctx, mail.Incoming, "", aRule(n, p)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ActFolder(ctx, "u-clients", mail.FolderTrash); err != nil {
		t.Fatal(err)
	}
	r := rulesOf(t, s, ctx)
	if r["Clients"].Active || r["Banque"].Active || !r["Travail"].Active || !r["Autre"].Active {
		t.Errorf("a folder in the trash, and what is under it, turn their rules off: %+v", r)
	}
	text := f.scriptText(f.Sieve[0].ID)
	if strings.Contains(text, "mailboxid") || !strings.Contains(text, `:create "INBOX/Clients"`) {
		t.Errorf("a stopped rule keeps its folder's name:\n%s", text)
	}
	// A folder that comes back turns nothing back on.
	if err := s.ActFolder(ctx, "u-clients", mail.FolderRestore); err != nil {
		t.Fatal(err)
	}
	if r = rulesOf(t, s, ctx); r["Clients"].Active || r["Banque"].Active {
		t.Errorf("a restored folder turns nothing back on: %+v", r)
	}
	if err := s.ActFolder(ctx, "u-work", mail.FolderDestroy); err != nil {
		t.Fatal(err)
	}
	if r = rulesOf(t, s, ctx); r["Travail"].Active {
		t.Errorf("a destroyed folder: %+v", r["Travail"])
	}
}

func TestAFolderMovedUnderAFolderInTheTrashStopsItsRules(t *testing.T) {
	s, _, ctx := rulesStore(t)
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Travail", "Work")); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveFolder(ctx, "u-work", "u-old"); err != nil {
		t.Fatal(err)
	}
	if r := rulesOf(t, s, ctx); r["Travail"].Active || r["Travail"].Folder != "Work" {
		t.Errorf("a move under a folder of the trash is the trash by another gesture: %+v", r["Travail"])
	}
}

func TestAGestureThatSucceedsButCannotUpdateTheRulesSaysSo(t *testing.T) {
	s, f, ctx := rulesStore(t)
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Travail", "Work")); err != nil {
		t.Fatal(err)
	}
	f.UploadStatus, f.UploadType = 503, "about:blank"
	err := s.RenameFolder(ctx, "u-work", "Jobs")
	if !errors.Is(err, errRulesNotUpdated) || f.folder("u-work")["name"] != "Jobs" {
		t.Errorf("RenameFolder = %v, name %v: the folder is renamed and the page says the rules are not", err, f.folder("u-work")["name"])
	}
}

func TestTheStatusIsTheLastErrorOfTheScriptThatRuns(t *testing.T) {
	s, f, ctx := rulesStore(t, func(f *fakeCore) { f.SieveErrors = true })
	id := f.addScript("fluid-ng", "# fluid-ng:rules 1\n", true)
	f.Sieve[0].LastError = "line 3: no such folder"
	if st, err := s.RuleStatus(ctx); err != nil || st.Error != "line 3: no such folder" || st.ErrorAt.IsZero() {
		t.Errorf("RuleStatus = %+v, %v", st, err)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("A", "")); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.RuleStatus(ctx); st.Error != "" {
		t.Errorf("a new content clears the error: %+v", st)
	}
	_ = id
	// Without the capability, nothing is asked for it.
	s2, f2, ctx2 := rulesStore(t)
	f2.addScript("fluid-ng", "# fluid-ng:rules 1\n", true)
	f2.Sieve[0].LastError = "x"
	if st, err := s2.RuleStatus(ctx2); err != nil || st.Error != "" {
		t.Errorf("without sieveerrors: %+v, %v", st, err)
	}
	for _, x := range f2.Seen {
		if calls, ok := x.Body["methodCalls"]; ok {
			if u, _ := x.Body["using"].([]any); slices.Contains(u, any(capSieveErrors)) {
				t.Errorf("the capability is asked for when the session does not offer it: %v %v", u, calls)
			}
		}
	}
}

func itemOf(r mail.Rule) sieverules.Item { return sieverules.Item{Name: r.Name, Rule: &r} }

// The marks of a rule are not lost to the next: A marks the message read, B files it; the message is in B's folder, read.
func TestTheMarksOfARuleSurviveTheNext(t *testing.T) {
	s, f, ctx := rulesStore(t)
	a := mail.Rule{Name: "A", Active: true, All: true, Read: true, Tag: "Planning", Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "x"}}}
	b := aRule("B", "Archive")
	for _, r := range []mail.Rule{a, b} {
		if err := s.SaveRule(ctx, mail.Incoming, "", r); err != nil {
			t.Fatal(err)
		}
	}
	text := f.scriptText(f.Sieve[0].ID)
	ia, ib := strings.Index(text, `addflag ["\\Seen", "planning"];`), strings.Index(text, `fileinto :create "Archive";`)
	if ia < 0 || ib < ia || strings.Contains(text, ":flags") {
		t.Errorf("A marks with addflag, B files with no :flags (so that the marks come along):\n%s", text)
	}
	got := rulesOf(t, s, ctx)
	if !got["A"].Read || got["A"].Tag != "Planning" || got["B"].Folder != "Archive" || got["B"].Read {
		t.Errorf("read back: %+v", got)
	}
}

func TestTwoBlocksOfTheSameNameAreNamedApart(t *testing.T) {
	s, f, ctx := rulesStore(t)
	f.addScript("Mien", "# rule:[A]\nif true { stop; }\n# rule:[a]\nif true { discard; }\n# rule:[A]\nif true { keep; }\n", true)
	l, err := s.Rules(ctx, mail.Incoming)
	if err != nil || len(l) != 3 || l[0].Name != "A" || strings.EqualFold(l[1].Name, "A") || strings.EqualFold(l[2].Name, "A") || strings.EqualFold(l[1].Name, l[2].Name) {
		t.Fatalf("Rules = %+v, %v", l, err)
	}
	if err := s.DeleteRule(ctx, mail.Incoming, l[1].Name); err != nil {
		t.Fatal(err)
	}
	text := f.scriptText(f.Sieve[0].ID)
	if !strings.Contains(text, "stop;") || strings.Contains(text, "discard;") || !strings.Contains(text, "keep;") {
		t.Errorf("deleting the second leaves the first:\n%s", text)
	}
}

func TestARuleDoesNotFileUnderTheTrashByAName(t *testing.T) {
	s, _, ctx := rulesStore(t, func(f *fakeCore) { f.addScript("fluid-ng", "# fluid-ng:rules 1\n", true) })
	for _, p := range []string{"Trash/Nouveau", "Junk/x", "trash/a/b", "TRASH"} {
		if err := s.SaveRule(ctx, mail.Incoming, "", aRule("T", p)); !errors.Is(err, errRuleTarget) {
			t.Errorf("%s: %v", p, err)
		}
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Ok", "Trashy/x")); err != nil {
		t.Errorf("a name that only begins like it: %v", err)
	}
}

func TestACommentInsideARuleSurvivesUntilTheRuleIsChanged(t *testing.T) {
	s, f, ctx := rulesStore(t)
	id := f.addScript("Mien", "# rule:[A]\nif header :contains \"subject\" \"x\" {\n    # pourquoi\n    stop;\n}\n", true)
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("B", "Archive")); err != nil {
		t.Fatal(err)
	}
	if text := f.scriptText(id); !strings.Contains(text, "# pourquoi") {
		t.Errorf("a rule that is not changed is written as it was:\n%s", text)
	}
	if err := s.ActivateRule(ctx, mail.Incoming, "A", false); err != nil {
		t.Fatal(err)
	}
	if text := f.scriptText(id); strings.Contains(text, "# pourquoi") || !strings.Contains(text, "allof (false") {
		t.Errorf("a rule that is changed is written in the screen's form:\n%s", text)
	}
}

func TestARuleFromElsewhereToInboxFollowsTheFolder(t *testing.T) {
	s, f, ctx := rulesStore(t)
	id := f.addScript("Mien", "# rule:[A]\nif true {\n    fileinto :create \"Inbox/Clients\";\n}\n", true)
	if err := s.RenameFolder(ctx, "u-clients", "Clientele"); err != nil {
		t.Fatal(err)
	}
	if text := f.scriptText(id); !strings.Contains(text, `"INBOX/Clientele"`) {
		t.Errorf("the rule names the inbox in another case and follows all the same:\n%s", text)
	}
}

func TestAFolderNamedWithALeadingSlashIsNamedFromTheTop(t *testing.T) {
	s, f, ctx := rulesStore(t)
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("A", "/Archive")); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("B", "//inbox/Clients")); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("C", "/Trash/x")); !errors.Is(err, errRuleTarget) {
		t.Errorf("a slash does not hide the trash: %v", err)
	}
	for _, p := range []string{"Work/", "A//B", "/Work/", "INBOX//x"} {
		if err := s.SaveRule(ctx, mail.Incoming, "", aRule("V"+p, p)); !errors.Is(err, errRuleNotWritable) {
			t.Errorf("a name with an empty part, %q: %v", p, err)
		}
	}
	text := f.scriptText(f.Sieve[0].ID)
	if !strings.Contains(text, `:create "Archive";`) || !strings.Contains(text, `:create "INBOX/Clients";`) || strings.Contains(text, `"/`) {
		t.Errorf("the names are from the top:\n%s", text)
	}
}

// A gesture on a rule lands on the block the page showed. The name of a block that has none is its rank, and the name of a rule can be borne
// by another block once the script changed elsewhere: the page hands back the print of what it read.
const guardedScript = "# fluid-ng:rules 1\nrequire [\"fileinto\"];\n\n# rule:[Banque]\nif allof (header :contains \"subject\" \"facture\") {\n    stop;\n}\n\nif header :contains \"subject\" \"un\" {\n    stop;\n}\n\nif header :contains \"subject\" \"deux\" {\n    stop;\n}\n"

// readByPage reads the rules as a page does, and hands back what it read of the one at a rank.
func readByPage(t *testing.T, s *Store, ctx context.Context, rank int) (mail.Rule, context.Context) {
	t.Helper()
	rules, err := s.Rules(ctx, mail.Incoming)
	if err != nil || len(rules) <= rank {
		t.Fatalf("the rules: %v, %v", rules, err)
	}
	r := rules[rank]
	if r.Print == "" {
		t.Fatalf("the rule does not say what it was read as: %+v", r)
	}
	return r, mail.WithRulesSeen(ctx, mail.RulesSeen{Print: r.Print})
}

// theGestures are the four gestures on a rule, by its name.
var theGestures = map[string]func(s *Store, ctx context.Context, name string) error{
	"delete": func(s *Store, ctx context.Context, name string) error { return s.DeleteRule(ctx, mail.Incoming, name) },
	"move": func(s *Store, ctx context.Context, name string) error {
		return s.MoveRule(ctx, mail.Incoming, name, -1)
	},
	"turn off": func(s *Store, ctx context.Context, name string) error {
		return s.ActivateRule(ctx, mail.Incoming, name, false)
	},
	"save": func(s *Store, ctx context.Context, name string) error {
		return s.SaveRule(ctx, mail.Incoming, name, aRule(name, ""))
	},
}

func TestAGestureOnAnotherBlockThanTheOneShownIsRefused(t *testing.T) {
	for gesture, do := range theGestures {
		t.Run(gesture, func(t *testing.T) {
			s, f, ctx := rulesStore(t)
			id := f.addScript("fluid-ng", guardedScript, true)
			// The page shows the second block without a name, which is called by its rank.
			r, seen := readByPage(t, s, ctx, 2)
			// Another client puts a block without a name in front of everything: the rank, so the name, now bears the block before it.
			changed := "# fluid-ng:rules 1\nrequire [\"fileinto\"];\n\nif header :contains \"subject\" \"zero\" {\n    stop;\n}\n" + strings.SplitN(guardedScript, "\n\n", 2)[1]
			f.Sieve[0].Blob = sieveBlobOf(changed)
			f.Blobs[f.Sieve[0].Blob] = changed
			f.SieveState++
			if err := do(s, seen, r.Name); !errors.Is(err, errRulesChanged) {
				t.Errorf("the gesture: %v, want the rules changed", err)
			}
			if f.scriptText(id) != changed || len(f.SieveSets) != 0 {
				t.Errorf("a block was touched:\n%s", f.scriptText(id))
			}
		})
	}
}

func TestAGestureOnTheBlockShownGoes(t *testing.T) {
	s, f, ctx := rulesStore(t)
	id := f.addScript("fluid-ng", guardedScript, true)
	r, seen := readByPage(t, s, ctx, 2)
	if err := s.DeleteRule(seen, mail.Incoming, r.Name); err != nil {
		t.Fatalf("the gesture: %v", err)
	}
	if text := f.scriptText(id); strings.Contains(text, `"deux"`) || !strings.Contains(text, `"un"`) {
		t.Errorf("the block shown goes, the other stays:\n%s", text)
	}
	// What a page that said nothing does is as before: by the name.
	if err := s.DeleteRule(ctx, mail.Incoming, "Banque"); err != nil {
		t.Errorf("a page that says nothing: %v", err)
	}
}

func TestARuleChangedElsewhereIsNotTheOneShown(t *testing.T) {
	s, f, ctx := rulesStore(t)
	id := f.addScript("fluid-ng", guardedScript, true)
	r, _ := readByPage(t, s, ctx, 0) // Banque
	changed := strings.Replace(guardedScript, `"facture"`, `"devis"`, 1)
	f.Sieve[0].Blob = sieveBlobOf(changed)
	f.Blobs[f.Sieve[0].Blob] = changed
	f.SieveState++
	if err := s.DeleteRule(mail.WithRulesSeen(ctx, mail.RulesSeen{Print: r.Print}), mail.Incoming, "Banque"); !errors.Is(err, errRulesChanged) {
		t.Errorf("a rule changed meanwhile: %v", err)
	}
	if f.scriptText(id) != changed {
		t.Error("the rule changed elsewhere is touched")
	}
}

// The state the core gives for SieveScript is the account's counter: a message that arrives moves it. It is not a change of the script.
func TestAMessageArrivingBetweenThePageAndTheGestureRefusesNothing(t *testing.T) {
	for gesture, do := range theGestures {
		t.Run(gesture, func(t *testing.T) {
			s, f, ctx := rulesStore(t)
			id := f.addScript("fluid-ng", guardedScript, true)
			r, seen := readByPage(t, s, ctx, 2)
			f.SieveState += 3 // messages arrive, are read, are sorted
			if err := do(s, seen, r.Name); err != nil {
				t.Fatalf("the gesture: %v", err)
			}
			if f.scriptText(id) == guardedScript && gesture != "save" {
				t.Error("nothing was written")
			}
		})
	}
}

// getsAt makes the account move (a message arrives) right after the reading of the scripts of the given rank, counting from the gesture's own.
func getsAt(f *fakeCore, rank int, what func()) {
	n := 0
	f.AfterSieveGet = func() {
		n++
		if n == rank {
			what()
		}
	}
}

func TestAMessageArrivingBetweenTheReadingAndTheWritingRefusesNothing(t *testing.T) {
	s, f, ctx := rulesStore(t)
	id := f.addScript("fluid-ng", guardedScript, true)
	// The first reading is the gesture's, the second the writing's: the message arrives right after it, and the core says its state moved.
	getsAt(f, 2, func() { f.SieveState++ })
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Neuve", "")); err != nil {
		t.Fatalf("the rule: %v", err)
	}
	if !strings.Contains(f.scriptText(id), "Neuve") {
		t.Errorf("the rule was not written:\n%s", f.scriptText(id))
	}
}

func TestAScriptChangedAtTheSameInstantStaysRefused(t *testing.T) {
	s, f, ctx := rulesStore(t)
	id := f.addScript("fluid-ng", guardedScript, true)
	changed := guardedScript + "\nif true { keep; }\n"
	getsAt(f, 2, func() {
		f.Sieve[0].Blob = sieveBlobOf(changed)
		f.Blobs[f.Sieve[0].Blob] = changed
		f.SieveState++
	})
	if err := s.SaveRule(ctx, mail.Incoming, "", aRule("Neuve", "")); !errors.Is(err, errRulesChanged) {
		t.Errorf("the rule: %v", err)
	}
	if f.scriptText(id) != changed || len(f.SieveSets) != 0 {
		t.Errorf("what another client wrote was overwritten:\n%s", f.scriptText(id))
	}
}

func TestAnAccountThatKeepsMovingGivesUpSaying(t *testing.T) {
	s, f, ctx := rulesStore(t)
	id := f.addScript("fluid-ng", guardedScript, true)
	n := 0
	f.AfterSieveGet = func() {
		if n++; n >= 2 {
			f.SieveState++
		}
	}
	err := s.SaveRule(ctx, mail.Incoming, "", aRule("Neuve", ""))
	if !errors.Is(err, errRulesBusy) || errors.Is(err, errRulesChanged) {
		t.Errorf("the rule: %v, want its own message", err)
	}
	if f.scriptText(id) != guardedScript || len(f.SieveSets) != 0 {
		t.Errorf("something was written:\n%s", f.scriptText(id))
	}
	if n != 1+writeTries {
		t.Errorf("%d readings, want %d: the gesture's, then one for each try", n, 1+writeTries)
	}
}

// The writing makes the choice of the script again on what it reads: the one that runs, else the webmail's, else none.
func TestTheWritingRefusesAnotherScriptMadeTheOneThatRuns(t *testing.T) {
	cases := map[string]func(f *fakeCore){
		"another script turned on": func(f *fakeCore) {
			f.Sieve[0].Active, f.Sieve[1].Active = false, true
		},
		"the script turned on by another": func(f *fakeCore) {
			f.Sieve[0].Active = true
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			s, f, ctx := rulesStore(t)
			f.addScript("fluid-ng", guardedScript, name == "another script turned on")
			f.addScript("autre", "keep;\n", false)
			st, err := s.loadRules(ctx)
			if err != nil {
				t.Fatal(err)
			}
			change(f)
			f.SieveState++
			st.sc.Items = append(st.sc.Items, itemOf(aRule("X", "")))
			if err := s.writeScript(ctx, st); !errors.Is(err, errRulesChanged) {
				t.Errorf("writeScript = %v", err)
			}
			if len(f.SieveSets) != 0 {
				t.Errorf("a script was written: %v", f.SieveSets)
			}
		})
	}
}

func TestTheWritingRefusesTheFirstScriptMadeAndTurnedOnByAnother(t *testing.T) {
	s, f, ctx := rulesStore(t)
	st, err := s.loadRules(ctx) // no script: the first rule would make one
	if err != nil || st.script != nil {
		t.Fatalf("loadRules: %v, %v", st.script, err)
	}
	f.addScript("celui de l'autre", "keep;\n", true)
	f.SieveState++
	st.sc.Items = append(st.sc.Items, itemOf(aRule("X", "")))
	if err := s.writeScript(ctx, st); !errors.Is(err, errRulesChanged) {
		t.Errorf("writeScript = %v", err)
	}
	if len(f.SieveSets) != 0 || len(f.Sieve) != 1 || f.scriptText(f.Sieve[0].ID) != "keep;\n" {
		t.Errorf("our script was made and turned on in its place: %v, %d scripts", f.SieveSets, len(f.Sieve))
	}
}

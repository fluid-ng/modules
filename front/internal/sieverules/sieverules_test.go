// SPDX-License-Identifier: AGPL-3.0-or-later

package sieverules

import (
	"errors"
	"math/rand"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func mustWrite(t *testing.T, s Script) string {
	t.Helper()
	out, err := Write(s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustRead(t *testing.T, src string) Script {
	t.Helper()
	s, err := Read(src)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	return s
}

var rules = map[string]mail.Rule{
	"from contains, to a folder": {Name: "A", Active: true, All: true, Folder: "Clients/Banque",
		Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "banque.example"}}},
	"domain, exact case": {Active: true, All: true, Folder: "INBOX/Clients", Stop: true,
		Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompIs, Part: mail.PartDomain, LetterCase: true, Value: "Banque.Example"}}},
	"to or cc, local part": {Active: true, All: true, Flagged: true,
		Conditions: []mail.Condition{{Field: mail.FieldToOrCc, Comparison: mail.CompContains, Part: mail.PartLocal, Value: "ventes"}}},
	"subject pattern, not": {Active: true, All: true, Delete: true,
		Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompPattern, Except: true, Value: "*SPAM?"}}},
	"two conditions, all": {Active: true, All: true, Read: true, Tag: "$label1",
		Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: "facture"}, {Field: mail.FieldCc, Comparison: mail.CompIs, Value: "a@example.org"}}},
	"two conditions, any, kept": {Active: true, Keep: true, Folder: "Archive", Flagged: true, Read: true,
		Conditions: []mail.Condition{{Field: mail.FieldHeader, Header: "X-Mailer", Comparison: mail.CompContains, Value: "Foo"}, {Field: mail.FieldHeader, Header: "X-Spam", Comparison: mail.CompExists}}},
	"body and size": {Active: true, All: true, Folder: "Gros",
		Conditions: []mail.Condition{{Field: mail.FieldBody, Comparison: mail.CompContains, Value: "contrat"}, {Field: mail.FieldSize, Comparison: mail.CompPlus, Value: "10K"}, {Field: mail.FieldSize, Comparison: mail.CompMinus, Except: true, Value: "2M"}}},
	"list, bulk, receipt": {Active: true, All: true, Folder: "Listes",
		Conditions: []mail.Condition{{Field: mail.FieldExchange, Comparison: mail.CompList}, {Field: mail.FieldExchange, Comparison: mail.CompBulk, Except: true}, {Field: mail.FieldReceipt, Comparison: mail.CompExists}}},
	"disabled":     {Active: false, All: true, Folder: "X", Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "a"}}},
	"no condition": {Active: true, All: true, Flagged: true},
	"hostile values": {Active: true, All: true, Folder: `Dossier "à"/Sous\dossier`,
		Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: "a\"b\\c ${x} # ; { } 😀 é"}, {Field: mail.FieldFrom, Comparison: mail.CompPattern, Value: `a\b*c?`}}},
}

func TestEachRuleIsWrittenAndReadBackTheSame(t *testing.T) {
	for name, r := range rules {
		src := mustWrite(t, Script{Items: []Item{{Name: "Règle « " + name + " »", Rule: &r}}})
		got := mustRead(t, src)
		if len(got.Items) != 1 || got.Items[0].Rule == nil {
			t.Errorf("%s: read as a block that is not represented:\n%s", name, src)
			continue
		}
		again := mustWrite(t, got)
		if again != src {
			t.Errorf("%s: written again differs:\n%s\n---\n%s", name, src, again)
		}
		g := *got.Items[0].Rule
		if len(r.Conditions) == 1 {
			r.All = true // a single condition has no « all » or « any »
		}
		if len(r.Conditions) == 0 {
			r.All = true
		}
		if g.Name = ""; g.Active != r.Active || g.All != r.All || g.Folder != r.Folder || g.Tag != r.Tag || g.Flagged != r.Flagged || g.Read != r.Read || g.Keep != r.Keep || g.Delete != r.Delete || g.Stop != r.Stop || len(g.Conditions) != len(r.Conditions) {
			t.Errorf("%s: rule read %+v, wrote %+v\n%s", name, g, r, src)
			continue
		}
		for i := range g.Conditions {
			if g.Conditions[i] != r.Conditions[i] {
				t.Errorf("%s: condition %d read %+v, wrote %+v\n%s", name, i, g.Conditions[i], r.Conditions[i], src)
			}
		}
		if got.Items[0].Name != "Règle « "+name+" »" {
			t.Errorf("%s: name %q", name, got.Items[0].Name)
		}
	}
}

func TestTheScriptHasItsMarkerAndOnlyTheRequiresItUses(t *testing.T) {
	r := rules["from contains, to a folder"]
	src := mustWrite(t, Script{Items: []Item{{Name: "A", Rule: &r}}})
	if !strings.HasPrefix(src, Marker+"\n") || !strings.Contains(src, `require ["fileinto", "mailbox"];`) || strings.Contains(src, `"body"`) {
		t.Errorf("script:\n%s", src)
	}
	d := rules["disabled"]
	d.Folder = ""
	d.Flagged = false
	d.Stop = true
	if src = mustWrite(t, Script{Items: []Item{{Rule: &d}}}); strings.Contains(src, "require") {
		t.Errorf("a rule that only stops requires nothing:\n%s", src)
	}
}

const foreign = `# Écrit à la main
require ["fileinto", "date", "variables", "encoded-character"];

/* un commentaire */
# rule:[Liste]
if header :contains "list-id" "x" { fileinto "Listes"; }

# note que je garde
if anyof (date :value "ge" "date" "weekday" "6", header :is "x" "y") {
    redirect "ailleurs@example.org";   # un commentaire dans le bloc
}

if header :contains "subject" "a" { stop; } elsif header :contains "subject" "b" { discard; } else { keep; }

keep;
# fin
`

func TestWhatTheScreenDoesNotRepresentStaysToTheCharacter(t *testing.T) {
	s := mustRead(t, foreign)
	if len(s.Items) != 4 {
		t.Fatalf("%d blocks, want 4: %+v", len(s.Items), s.Items)
	}
	for i, it := range s.Items {
		if it.Rule != nil {
			t.Errorf("block %d is read as a rule: %+v", i, it.Rule)
		}
	}
	if s.Items[0].Name != "Liste" || s.Items[1].Comments[0] != "# note que je garde" {
		t.Errorf("name %q, comments %q", s.Items[0].Name, s.Items[1].Comments)
	}
	for _, want := range []string{"redirect \"ailleurs@example.org\";   # un commentaire dans le bloc\n}", `{ stop; } elsif header :contains "subject" "b" { discard; } else { keep; }`, "keep;"} {
		found := false
		for _, it := range s.Items {
			found = found || strings.Contains(it.Raw, want)
		}
		if !found {
			t.Errorf("the block with %q is lost", want)
		}
	}
	// Move the blocks about, add a rule, write: the blocks are as they were.
	r := rules["from contains, to a folder"]
	s.Items = append([]Item{{Name: "Nouvelle", Rule: &r}}, s.Items[2], s.Items[1], s.Items[3], s.Items[0])
	out := mustWrite(t, s)
	again := mustRead(t, out)
	if len(again.Items) != 5 {
		t.Fatalf("%d blocks:\n%s", len(again.Items), out)
	}
	for _, it := range s.Items[1:] {
		if !strings.Contains(out, it.Raw) {
			t.Errorf("the block is not there to the character:\n%s\nin\n%s", it.Raw, out)
		}
	}
	for _, r := range []string{"date", "variables", "encoded-character", "fileinto"} {
		if !strings.Contains(out, `"`+r+`"`) {
			t.Errorf("the require of %s is gone:\n%s", r, out)
		}
	}
	if !strings.Contains(out, "# Écrit à la main") || !strings.HasSuffix(strings.TrimSpace(out), "# fin") {
		t.Errorf("the comment at the head and at the tail are kept:\n%s", out)
	}
	if mustWrite(t, again) != out {
		t.Error("a second reading and writing changes the script")
	}
}

func TestAScriptThatIsNotSieveIsRefused(t *testing.T) {
	for _, src := range []string{`if true {`, `keep`, `"abc`, `/* x`, `if header :is "a" { }}`, "text:\nabc\n", `[`} {
		if _, err := Read(src); !errors.Is(err, ErrSyntax) {
			t.Errorf("%q: %v", src, err)
		}
	}
}

func TestAValueWithALineEndIsNoValue(t *testing.T) {
	for _, v := range []string{"a\nb", "a\rb", "a\x00b"} {
		r := mail.Rule{Active: true, All: true, Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: v}}}
		if _, err := Write(Script{Items: []Item{{Rule: &r}}}); err == nil {
			t.Errorf("%q written", v)
		}
	}
}

func TestWhatTheCoreCannotRunIsNotWritten(t *testing.T) {
	for name, r := range map[string]mail.Rule{
		"redirect":   {Active: true, All: true, Redirect: "a@example.org"},
		"date":       {Active: true, All: true, Conditions: []mail.Condition{{Field: mail.FieldDate, Comparison: mail.CompBefore, Value: "2026-01-01"}}},
		"attachment": {Active: true, All: true, Conditions: []mail.Condition{{Field: mail.FieldAttachment, Comparison: mail.CompExists}}},
		"priority":   {Active: true, All: true, HighPriority: true},
		"importance": {Active: true, All: true, Conditions: []mail.Condition{{Field: mail.FieldExchange, Comparison: mail.CompHigh}}},
	} {
		if _, err := Write(Script{Items: []Item{{Rule: &r}}}); !errors.Is(err, ErrNotOffered) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEncodedCharacterDoesNotReadATypedDollarBrace(t *testing.T) {
	r := mail.Rule{Active: true, All: true, Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: "a${hex:41}b"}}}
	src := mustWrite(t, Script{Requires: []string{"encoded-character"}, Items: []Item{{Rule: &r}}})
	if strings.Contains(src, "${hex:41}") && !strings.Contains(src, "${hex:24}{hex:41}") {
		t.Errorf("a typed ${ would be read as an escape by the core:\n%s", src)
	}
	got := mustRead(t, src)
	if got.Items[0].Rule == nil || got.Items[0].Rule.Conditions[0].Value != "a${hex:41}b" {
		t.Errorf("read back %+v", got.Items[0])
	}
	if plain := mustWrite(t, Script{Items: []Item{{Rule: &r}}}); strings.Contains(plain, "hex:24") {
		t.Errorf("without the extension nothing is escaped:\n%s", plain)
	}
}

func TestRequiresAreAllRead(t *testing.T) {
	s := mustRead(t, "require \"fileinto\";\nrequire [\"mailbox\", \"imap4flags\"];\nif true { keep; }\n")
	if strings.Join(s.Requires, ",") != "fileinto,mailbox,imap4flags" {
		t.Errorf("requires = %v", s.Requires)
	}
}

func TestTheReaderNeverPanicsNorLosesABlock(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	alphabet := []string{"if", "elsif", "else", "{", "}", ";", "(", ")", ",", "[", "]", `"a"`, `"b c"`, ":is", ":contains", ":flags", ":create", "header", "address", "allof", "anyof", "not", "true", "false",
		"fileinto", "keep", "stop", "discard", "addflag", "size", ":over", "10K", "# c\n", "/* c */", "text:\nx\n.\n", "\n", " ", "require", "exists"}
	for i := 0; i < 4000; i++ {
		var b strings.Builder
		for j, n := 0, rnd.Intn(30); j < n; j++ {
			b.WriteString(alphabet[rnd.Intn(len(alphabet))] + " ")
		}
		src := b.String()
		s, err := Read(src)
		if err != nil {
			continue
		}
		out, err := Write(s)
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		// What was read and written is read again as the same blocks, raw ones to the character.
		s2, err := Read(out)
		if err != nil {
			t.Fatalf("%q written as %q: %v", src, out, err)
		}
		if len(s2.Items) != len(s.Items) {
			t.Fatalf("%q: %d blocks, then %d:\n%s", src, len(s.Items), len(s2.Items), out)
		}
		for k := range s.Items {
			if s.Items[k].Rule == nil && s2.Items[k].Raw != s.Items[k].Raw {
				t.Fatalf("%q: a block changed: %q → %q", src, s.Items[k].Raw, s2.Items[k].Raw)
			}
		}
	}
}

func TestASizeThatOverflowsIsNotARule(t *testing.T) {
	s := mustRead(t, "if size :over 99999999999G { stop; }\nif size :over 10G { stop; }\n")
	if s.Items[0].Rule != nil {
		t.Error("a size that does not fit is a block that is not represented")
	}
	if s.Items[1].Rule == nil {
		t.Error("10G is a size")
	}
}

// A change made in place to a rule that was read is seen: the copy it is compared with shares nothing with it.
func TestAChangeInPlaceIsSeen(t *testing.T) {
	s := mustRead(t, "# rule:[A]\nif header :contains \"subject\" \"x\" {\n    # mon commentaire\n    stop;\n}\n")
	if s.Items[0].Rule == nil {
		t.Fatal("not a rule")
	}
	s.Items[0].Rule.Conditions[0].Value = "y"
	out := mustWrite(t, s)
	if strings.Contains(out, "# mon commentaire") || !strings.Contains(out, `"y"`) {
		t.Errorf("the rule changed in place is written as changed:\n%s", out)
	}
}

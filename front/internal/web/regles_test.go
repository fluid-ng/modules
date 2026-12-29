// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func formRuleValid() url.Values {
	return url.Values{"nom": {"Essai"}, "active": {"on"}, "mode": {"toutes"},
		"champ": {"de", "objet"}, "comparaison": {"contient", "!est"}, "entete": {"", ""}, "valeur": {"compta@", "Pub"},
		"sujet": {"de", "de"}, "partie": {"", ""}, "casse": {"", ""},
		"dossier": {"/Projets"}, "etiquette": {"Finance"}}
}

func TestCreateAndEditRule(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/reglages/regles", formRuleValid())
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	got := account.Rules_[len(account.Rules_)-1]
	expected := mail.Rule{Name: "Essai", Active: true, All: true, Folder: "/Projets", Tag: "Finance", Conditions: []mail.Condition{
		{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "compta@"},
		{Field: mail.FieldSubject, Comparison: mail.CompIs, Except: true, Value: "Pub"}}}
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("\n%+v\n%+v", got, expected)
	}
	if _, body := get(t, h, "/ng/reglages/filtres", nil); !strings.Contains(body, "De contient « compta@ » et Objet n’est pas « Pub » → ranger dans Projets, étiqueter Finance") {
		t.Errorf("résumé absent : %s", body)
	}

	_, body := get(t, h, "/ng/reglages/regles/modifier?nom=Essai", nil)
	for _, c := range []string{`value="Essai"`, `name="ancien" value="Essai"`, `value="compta@"`, `value="Pub"`, `<option value="/Projets" selected>`, `<option value="Finance" selected>`} {
		if !strings.Contains(body, c) {
			t.Errorf("formulaire sans %s", c)
		}
	}
	f := formRuleValid()
	f.Set("nom", "Essai 2")
	f.Set("ancien", "Essai")
	n := len(account.Rules_)
	sendForm(t, h, "/ng/reglages/regles", f)
	if len(account.Rules_) != n || account.Rules_[n-1].Name != "Essai 2" {
		t.Errorf("%+v", account.Rules_)
	}
}

func TestRuleRefused(t *testing.T) {
	account, h := serverAccount(t)
	n := len(account.Rules_)
	for pattern, change := range map[string]func(url.Values){
		"Donnez un nom":          func(f url.Values) { f.Set("nom", " ") },
		"une ligne de 128":       func(f url.Values) { f.Set("nom", strings.Repeat("x", 129)) },
		"déjà ce nom":            func(f url.Values) { f.Set("nom", "factures") },
		"au moins une condition": func(f url.Values) { f["valeur"] = []string{"", ""} },
		"ce que fait ce filtre":  func(f url.Values) { f.Del("dossier"); f.Del("etiquette") },
		"rangé ou gardé":         func(f url.Values) { f.Set("supprimer", "on") },
		"redirection n’est pas":  func(f url.Values) { f.Set("rediriger", "pas une adresse") },
		"une taille comme": func(f url.Values) {
			f["champ"][0] = "taille"
			f["comparaison"][0] = "plus"
			f["valeur"][0] = "beaucoup"
		},
		"nom de l’en-tête":      func(f url.Values) { f["champ"][0] = "entete"; f["entete"][0] = "a b" },
		"Choisissez une date":   func(f url.Values) { f["champ"][0] = "date"; f["comparaison"][0] = "avant"; f["valeur"][0] = "demain" },
		"l’adresse à vérifier":  func(f url.Values) { f["champ"][0] = "carnet"; f["comparaison"][0] = "contacts"; f["sujet"][0] = "x" },
		"Ce champ n’existe pas": func(f url.Values) { f["champ"][0] = "inconnu" },
		"Cette comparaison":     func(f url.Values) { f["comparaison"][0] = "inconnue" },
		"pour ce champ":         func(f url.Values) { f["champ"][0] = "corps"; f["comparaison"][0] = "motif" },
		"Formulaire incomplet":  func(f url.Values) { f["valeur"] = []string{"x"} },
	} {
		f := formRuleValid()
		change(f)
		res, body := sendForm(t, h, "/ng/reglages/regles", f)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, pattern) {
			t.Errorf("%s : code %d", pattern, res.StatusCode)
		}
		if len(account.Rules_) != n {
			t.Fatalf("%s : la règle est passée", pattern)
		}
	}
	// The refusal makes nobody retype anything.
	f := formRuleValid()
	f.Set("nom", "")
	if _, body := sendForm(t, h, "/ng/reglages/regles", f); !strings.Contains(body, `value="compta@"`) || !strings.Contains(body, `<option value="/Projets" selected>`) {
		t.Error("la saisie doit rester")
	}
}

func TestRowsOfRule(t *testing.T) {
	account, h := serverAccount(t)
	f := url.Values{"nom": {"Lignes"}, "lu": {"on"}, "champ": {"de", "pj", "taille", "entete", "corps", "carnet", "date", "echange", "de"},
		"comparaison": {"contient", "existe", "plus", "contient", "!contient", "!contacts", "avant", "liste", "contient"},
		"entete":      {"", "ignoré", "ignoré", "List-Id", "", "", "", "", ""},
		"valeur":      {" ", "ignoré", "5m", "x", "y", "ignoré", "2026-12-31", "", "exemple.fr"},
		"sujet":       {"de", "de", "de", "de", "de", "dest", "de", "de", "de"},
		"partie":      {"", "", "", "", "", "", "", "", "domaine"},
		"casse":       {"", "", "", "", "1", "", "", "", ""}}
	if res, body := sendForm(t, h, "/ng/reglages/regles", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	got := account.Rules_[len(account.Rules_)-1].Conditions
	expected := []mail.Condition{{Field: mail.FieldAttachment, Comparison: mail.CompExists}, {Field: mail.FieldSize, Comparison: mail.CompPlus, Value: "5M"},
		{Field: mail.FieldHeader, Header: "List-Id", Comparison: mail.CompContains, Value: "x"},
		{Field: mail.FieldBody, Comparison: mail.CompContains, Except: true, Value: "y", LetterCase: true},
		{Field: mail.FieldAddressBook, Header: mail.FieldToOrCc, Comparison: mail.CompContacts, Except: true},
		{Field: mail.FieldDate, Comparison: mail.CompBefore, Value: "2026-12-31"},
		{Field: mail.FieldExchange, Comparison: mail.CompList},
		{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "exemple.fr", Part: mail.PartDomain}}
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("\n%+v\n%+v", got, expected)
	}
}

// A saved rule must read back in the form exactly as it was written.
func TestRuleFormShowsEveryRow(t *testing.T) {
	account, h := serverAccount(t)
	account.SaveRule(t.Context(), mail.Incoming, "", mail.Rule{Name: "Relue", Active: true, Read: true, Conditions: []mail.Condition{
		{Field: mail.FieldAddressBook, Header: mail.FieldCc, Comparison: mail.CompMe, Except: true},
		{Field: mail.FieldDate, Comparison: mail.CompAfter, Value: "2026-12-31"},
		{Field: mail.FieldFrom, Comparison: mail.CompIs, Value: "a@x.fr", Part: mail.PartDomain, LetterCase: true}}})
	_, body := get(t, h, "/ng/reglages/regles/modifier?nom=Relue", nil)
	for _, want := range []string{`data-champ="carnet" data-sans-valeur`, `<option value="!moi" selected>`, `<option value="cc" selected>Cc`,
		`type="date" value="2026-12-31"`, `<option value="domaine" selected>`, `<option value="1" selected>Casse exacte`} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
}

func TestOutgoingRulesAreSeparate(t *testing.T) {
	account, h := serverAccount(t)
	f := formRuleValid()
	f.Set("sens", "envoi")
	res, _ := sendForm(t, h, "/ng/reglages/regles", f)
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "sens=envoi") {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if l, _ := account.Rules(t.Context(), mail.Outgoing); len(l) != 1 {
		t.Errorf("%+v", l)
	}
	if _, body := get(t, h, "/ng/reglages/filtres", nil); strings.Contains(body, "Essai") {
		t.Error("an outgoing rule must not show among incoming ones")
	}
	if _, body := get(t, h, "/ng/reglages/filtres?sens=envoi", nil); !strings.Contains(body, "Essai") {
		t.Error("it must show on its own tab")
	}
	sendForm(t, h, "/ng/reglages/regles/action", url.Values{"op": {"supprimer"}, "nom": {"Essai"}, "sens": {"envoi"}})
	if l, _ := account.Rules(t.Context(), mail.Outgoing); len(l) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestAdvancedRuleDoesNotOpen(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := get(t, h, "/ng/reglages/regles/modifier?nom="+url.QueryEscape("Tri d’été (avancée)"), nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("code %d", res.StatusCode)
	}
	if _, body := get(t, h, "/ng/reglages/filtres", nil); !strings.Contains(body, "Filtre avancé") {
		t.Error("elle doit se signaler")
	}
}

func TestActRule(t *testing.T) {
	account, h := serverAccount(t)
	name := account.Rules_[0].Name
	sendForm(t, h, "/ng/reglages/regles/action", url.Values{"op": {"descendre"}, "nom": {name}})
	if account.Rules_[1].Name != name {
		t.Errorf("%+v", account.Rules_)
	}
	sendForm(t, h, "/ng/reglages/regles/action", url.Values{"op": {"monter"}, "nom": {name}})
	sendForm(t, h, "/ng/reglages/regles/action", url.Values{"op": {"desactiver"}, "nom": {name}})
	if account.Rules_[0].Name != name || account.Rules_[0].Active {
		t.Errorf("%+v", account.Rules_[0])
	}
	if res, _ := sendForm(t, h, "/ng/reglages/regles/action", url.Values{"op": {"inconnu"}, "nom": {name}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("code %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/regles/action", url.Values{"op": {"activer"}, "nom": {"Disparue"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("code %d", res.StatusCode)
	}
}

// A rule keeps its folder, even if the folder has disappeared: saving must not erase anything.
func TestRuleFolderMissing(t *testing.T) {
	account, h := serverAccount(t)
	account.Rules_[0].Folder = "/Disparu"
	_, body := get(t, h, "/ng/reglages/regles/modifier?nom=Factures", nil)
	if !strings.Contains(body, `<option value="/Disparu" selected>`) {
		t.Error("le dossier disparu doit rester choisi")
	}
}

// A refusal from the server must not cost what was typed.
func TestRefusedRuleKeepsTheForm(t *testing.T) {
	account, _ := serverAccount(t)
	h := testServer(t, &refusingRules{Store: account}, "").Handler()
	res, body := sendForm(t, h, "/ng/reglages/regles", formRuleValid())
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "refusé ce filtre") || !strings.Contains(body, `value="compta@"`) {
		t.Errorf("%d", res.StatusCode)
	}
}

type refusingRules struct{ *demo.Store }

func (*refusingRules) SaveRule(context.Context, mail.FilterSet, string, mail.Rule) error {
	return errors.New("no")
}

// A rule reads in English as it does in French: the summary, the names of the form and its refusals.
func TestRuleInEnglish(t *testing.T) {
	r := mail.Rule{All: true, Folder: "/Archives", Tag: "Finance", Flagged: true, Stop: true, Conditions: []mail.Condition{
		{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "qonto", Part: mail.PartDomain},
		{Field: mail.FieldSize, Comparison: mail.CompPlus, Value: "5M"},
		{Field: mail.FieldDate, Comparison: mail.CompBefore, Except: true, Value: "2026-01-01"}}}
	if got := ifRule(english, r); got != `From (domain) contains "qonto" and Size larger than 5M and Date on or after 2026-01-01` {
		t.Errorf("if: %q", got)
	}
	if got := thenRule(english, r, map[string]string{"/Archives": "Archives"}); got != "file in Archives, apply the label Finance, flag it, stop there" {
		t.Errorf("then: %q", got)
	}
	if got := ifRule(french, r); !strings.Contains(got, "« qonto » et Taille supérieure à 5M") {
		t.Errorf("si : %q", got)
	}
	if _, why := conditionOf(english, RowCondition{Field: mail.FieldSize, Comparison: mail.CompPlus, Value: "big"}); why != "Write a size such as 500K, 5M or 2G." {
		t.Errorf("refusal: %q", why)
	}
	if got := optionsIn(english, fieldsRule)[5].Name; got != "Subject" {
		t.Errorf("field: %q", got)
	}
	if got := optionsIn(french, fieldsRule)[5].Name; got != "Objet" {
		t.Errorf("champ : %q", got)
	}
}

// guardedRules is a source that guards its rules: it says the print of each rule and the state of the script, and refuses a gesture whose page
// read something else.
type guardedRules struct {
	*demo.Store
	seen []mail.RulesSeen
}

func (g *guardedRules) Rules(ctx context.Context, set mail.FilterSet) ([]mail.Rule, error) {
	rules, err := g.Store.Rules(ctx, set)
	for i := range rules {
		rules[i].Print = "print-" + strings.ReplaceAll(rules[i].Name, " ", "-")
	}
	return rules, err
}

var errChangedMeanwhile = mail.Say(i18n.New("The rules were changed elsewhere meanwhile: reload the page."))

func (g *guardedRules) refuse(ctx context.Context) error {
	g.seen = append(g.seen, mail.RulesSeenIn(ctx))
	return errChangedMeanwhile
}

func (g *guardedRules) ActivateRule(ctx context.Context, _ mail.FilterSet, _ string, _ bool) error {
	return g.refuse(ctx)
}
func (g *guardedRules) DeleteRule(ctx context.Context, _ mail.FilterSet, _ string) error {
	return g.refuse(ctx)
}
func (g *guardedRules) MoveRule(ctx context.Context, _ mail.FilterSet, _ string, _ int) error {
	return g.refuse(ctx)
}
func (g *guardedRules) SaveRule(ctx context.Context, _ mail.FilterSet, _ string, _ mail.Rule) error {
	return g.refuse(ctx)
}

// The pages hand back what they read: the list on each gesture, the form on its saving; a refusal because the rules changed keeps what was typed.
func TestTheRulesPagesHandBackWhatTheyRead(t *testing.T) {
	account, _ := serverAccount(t)
	g := &guardedRules{Store: account}
	h := testServer(t, g, "").Handler()
	name := account.Rules_[0].Name
	print := "print-" + strings.ReplaceAll(name, " ", "-")
	_, list := get(t, h, "/ng/reglages/filtres", nil)
	for _, c := range []string{`name="empreinte" value="` + print + `"`} {
		if !strings.Contains(list, c) {
			t.Errorf("the list lacks %s", c)
		}
	}
	_, form := get(t, h, "/ng/reglages/regles/modifier?nom="+url.QueryEscape(name), nil)
	for _, c := range []string{`name="empreinte" value="` + print + `"`} {
		if !strings.Contains(form, c) {
			t.Errorf("the form lacks %s", c)
		}
	}
	for _, op := range []string{"activer", "desactiver", "monter", "descendre", "supprimer"} {
		res, _ := sendForm(t, h, "/ng/reglages/regles/action", url.Values{"op": {op}, "nom": {name}, "empreinte": {print}})
		if res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s: code %d", op, res.StatusCode)
		}
	}
	f := formRuleValid()
	f.Set("ancien", name)
	f.Set("empreinte", print)
	res, body := sendForm(t, h, "/ng/reglages/regles", f)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `value="compta@"`) || !strings.Contains(body, `name="empreinte" value="`+print+`"`) {
		t.Errorf("a refusal keeps what was typed and what was read: %d", res.StatusCode)
	}
	want := mail.RulesSeen{Print: print}
	if len(g.seen) != 6 {
		t.Fatalf("%d gestures reached the source", len(g.seen))
	}
	for i, s := range g.seen {
		if s != want {
			t.Errorf("gesture %d handed %+v, want %+v", i, s, want)
		}
	}
}

// twinRules says a print that tells two rules of the same name apart: the name and the value of the first condition.
type twinRules struct{ *demo.Store }

func (g twinRules) Rules(ctx context.Context, set mail.FilterSet) ([]mail.Rule, error) {
	rules, err := g.Store.Rules(ctx, set)
	for i := range rules {
		rules[i].Print = "print-" + rules[i].Name
		if len(rules[i].Conditions) > 0 {
			rules[i].Print += "-" + rules[i].Conditions[0].Value
		}
	}
	return rules, err
}

func twoOfTheName(account *demo.Store) {
	for _, v := range []string{"un", "deux"} {
		account.Rules_ = append(account.Rules_, mail.Rule{Name: "Doublon", Active: true, All: true,
			Conditions: []mail.Condition{{Field: mail.FieldSubject, Comparison: mail.CompContains, Value: v}}, Read: true})
	}
}

// « Modifier » ouvre la règle que la page montrait, même quand deux règles portent le même nom ; une règle changée depuis ne s'ouvre pas.
func TestEditOpensTheRuleShownWhenTwoBearTheName(t *testing.T) {
	account, _ := serverAccount(t)
	twoOfTheName(account)
	h := testServer(t, twinRules{account}, "").Handler()
	_, list := get(t, h, "/ng/reglages/filtres", nil)
	for _, c := range []string{`?nom=Doublon&amp;empreinte=print-Doublon-un"`, `?nom=Doublon&amp;empreinte=print-Doublon-deux"`} {
		if !strings.Contains(list, c) {
			t.Errorf("la liste n'a pas le lien %s", c)
		}
	}
	_, body := get(t, h, "/ng/reglages/regles/modifier?nom=Doublon&empreinte=print-Doublon-deux", nil)
	if !strings.Contains(body, `value="deux"`) || strings.Contains(body, `value="un"`) {
		t.Errorf("la seconde s'ouvre : %s", body)
	}
	if res, _ := get(t, h, "/ng/reglages/regles/modifier?nom=Doublon&empreinte=print-Doublon-trois", nil); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("une règle qui n'est plus celle de la page : %d", res.StatusCode)
	}
	if _, body := get(t, h, "/ng/reglages/regles/modifier?nom=Doublon", nil); !strings.Contains(body, `value="un"`) {
		t.Error("sans empreinte, la première")
	}
}

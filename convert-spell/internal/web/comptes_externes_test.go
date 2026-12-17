// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// externalProbe records what the front asks of the server.
type externalProbe struct {
	mail.Store
	tests, saves []string // the passwords they carried
	saved        []mail.ExternalAccount
	imports      []string
	status       *mail.ImportStatus
	settings     *mail.ExternalSettings
}

func (p *externalProbe) ExternalSettings(ctx context.Context) (mail.ExternalSettings, error) {
	if p.settings != nil {
		return *p.settings, nil
	}
	return p.Store.ExternalSettings(ctx)
}

func (p *externalProbe) TestExternal(ctx context.Context, a mail.ExternalAccount, password string) error {
	p.tests = append(p.tests, password)
	return p.Store.TestExternal(ctx, a, password)
}

func (p *externalProbe) SaveExternal(ctx context.Context, a mail.ExternalAccount, password string) (string, error) {
	p.saves = append(p.saves, password)
	p.saved = append(p.saved, a)
	return p.Store.SaveExternal(ctx, a, password)
}

func (p *externalProbe) ImportExternal(ctx context.Context, id string) error {
	p.imports = append(p.imports, id)
	return p.Store.ImportExternal(ctx, id)
}

func (p *externalProbe) ImportStatus(ctx context.Context, id string) (mail.ImportStatus, error) {
	if p.status != nil {
		return *p.status, nil
	}
	return p.Store.ImportStatus(ctx, id)
}

// externalServer is the demo, its servers resolved as the demo does, its documentation range open.
func externalServer(t *testing.T) (*demo.Store, *externalProbe, http.Handler) {
	t.Helper()
	account := demo.New(time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC))
	probe := &externalProbe{Store: account}
	s, err := New(probe, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseResolver(demo.Resolve)
	if err := s.AllowSourceRanges(demo.DemoRanges); err != nil {
		t.Fatal(err)
	}
	return account, probe, s.Handler()
}

func formExternal(kind string) url.Values {
	return url.Values{"type": {kind}, "nom": {"Bureau"}, "serveur": {"imap.exemple.fr"}, "securite": {"ssl"}, "port": {""},
		"utilisateur": {"camille@exemple.fr"}, "motdepasse": {"secret"}, "actif": {"on"}}
}

func externalNamed(t *testing.T, s *demo.Store, name string) mail.ExternalAccount {
	t.Helper()
	l, err := s.ExternalAccounts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(a mail.ExternalAccount) bool { return a.Name == name })
	if i < 0 {
		t.Fatalf("aucun compte externe %q : %+v", name, l)
	}
	return l[i]
}

// The account made in Classic goes in clear: the list says so, and offers no collection.
func TestExternalList(t *testing.T) {
	_, _, h := externalServer(t)
	res, body := get(t, h, "/ng/reglages/comptes", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	for _, want := range []string{"Ancienne adresse", "POP · pop.ailleurs.invalid:110 · aucun chiffrement · camille", "Dossier : Boîte de réception · copie laissée sur le serveur distant",
		"Relève automatique toutes les 10 minutes.", "le mot de passe passe en clair", "?id=ds-1", "Ajouter un compte POP", "Ajouter un compte IMAP"} {
		if !strings.Contains(body, want) {
			t.Errorf("la liste ne dit pas %q", want)
		}
	}
	if strings.Contains(body, "data-relever") {
		t.Error("un compte en clair se relève depuis la liste")
	}
}

func TestExternalCreate(t *testing.T) {
	account, probe, h := externalServer(t)
	res, body := sendForm(t, h, "/ng/reglages/comptes", formExternal(mail.ExternalIMAP))
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/comptes?ok=compte-externe" {
		t.Fatalf("code %d : %s", res.StatusCode, body)
	}
	a := externalNamed(t, account, "Bureau")
	if a.Kind != mail.ExternalIMAP || a.Port != 993 || a.Security != mail.SecuritySSL || a.TwoWay || !a.Enabled || a.Host != "imap.exemple.fr" || a.Username != "camille@exemple.fr" {
		t.Errorf("%+v", a)
	}
	if f := folder(t, account, "Bureau"); f.ID != a.Folder {
		t.Errorf("dossier %q, celui du compte %q", f.ID, a.Folder)
	}
	// Tested first, as Classic does, with the password typed.
	if !slices.Equal(probe.tests, []string{"secret"}) || !slices.Equal(probe.saves, []string{"secret"}) {
		t.Errorf("tests %v, enregistrements %v", probe.tests, probe.saves)
	}
	// Both directions only when asked; STARTTLS takes its own port; a copy stays on a POP server
	// only when asked.
	f := formExternal(mail.ExternalIMAP)
	f.Set("nom", "Deux sens")
	f.Set("deux-sens", "on")
	f.Set("securite", "tls")
	if res, body := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d : %s", res.StatusCode, body)
	}
	if a := externalNamed(t, account, "Deux sens"); !a.TwoWay || a.Port != 143 {
		t.Errorf("%+v", a)
	}
	f = formExternal(mail.ExternalPOP)
	f.Set("nom", "Pop")
	f.Set("port", "995")
	f.Del("actif")
	if res, body := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d : %s", res.StatusCode, body)
	}
	if a := externalNamed(t, account, "Pop"); a.LeaveOnServer || a.Enabled || a.Port != 995 {
		t.Errorf("%+v", a)
	}
	f.Set("nom", "Pop 2")
	f.Set("laisser", "on")
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	if a := externalNamed(t, account, "Pop 2"); !a.LeaveOnServer {
		t.Errorf("%+v", a)
	}
}

// What the front does not write: no clear, no fallback, no private server, no other port, no name
// that would make folders, no account without its password.
func TestExternalRefused(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(url.Values)
		want   string
	}{
		{"en clair", func(f url.Values) { f.Set("securite", mail.SecurityClear) }, "SSL/TLS ou STARTTLS"},
		{"repli", func(f url.Values) { f.Set("securite", mail.SecurityMaybeTLS) }, "SSL/TLS ou STARTTLS"},
		{"sans sécurité", func(f url.Values) { f.Del("securite") }, "SSL/TLS ou STARTTLS"},
		{"serveur interne", func(f url.Values) { f.Set("serveur", "imap.interne.exemple.fr") }, "seules les adresses publiques"},
		{"adresse privée", func(f url.Values) { f.Set("serveur", "192.168.1.10") }, "seules les adresses publiques"},
		{"bouclage", func(f url.Values) { f.Set("serveur", "[::1]") }, "seules les adresses publiques"},
		{"nom local", func(f url.Values) { f.Set("serveur", "localhost") }, "pas valide"},
		{"port", func(f url.Values) { f.Set("port", "2525") }, "port n’est pas autorisé"},
		{"port illisible", func(f url.Values) { f.Set("port", "99999") }, "de 1 à 65535"},
		{"sans serveur", func(f url.Values) { f.Set("serveur", " ") }, "Indiquez le serveur"},
		{"nom en chemin", func(f url.Values) { f.Set("nom", "a/b") }, "ni /"},
		{"sans nom", func(f url.Values) { f.Set("nom", "") }, "Donnez un nom"},
		{"nom pris", func(f url.Values) { f.Set("nom", "ANCIENNE ADRESSE") }, "porte déjà ce nom"},
		{"sans utilisateur", func(f url.Values) { f.Set("utilisateur", "") }, "nom d’utilisateur"},
		{"utilisateur à saut", func(f url.Values) { f.Set("utilisateur", "a\r\nb") }, "pas valide"},
		{"sans mot de passe", func(f url.Values) { f.Del("motdepasse") }, "mot de passe du compte distant"},
		{"type inconnu", func(f url.Values) { f.Set("type", "exchange") }, "POP ou IMAP"},
	} {
		account, probe, h := externalServer(t)
		f := formExternal(mail.ExternalIMAP)
		c.change(f)
		res, body := sendForm(t, h, "/ng/reglages/comptes", f)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) {
			t.Errorf("%s : code %d, attendu %q", c.name, res.StatusCode, c.want)
		}
		if len(probe.tests)+len(probe.saves) > 0 {
			t.Errorf("%s : le serveur a été sollicité (%v, %v)", c.name, probe.tests, probe.saves)
		}
		if l, _ := account.ExternalAccounts(t.Context()); len(l) != 1 {
			t.Errorf("%s : %d comptes", c.name, len(l))
		}
		if strings.Contains(body, `value="secret"`) {
			t.Errorf("%s : la page réécrit le mot de passe", c.name)
		}
		if strings.Contains(body, `name="forcer"`) {
			t.Errorf("%s : « Enregistrer malgré l’échec » offert sans test", c.name)
		}
	}
	// Without the operator's range, the documentation addresses are refused like the others.
	account := demo.New(time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC))
	s, _ := New(account, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.UseResolver(demo.Resolve)
	if res, body := sendForm(t, s.Handler(), "/ng/reglages/comptes", formExternal(mail.ExternalIMAP)); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "seules les adresses publiques") {
		t.Errorf("sans plage ouverte : code %d", res.StatusCode)
	}
}

// The class of service: the front checks it before offering and before writing; removing stays
// possible.
func TestExternalForbidden(t *testing.T) {
	account, probe, h := externalServer(t)
	account.ForbidExternal()
	_, body := get(t, h, "/ng/reglages/comptes", nil)
	if strings.Contains(body, "Ajouter un compte") || strings.Contains(body, "/reglages/comptes/modifier") || !strings.Contains(body, "ne permet pas d’ajouter") {
		t.Error("la liste offre ce que la classe de service refuse")
	}
	if res, _ := get(t, h, "/ng/reglages/comptes/modifier?type=imap", nil); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("formulaire : code %d", res.StatusCode)
	}
	if res, body := sendForm(t, h, "/ng/reglages/comptes", formExternal(mail.ExternalIMAP)); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ne permet pas les comptes IMAP") {
		t.Errorf("enregistrement : code %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/reglages/comptes/tester", "/ng/reglages/comptes", formExternal(mail.ExternalPOP)); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("test : code %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/reglages/comptes/relever", "/ng/reglages/comptes", url.Values{"id": {"ds-1"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("relève : code %d", res.StatusCode)
	}
	if len(probe.tests)+len(probe.saves)+len(probe.imports) > 0 {
		t.Errorf("le serveur a été sollicité : %v %v %v", probe.tests, probe.saves, probe.imports)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/comptes/supprimer", url.Values{"id": {"ds-1"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("suppression : code %d", res.StatusCode)
	}
	// POP alone: only its form is offered, and an IMAP account is neither made nor collected.
	account, probe, h = externalServer(t)
	probe.settings = &mail.ExternalSettings{POP: true}
	_, body = get(t, h, "/ng/reglages/comptes", nil)
	if !strings.Contains(body, "Ajouter un compte POP") || strings.Contains(body, "Ajouter un compte IMAP") {
		t.Error("POP seul : la liste offre IMAP")
	}
	if _, body := get(t, h, "/ng/reglages/comptes/modifier?type=imap", nil); !strings.Contains(body, "Nouveau compte POP") || !strings.Contains(body, `name="type" value="pop3"`) {
		t.Error("POP seul : le formulaire IMAP s’ouvre")
	}
	if res, body := sendForm(t, h, "/ng/reglages/comptes", formExternal(mail.ExternalIMAP)); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ne permet pas les comptes IMAP") {
		t.Errorf("POP seul, IMAP enregistré : code %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", formExternal(mail.ExternalPOP)); res.StatusCode != http.StatusSeeOther {
		t.Errorf("POP seul, POP refusé : code %d", res.StatusCode)
	}
	probe.settings = &mail.ExternalSettings{IMAP: true}
	_, body = get(t, h, "/ng/reglages/comptes", nil)
	if strings.Contains(body, "/reglages/comptes/modifier?id=ds-1") || strings.Contains(body, `data-relever="`+externalNamed(t, account, "Bureau").ID+`"`) {
		t.Error("IMAP seul : un compte POP se modifie ou se relève")
	}
	bureau := externalNamed(t, account, "Bureau").ID
	if res, body := sendScript(t, h, "/ng/reglages/comptes/relever", "/ng/reglages/comptes", url.Values{"id": {bureau}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ne permet plus les comptes POP") {
		t.Errorf("IMAP seul, relève POP : code %d : %s", res.StatusCode, body)
	}
	if slices.Contains(probe.imports, bureau) {
		t.Error("IMAP seul : le compte POP relevé")
	}
	if res, _ := get(t, h, "/ng/reglages/comptes/modifier?id=ds-1", nil); res.StatusCode != http.StatusOK {
		t.Errorf("IMAP seul, compte POP : code %d", res.StatusCode)
	} else if _, body := get(t, h, "/ng/reglages/comptes/modifier?id=ds-1", nil); !strings.Contains(body, "ne peut plus qu’être supprimé") {
		t.Error("IMAP seul : le formulaire POP ne dit pas qu’il ne peut plus qu’être supprimé")
	}
}

// The stored password goes nowhere else: changing the server, the port, the security or the user
// asks for it again. The kind and the direction do not change.
func TestExternalChange(t *testing.T) {
	account, probe, h := externalServer(t)
	f := formExternal(mail.ExternalIMAP)
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("création : code %d", res.StatusCode)
	}
	a := externalNamed(t, account, "Bureau")
	f.Set("id", a.ID)
	f.Del("motdepasse")
	for field, value := range map[string]string{"serveur": "mail.exemple.fr", "port": "143", "securite": "tls", "utilisateur": "autre"} {
		g := url.Values{}
		for k, v := range f {
			g[k] = slices.Clone(v)
		}
		g.Set(field, value)
		if field == "securite" {
			g.Set("port", "993")
		}
		res, body := sendForm(t, h, "/ng/reglages/comptes", g)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Retapez le mot de passe") {
			t.Errorf("%s changé sans mot de passe : code %d", field, res.StatusCode)
		}
	}
	// A new name, a direction asked again, another kind: saved without a password nor a test, the
	// kind and direction as they were.
	probe.tests, probe.saves = nil, nil
	f.Set("nom", "Bureau principal")
	f.Set("type", mail.ExternalPOP)
	f.Set("deux-sens", "on")
	f.Set("serveur", " IMAP.Exemple.FR. ")
	if res, body := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("renommage : code %d : %s", res.StatusCode, body)
	}
	b := externalNamed(t, account, "Bureau principal")
	if b.ID != a.ID || b.Kind != mail.ExternalIMAP || b.TwoWay || b.Folder != a.Folder || b.Host != "imap.exemple.fr" {
		t.Errorf("%+v", b)
	}
	if len(probe.tests) != 0 || !slices.Equal(probe.saves, []string{""}) {
		t.Errorf("tests %v, enregistrements %v", probe.tests, probe.saves)
	}
	// What the front asks, not only what the demo keeps.
	if s := probe.saved[len(probe.saved)-1]; s.TwoWay || s.Kind != mail.ExternalIMAP || s.Folder != a.Folder {
		t.Errorf("envoyé : %+v", s)
	}
	// With the password, the server changes, after a test.
	f.Set("serveur", "mail.exemple.fr")
	f.Set("motdepasse", "neuf")
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("changement de serveur : code %d", res.StatusCode)
	}
	if b := externalNamed(t, account, "Bureau principal"); b.Host != "mail.exemple.fr" || !slices.Equal(probe.tests, []string{"neuf"}) {
		t.Errorf("%+v, tests %v", b, probe.tests)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", url.Values{"id": {"ds-x"}, "nom": {"x"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("compte inconnu : code %d", res.StatusCode)
	}
}

// The account made in Classic, in clear: its form asks for SSL/TLS or STARTTLS, and the password
// with it.
func TestExternalClearAccount(t *testing.T) {
	account, _, h := externalServer(t)
	res, body := get(t, h, "/ng/reglages/comptes/modifier?id=ds-1", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	if !strings.Contains(body, `<option value="">Choisir</option>`) || strings.Contains(body, `value="cleartext"`) || strings.Contains(body, " selected") ||
		!strings.Contains(body, "le mot de passe passe en clair") {
		t.Error("le formulaire n’impose pas de choisir un chiffrement")
	}
	if strings.Contains(body, `name="type"`) || strings.Contains(body, `name="deux-sens"`) || !strings.Contains(body, `name="laisser" checked`) {
		t.Error("champs d’un compte POP existant")
	}
	f := url.Values{"id": {"ds-1"}, "nom": {"Ancienne adresse"}, "serveur": {"pop.ailleurs.invalid"}, "port": {"110"}, "securite": {"tls"},
		"utilisateur": {"camille"}, "actif": {"on"}, "laisser": {"on"}}
	if res, body := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Retapez le mot de passe") {
		t.Errorf("sans mot de passe : code %d", res.StatusCode)
	}
	f.Set("motdepasse", "secret")
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	if a := externalNamed(t, account, "Ancienne adresse"); a.Security != mail.SecurityStartTLS || a.Port != 110 || a.Folder != mail.FolderInbox {
		t.Errorf("%+v", a)
	}
}

// The test goes out with what was typed; a failure is said in a few words of the front's.
func TestExternalTest(t *testing.T) {
	_, probe, h := externalServer(t)
	page := "/ng/reglages/comptes/modifier"
	res, body := sendScript(t, h, "/ng/reglages/comptes/tester", page, formExternal(mail.ExternalIMAP))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Connexion réussie") || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("code %d : %s", res.StatusCode, body)
	}
	for change, want := range map[string]string{"mauvais": "refuse ce nom d’utilisateur", "imap.injoignable.exemple.fr": "ne répond pas", "": "Tapez le mot de passe"} {
		f := formExternal(mail.ExternalIMAP)
		if strings.Contains(change, ".") {
			f.Set("serveur", change)
		} else {
			f.Set("motdepasse", change)
		}
		if res, body := sendScript(t, h, "/ng/reglages/comptes/tester", page, f); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, want) {
			t.Errorf("%q : code %d : %s", change, res.StatusCode, body)
		}
	}
	// A stored account is tested with the password typed, never with the one the server keeps.
	f := url.Values{"id": {"ds-1"}, "nom": {"Ancienne adresse"}, "serveur": {"pop.ailleurs.invalid"}, "securite": {"ssl"}, "utilisateur": {"camille"}}
	if res, body := sendScript(t, h, "/ng/reglages/comptes/tester", page, f); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "le test ne se sert jamais") {
		t.Errorf("sans mot de passe : code %d : %s", res.StatusCode, body)
	}
	if slices.Sort(probe.tests); !slices.Equal(probe.tests, []string{"mauvais", "secret", "secret"}) {
		t.Errorf("tests : %v", probe.tests)
	}
	// Without the script: the form comes back with the result, and without the password.
	res, body = sendForm(t, h, "/ng/reglages/comptes/tester", formExternal(mail.ExternalIMAP))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Connexion réussie") || strings.Contains(body, `value="secret"`) || !strings.Contains(body, "Retapez-le") {
		t.Errorf("sans script : code %d", res.StatusCode)
	}
}

// A failed test keeps the save back, unless asked; and a save with a password counts as a test.
func TestExternalSaveTested(t *testing.T) {
	account, probe, h := externalServer(t)
	f := formExternal(mail.ExternalIMAP)
	f.Set("motdepasse", "mauvais")
	res, body := sendForm(t, h, "/ng/reglages/comptes", f)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `name="forcer"`) || !strings.Contains(body, "refuse ce nom") {
		t.Fatalf("code %d", res.StatusCode)
	}
	if len(probe.saves) != 0 {
		t.Error("enregistré malgré l’échec")
	}
	f.Set("forcer", "1")
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("forcé : code %d", res.StatusCode)
	}
	if len(probe.tests) != 1 || !slices.Equal(probe.saves, []string{"mauvais"}) {
		t.Errorf("tests %v, enregistrements %v", probe.tests, probe.saves)
	}
	_ = externalNamed(t, account, "Bureau")
}

// Each test, collection or save with a password makes the server connect elsewhere: ten per
// quarter of an hour.
func TestExternalLimit(t *testing.T) {
	_, probe, h := externalServer(t)
	for i := range remoteRules.Account.Limit {
		if res, _ := sendScript(t, h, "/ng/reglages/comptes/tester", "/ng/reglages/comptes", formExternal(mail.ExternalIMAP)); res.StatusCode != http.StatusOK {
			t.Fatalf("essai %d : code %d", i+1, res.StatusCode)
		}
	}
	res, body := sendScript(t, h, "/ng/reglages/comptes/tester", "/ng/reglages/comptes", formExternal(mail.ExternalIMAP))
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Trop d’essais") || !strings.Contains(body, "dans 15 minutes") {
		t.Errorf("au-delà : code %d : %s", res.StatusCode, body)
	}
	if res, body := sendForm(t, h, "/ng/reglages/comptes", formExternal(mail.ExternalIMAP)); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Trop d’essais") {
		t.Errorf("enregistrement au-delà : code %d", res.StatusCode)
	}
	if len(probe.tests) != remoteRules.Account.Limit || len(probe.saves) != 0 {
		t.Errorf("tests %d, enregistrements %d", len(probe.tests), len(probe.saves))
	}
	// A save without a password reaches nothing new; a collection does, and waits likewise.
	_, probe2, h2 := externalServer(t)
	f := formExternal(mail.ExternalPOP)
	if res, _ := sendForm(t, h2, "/ng/reglages/comptes", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("création : code %d", res.StatusCode)
	}
	l, _ := probe2.ExternalAccounts(t.Context())
	id := l[len(l)-1].ID
	for i := 1; i < remoteRules.Account.Limit; i++ {
		if res, _ := sendScript(t, h2, "/ng/reglages/comptes/relever", "/ng/reglages/comptes", url.Values{"id": {id}}); res.StatusCode != http.StatusAccepted {
			t.Fatalf("relève %d : code %d", i, res.StatusCode)
		}
	}
	if res, body := sendScript(t, h2, "/ng/reglages/comptes/relever", "/ng/reglages/comptes", url.Values{"id": {id}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Trop d’essais") {
		t.Errorf("relève au-delà : code %d : %s", res.StatusCode, body)
	}
	if len(probe2.imports) != remoteRules.Account.Limit-1 {
		t.Errorf("relèves : %d", len(probe2.imports))
	}
	if remoteRules.Account != remoteRules.Pair || remoteRules.Account.Window != 15*time.Minute || remoteRules.Address.Limit < 10*remoteRules.Account.Limit {
		t.Errorf("règles : %+v", remoteRules)
	}
}

func TestExternalCollect(t *testing.T) {
	account, probe, h := externalServer(t)
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", formExternal(mail.ExternalIMAP)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("création : code %d", res.StatusCode)
	}
	a := externalNamed(t, account, "Bureau")
	res, body := sendScript(t, h, "/ng/reglages/comptes/relever", "/ng/reglages/comptes", url.Values{"id": {a.ID}})
	if res.StatusCode != http.StatusAccepted || body != "Relève lancée." {
		t.Errorf("code %d : %s", res.StatusCode, body)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/comptes/relever", url.Values{"id": {a.ID}}); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/comptes?ok=releve" {
		t.Errorf("sans script : code %d", res.StatusCode)
	}
	// In clear, the server would send the password so: refused.
	res, body = sendScript(t, h, "/ng/reglages/comptes/relever", "/ng/reglages/comptes", url.Values{"id": {"ds-1"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "en clair") {
		t.Errorf("en clair : code %d : %s", res.StatusCode, body)
	}
	if !slices.Equal(probe.imports, []string{a.ID, a.ID}) {
		t.Errorf("relèves : %v", probe.imports)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/comptes/relever", url.Values{"id": {"ds-x"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("inconnu : code %d", res.StatusCode)
	}
	// Made elsewhere towards an internal server, encrypted: collected only from the server's own
	// schedule, never at the front's request.
	internal := a
	internal.Host = "imap.interne.exemple.fr"
	if _, err := account.SaveExternal(t.Context(), internal, ""); err != nil {
		t.Fatal(err)
	}
	res, body = sendScript(t, h, "/ng/reglages/comptes/relever", "/ng/reglages/comptes", url.Values{"id": {a.ID}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "seules les adresses publiques") {
		t.Errorf("serveur interne : code %d : %s", res.StatusCode, body)
	}
	if res, body := sendForm(t, h, "/ng/reglages/comptes/relever", url.Values{"id": {a.ID}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Bureau : Ce serveur") {
		t.Errorf("serveur interne, sans script : code %d", res.StatusCode)
	}
	if len(probe.imports) != 2 {
		t.Errorf("relèves : %v", probe.imports)
	}
	for st, want := range map[*mail.ImportStatus]collectionState{
		{Running: true}:                        {Message: "Relève en cours…"},
		{}:                                     {Message: "Relève en cours…"},
		{Success: true}:                        {Done: true, Message: "Relève terminée."},
		{Failure: mail.ErrExternalLogin}:       {Done: true, Failed: true, Message: "La relève a échoué. Le serveur distant refuse ce nom d’utilisateur ou ce mot de passe."},
		{Failure: mail.ErrExternalUnreachable}: {Done: true, Failed: true, Message: "La relève a échoué. Le serveur distant ne répond pas : vérifiez son nom et son port."},
		{Running: true, Failure: mail.ErrExternalTLS}: {Message: "Relève en cours…"},
	} {
		probe.status = st
		res, body := get(t, h, "/ng/reglages/comptes/releve?id="+a.ID, nil)
		var got collectionState
		if err := json.Unmarshal([]byte(body), &got); err != nil || res.StatusCode != http.StatusOK || got != want || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%+v : code %d, %+v %v", *st, res.StatusCode, got, err)
		}
	}
}

// Removing keeps the folder unless the trash is asked for, and never sends a folder of the server's
// own there.
func TestExternalDelete(t *testing.T) {
	account, _, h := externalServer(t)
	if res, _ := sendForm(t, h, "/ng/reglages/comptes", formExternal(mail.ExternalIMAP)); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("création : code %d", res.StatusCode)
	}
	a := externalNamed(t, account, "Bureau")
	_, body := get(t, h, "/ng/reglages/comptes/supprimer?id="+a.ID, nil)
	if !strings.Contains(body, `name="corbeille"`) || !strings.Contains(body, "« Bureau »") {
		t.Error("la suppression n’offre pas la corbeille")
	}
	_, body = get(t, h, "/ng/reglages/comptes/supprimer?id=ds-1", nil)
	if strings.Contains(body, `name="corbeille"`) {
		t.Error("la Boîte de réception offerte à la corbeille")
	}
	res, _ := sendForm(t, h, "/ng/reglages/comptes/supprimer", url.Values{"id": {"ds-1"}, "corbeille": {"1"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/comptes?ok=compte-externe-supprime" {
		t.Errorf("ds-1 : code %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if folders, _ := account.Folders(t.Context()); !slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.ID == mail.FolderInbox && !f.Trash }) {
		t.Error("la Boîte de réception a bougé")
	}
	res, _ = sendForm(t, h, "/ng/reglages/comptes/supprimer", url.Values{"id": {a.ID}, "corbeille": {"1"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/comptes?ok=compte-externe-supprime-corbeille" {
		t.Errorf("%s : code %d %s", a.ID, res.StatusCode, res.Header.Get("Location"))
	}
	if l, _ := account.ExternalAccounts(t.Context()); len(l) != 0 {
		t.Errorf("restent %+v", l)
	}
	folders, _ := account.Folders(t.Context())
	if i := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.ID == a.Folder }); i < 0 || !folders[i].Trash {
		t.Errorf("le dossier du compte n’est pas à la corbeille")
	}
}

func TestCollectionText(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "Aucune relève automatique : utilisez « Relever maintenant ».", time.Minute: "Relève automatique chaque minute.",
		10 * time.Minute: "Relève automatique toutes les 10 minutes.", 90 * time.Second: "Relève automatique toutes les 2 minutes.",
		time.Hour: "Relève automatique toutes les heures.", 3 * time.Hour: "Relève automatique toutes les 3 heures.", 90 * time.Minute: "Relève automatique toutes les 90 minutes.",
		24 * time.Hour: "Relève automatique une fois par jour.", 48 * time.Hour: "Relève automatique tous les 2 jours."} {
		if got := collectionText(french, mail.ExternalAccount{Enabled: true, Interval: d}); got != want {
			t.Errorf("%v : %q", d, got)
		}
	}
	if got := collectionText(french, mail.ExternalAccount{Interval: time.Hour}); got != "Relève désactivée." {
		t.Errorf("désactivée : %q", got)
	}
	if got := cutText("a\n\tb  "+strings.Repeat("é", 300), 10); got != "a b éééééé…" {
		t.Errorf("cutText : %q", got)
	}
	for d, want := range map[time.Duration]string{time.Second: "dans une minute", time.Minute: "dans une minute", time.Minute + time.Second: "dans 2 minutes",
		15 * time.Minute: "dans 15 minutes", 15*time.Minute - time.Millisecond: "dans 15 minutes"} {
		if got := inMinutes(french, d); got != want {
			t.Errorf("%v : %q", d, got)
		}
	}
	if !userFolder("257") || userFolder("2") || userFolder("") || userFolder("abc") || userFolder("255") || !userFolder("256") {
		t.Error("userFolder")
	}
}

// movedServer has two IMAP accounts that failed: one still leads where it may, one whose name now
// leads to an address of the inside.
type movedServer struct{ *demo.Store }

func (m movedServer) ExternalAccounts(context.Context) ([]mail.ExternalAccount, error) {
	since := time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)
	return []mail.ExternalAccount{
		{ID: "ds-ok", Name: "Bureau", Kind: mail.ExternalIMAP, Host: "imap.exemple.fr", Port: 993, Security: mail.SecuritySSL,
			Folder: mail.FolderInbox, Enabled: true, LastError: "authentification refusée", FailingSince: since},
		{ID: "ds-moved", Name: "Déplacé", Kind: mail.ExternalIMAP, Host: "imap.interne.exemple.fr", Port: 993, Security: mail.SecuritySSL,
			Folder: mail.FolderInbox, Enabled: true, LastError: "* OK serveur du dedans prêt", FailingSince: since},
	}, nil
}

// Each server is checked again at each listing: one that now leads where it may not says so, and
// neither what its last collection reported nor a way to collect it now.
func TestExternalListChecksAgain(t *testing.T) {
	s, err := New(movedServer{demo.New(time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC))}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.UseResolver(demo.Resolve)
	if err := s.AllowSourceRanges(demo.DemoRanges); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, s.Handler(), "/ng/reglages/comptes", nil)
	if !strings.Contains(body, "Dernier échec, depuis") || !strings.Contains(body, "authentification refusée") || !strings.Contains(body, `data-relever="ds-ok"`) {
		t.Errorf("the account that still passes: %s", body)
	}
	if strings.Contains(body, "serveur du dedans") || strings.Contains(body, `data-relever="ds-moved"`) ||
		!strings.Contains(body, "Ce serveur n’est pas joignable d’ici : seules les adresses publiques le sont. Corrigez son serveur, ou supprimez ce compte.") {
		t.Errorf("the account that moved: %s", body)
	}
	if strings.Count(body, "Dernier échec") != 1 {
		t.Errorf("%d failures shown", strings.Count(body, "Dernier échec"))
	}
}

// The texts about an external account read in English too.
func TestExternalAccountInEnglish(t *testing.T) {
	if got := collectionText(english, mail.ExternalAccount{Enabled: true, Interval: 3 * time.Hour}); got != "Automatic collection every 3 hours." {
		t.Errorf("%q", got)
	}
	if got := inMinutes(english, 90*time.Second); got != "in 2 minutes" {
		t.Errorf("%q", got)
	}
	if got := externalErrorText(english, mail.ErrExternalLogin); got != "The remote server refuses this username or password." {
		t.Errorf("%q", got)
	}
	if got := unsafeText(english, mail.SecurityClear); !strings.HasPrefix(got, "This account connects without encryption") {
		t.Errorf("%q", got)
	}
}

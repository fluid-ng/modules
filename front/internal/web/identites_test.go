// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// identityStore is a source whose personas are identities, as the core's: the demo for the rest, and the refusals of the core for
// what an identity is (its address given once, one forbidden, the main one kept, the bounds of a name and of a signature).
type identityStore struct {
	*demo.Store
	mu      sync.Mutex
	rows    []mail.Persona
	sigs    map[string]mail.Signature
	forbid  string
	written []mail.Signature
}

func newIdentityStore(t *testing.T) (*identityStore, http.Handler) {
	t.Helper()
	d := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	own, _ := d.Personas(t.Context())
	s := &identityStore{Store: d, sigs: map[string]mail.Signature{}}
	s.rows = []mail.Persona{
		{ID: "i1", FromName: own[0].FromName, FromAddress: own[0].FromAddress, Default: true, Bcc: []string{"archive@exemple.fr"}},
		{ID: "i2", FromName: "Accueil", FromAddress: "accueil@exemple.fr", ReplyToAddress: "reponses@exemple.fr"},
	}
	srv, err := New(s, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s, srv.Handler()
}

func (s *identityStore) IdentityBased() bool { return true }

func (s *identityStore) Personas(c context.Context) ([]mail.Persona, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.rows)
	for i := range out {
		if sig := s.sigs[out[i].ID]; sig.HTML != "" {
			out[i].SignatureID, out[i].ReplySignatureID = out[i].ID, out[i].ID
		}
	}
	return out, nil
}

func (s *identityStore) SavePersona(_ context.Context, p mail.Persona) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.EqualFold(p.FromAddress, s.forbid) {
		return mail.Say(i18n.New("The server does not let the account send from this address."))
	}
	if p.ID == "" {
		p.ID = "n" + p.FromAddress
		s.rows = append(s.rows, p)
		return nil
	}
	i := slices.IndexFunc(s.rows, func(r mail.Persona) bool { return r.ID == p.ID })
	if i < 0 {
		return mail.ErrNotFound
	}
	if !strings.EqualFold(s.rows[i].FromAddress, p.FromAddress) {
		return errors.New("the core does not change an address")
	}
	s.rows[i].FromName, s.rows[i].ReplyToName, s.rows[i].ReplyToAddress = p.FromName, p.ReplyToName, p.ReplyToAddress
	return nil
}

func (s *identityStore) DeletePersona(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = slices.DeleteFunc(s.rows, func(r mail.Persona) bool { return r.ID == id })
	return nil
}

func (s *identityStore) Signatures(_ context.Context) ([]mail.Signature, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Signature
	for _, r := range s.rows {
		sig := s.sigs[r.ID]
		sig.ID, sig.Name = r.ID, r.FromName+" <"+r.FromAddress+">"
		out = append(out, sig)
	}
	return out, nil
}

func (s *identityStore) SaveSignature(_ context.Context, sig mail.Signature) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.rows, func(r mail.Persona) bool { return r.ID == sig.ID }) {
		return mail.ErrNotOffered
	}
	s.sigs[sig.ID] = sig
	s.written = append(s.written, sig)
	return nil
}

func (s *identityStore) DeleteSignature(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sigs, id)
	return nil
}

func (s *identityStore) SendAddresses(_ context.Context) (mail.SendAddresses, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out mail.SendAddresses
	for _, r := range s.rows {
		out.Addresses = append(out.Addresses, r.FromAddress)
	}
	return out, nil
}

func (s *identityStore) Senders(c context.Context) ([]mail.Sender, error) {
	l, _ := s.Personas(c)
	var out []mail.Sender
	for i := range l {
		out = append(out, mail.Sender{Name: l[i].FromName, Email: l[i].FromAddress, Persona: &l[i]})
	}
	return out, nil
}

func TestIdentityFormOffersOnlyWhatAnIdentityHas(t *testing.T) {
	_, h := newIdentityStore(t)
	_, body := get(t, h, "/ng/reglages/personas/modifier?id=i2", nil)
	for _, gone := range []string{`name="nom"`, `name="signature"`, `name="signaturereponse"`, `name="auto"`, `name="regledossier"`, `name="dossier"`} {
		if strings.Contains(body, gone) {
			t.Errorf("an identity has no %s", gone)
		}
	}
	for _, want := range []string{`name="affichage"`, `name="repondrea"`, `name="repondreanom"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the form lacks %s", want)
		}
	}
	if !regexp.MustCompile(`name="adresse"[^>]*readonly`).MatchString(body) {
		t.Error("the address of an identity is shown, not edited")
	}
	_, body = get(t, h, "/ng/reglages/personas/modifier", nil)
	if regexp.MustCompile(`name="adresse"[^>]*readonly`).MatchString(body) || !strings.Contains(body, `type="email"`) {
		t.Error("a new identity has its address typed")
	}
	_, body = get(t, h, "/ng/reglages/personas", nil)
	if !strings.Contains(body, "Nouvelle identité") || strings.Contains(body, "Aucun choix automatique") {
		t.Error("the list speaks of identities and of no automatic choice")
	}
}

func TestIdentitySaveCreatesAndKeepsTheAddress(t *testing.T) {
	s, h := newIdentityStore(t)
	res, _ := sendForm(t, h, "/ng/reglages/personas", url.Values{"adresse": {"vente@exemple.fr"}, "affichage": {"Vente"}, "auto": {"on"}, "nom": {"ignoré"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	l, _ := s.Personas(t.Context())
	n := l[len(l)-1]
	if n.FromAddress != "vente@exemple.fr" || n.FromName != "Vente" || n.AutoReply || n.Name != "" {
		t.Errorf("created = %+v: the address and the name, nothing of a persona", n)
	}
	res, _ = sendForm(t, h, "/ng/reglages/personas", url.Values{"id": {"i2"}, "adresse": {"autre@exemple.fr"}, "affichage": {"Accueil 2"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	l, _ = s.Personas(t.Context())
	if l[1].FromAddress != "accueil@exemple.fr" || l[1].FromName != "Accueil 2" {
		t.Errorf("the address of an identity stays: %+v", l[1])
	}
}

func TestIdentityRefusalsComeBackInTheForm(t *testing.T) {
	s, h := newIdentityStore(t)
	s.forbid = "interdite@exemple.fr"
	long := url.Values{"adresse": {"x@exemple.fr"}, "affichage": {strings.Repeat("é", 129)}}
	for name, c := range map[string]struct {
		f    url.Values
		want string
	}{
		"forbidden by the core": {url.Values{"adresse": {"interdite@exemple.fr"}}, "ne laisse pas le compte écrire"},
		"bad address":           {url.Values{"adresse": {"pas une adresse"}}, "pas valide"},
		"name over 256 octets":  {long, "256 octets"},
		"two lines":             {url.Values{"adresse": {"x@exemple.fr"}, "affichage": {"A\nB"}}, "sur une ligne"},
		"bad reply":             {url.Values{"adresse": {"x@exemple.fr"}, "repondrea": {"x"}}, "réponse n’est pas valide"},
	} {
		res, body := sendForm(t, h, "/ng/reglages/personas", c.f)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) || !strings.Contains(body, `name="adresse"`) {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	if l, _ := s.Personas(t.Context()); len(l) != 2 {
		t.Errorf("nothing is saved: %d", len(l))
	}
}

func TestIdentitySignatureIsCleanedAndGivesItsText(t *testing.T) {
	s, h := newIdentityStore(t)
	hostile := `<p onclick="x()">Alice <b>A</b></p><script>alert(1)</script><a href="javascript:alert(2)">lien</a><img src="https://pixel.example/p.gif" onerror="y()">`
	res, _ := sendForm(t, h, "/ng/reglages/signatures", url.Values{"id": {"i2"}, "html": {hostile}, "nom": {"ignoré"}, "carte": {"contact-1"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	got := s.written[0]
	for _, bad := range []string{"onclick", "<script", "javascript:", "onerror", "alert"} {
		if strings.Contains(got.HTML, bad) || strings.Contains(got.Text, bad) {
			t.Errorf("the signature kept %q: %q / %q", bad, got.HTML, got.Text)
		}
	}
	if !strings.Contains(got.Text, "Alice A") || got.Name != "" || got.ContactID != "" {
		t.Errorf("text %q, name %q, card %q: the text comes from the HTML, nothing else of a signature", got.Text, got.Name, got.ContactID)
	}
	if _, body := get(t, h, "/ng/reglages/signatures/modifier?id=i2", nil); strings.Contains(body, `name="carte"`) || strings.Contains(body, `name="nom"`) {
		t.Error("a signature of an identity has no name and no card")
	}
	if _, body := get(t, h, "/ng/reglages/signatures/modifier?id=i2", nil); strings.Contains(body, "data-sig-image") || strings.Contains(body, "Fichiers") || !strings.Contains(body, "ne prend pas d’image") {
		t.Error("the editor of an identity's signature has no image tool, and says so")
	}
	if res, _ := get(t, h, "/ng/reglages/signatures/modifier", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("a signature alone is not offered: %d", res.StatusCode)
	}
}

func TestIdentitySignatureOver64KiBIsSaidInOctets(t *testing.T) {
	s, h := newIdentityStore(t)
	res, body := sendForm(t, h, "/ng/reglages/signatures", url.Values{"id": {"i2"}, "html": {"<p>" + strings.Repeat("é", 33000) + "</p>"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "64 Kio") || len(s.written) != 0 {
		t.Errorf("over 65 536 octets, with 33 000 characters: %d, %d written", res.StatusCode, len(s.written))
	}
	res, _ = sendForm(t, h, "/ng/reglages/signatures", url.Values{"id": {"i2"}, "html": {"<p>" + strings.Repeat("é", 20000) + "</p>"}})
	if res.StatusCode != http.StatusSeeOther || len(s.written) != 1 {
		t.Errorf("40 000 octets pass, though over 10 240 characters: %d", res.StatusCode)
	}
}

var identityBadge = regexp.MustCompile(`<span class="rcp" data-identite>.*?name="cci" value="([^"]*)"`)

func TestNewCompositionCarriesTheIdentitysCopyOnce(t *testing.T) {
	_, h := newIdentityStore(t)
	_, body := get(t, h, "/ng/nouveau", nil)
	m := identityBadge.FindStringSubmatch(body)
	if m == nil || !strings.HasPrefix(m[1], "archive@exemple.fr") {
		t.Fatalf("the copy of the identity is on a new message, as its own badge:\n%.300s", body)
	}
	if !strings.Contains(body, `data-cci="archive@exemple.fr"`) {
		t.Error("the sender choice tells the copy, so that the page can change it with the sender")
	}
	// Already a recipient: not twice.
	_, body = get(t, h, "/ng/nouveau?a="+url.QueryEscape("archive@exemple.fr|Archive"), nil)
	if identityBadge.MatchString(body) {
		t.Error("an address already in To is not copied again")
	}
}

func TestReopenedDraftDoesNotBringTheCopyBack(t *testing.T) {
	_, h := newIdentityStore(t)
	// The writer removed the copy that came with the identity, and saved.
	res, body := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"a": {"compta@exemple.fr|Comptabilité"}, "objet": {"Note"}, "corps": {"<p>x</p>"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d: %s", res.StatusCode, body)
	}
	id := regexp.MustCompile(`"id":"([^"]+)"`).FindStringSubmatch(body)
	if id == nil {
		t.Fatalf("no draft id in %q", body)
	}
	_, body = get(t, h, "/ng/nouveau?type=brouillon&m="+id[1], nil)
	if strings.Contains(body, "archive@exemple.fr|") || strings.Contains(body, "data-identite") {
		t.Errorf("a reopened draft keeps the Bcc it was saved with, and the identity's copy does not come back:\n%.400s", body)
	}
}

// plainAbsenceStore is a source whose automatic reply is a message and its dates, as the core's: the demo for the rest.
type plainAbsenceStore struct {
	*demo.Store
	zone    *time.Location
	current mail.Absence
	written []mail.Absence
	stops   int
}

func newPlainAbsence(t *testing.T, zone string) (*plainAbsenceStore, http.Handler) {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	s := &plainAbsenceStore{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), zone: loc, current: mail.Absence{Offered: true, Remind: true}}
	srv, err := New(s, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s, srv.Handler()
}

func (s *plainAbsenceStore) PlainAbsence() bool                      { return true }
func (s *plainAbsenceStore) Timezone(context.Context) *time.Location { return s.zone }
func (s *plainAbsenceStore) Absence(context.Context) (mail.Absence, error) {
	return s.current, nil
}
func (s *plainAbsenceStore) WriteAbsence(_ context.Context, a mail.Absence) error {
	s.written = append(s.written, a)
	s.current = a
	s.current.Offered = true
	return nil
}
func (s *plainAbsenceStore) StopAbsence(context.Context) error { s.stops++; return nil }

func TestPlainAbsenceFormHasOnlyAMessageAndDates(t *testing.T) {
	s, h := newPlainAbsence(t, "Europe/Paris")
	_, body := get(t, h, "/ng/reglages/absence", nil)
	for _, gone := range []string{`name="exterieur"`, `name="message-exterieur"`, `name="agenda"`, `name="statut"`, `name="rappel"`, `name="rappel-offert"`} {
		if strings.Contains(body, gone) {
			t.Errorf("the core's reply has no %s", gone)
		}
	}
	for _, want := range []string{`name="active"`, `name="message"`, `name="du"`, `name="au"`, `name="journee"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the form lacks %s", want)
		}
	}
	s.current.HTML = "<p>Écrit <b>ailleurs</b></p><script>alert(1)</script>"
	_, body = get(t, h, "/ng/reglages/absence", nil)
	if !strings.Contains(body, "Écrit ailleurs") || strings.Contains(body, "alert(1)") || !strings.Contains(body, "mise en forme") {
		t.Errorf("a message with formatting only shows its text, cleaned, and says saving keeps the text:\n%.600s", body)
	}
}

func TestPlainAbsenceSaveKeepsOnlyWhatTheCoreHas(t *testing.T) {
	s, h := newPlainAbsence(t, "Europe/Paris")
	res, _ := sendForm(t, h, "/ng/reglages/absence", url.Values{"active": {"on"}, "message": {"En congé\r\nà bientôt"}, "du": {"2026-12-24"}, "au": {"2026-12-31"},
		"heures-offertes": {"1"}, "journee": {"1"}, "exterieur": {"tous"}, "message-exterieur": {"autre"}, "agenda": {"on"}, "statut": {"occupe"}, "rappel": {"0"}})
	if res.StatusCode != http.StatusSeeOther || len(s.written) != 1 {
		t.Fatalf("code %d, %d written", res.StatusCode, len(s.written))
	}
	a := s.written[0]
	paris, _ := time.LoadLocation("Europe/Paris")
	if !a.Active || a.Hours || a.Outside != mail.OutsideSame || a.OutsideMessage != "" || a.Calendar || a.Busy || !a.Remind || a.Message != "En congé\r\nà bientôt" {
		t.Errorf("written = %+v: nothing for the outside, the calendar or the reminder", a)
	}
	if !a.From.Equal(time.Date(2026, 12, 24, 0, 0, 0, 0, paris)) || !a.To.Equal(time.Date(2026, 12, 31, 0, 0, 0, 0, paris)) {
		t.Errorf("days = %v → %v", a.From, a.To)
	}
}

func TestAbsenceDaysAreTheFirstInstantEvenWhereMidnightIsSkipped(t *testing.T) {
	s, h := newPlainAbsence(t, "America/Santiago")
	res, _ := sendForm(t, h, "/ng/reglages/absence", url.Values{"active": {"on"}, "message": {"x"}, "du": {"2027-09-05"}, "au": {"2027-09-05"}, "heures-offertes": {"1"}, "journee": {"1"}})
	if res.StatusCode != http.StatusSeeOther || len(s.written) != 1 {
		t.Fatalf("code %d", res.StatusCode)
	}
	if want := time.Date(2027, 9, 5, 4, 0, 0, 0, time.UTC); !s.written[0].From.Equal(want) {
		t.Errorf("first day = %v, want %v: not the day before", s.written[0].From, want)
	}
	_, body := get(t, h, "/ng/reglages/absence", nil)
	if !strings.Contains(body, `name="du" value="2027-09-05"`) || !strings.Contains(body, `name="au" value="2027-09-05"`) {
		t.Errorf("the days read back are the ones typed:\n%s", regexp.MustCompile(`<div class="dates">.*?</div>`).FindString(body))
	}
}

func TestPlainAbsenceMessageOver64KiBIsRefusedInOctets(t *testing.T) {
	s, h := newPlainAbsence(t, "Europe/Paris")
	res, body := sendForm(t, h, "/ng/reglages/absence", url.Values{"active": {"on"}, "message": {strings.Repeat("é", 33000)}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "64 Kio") || len(s.written) != 0 {
		t.Errorf("code %d, %d written", res.StatusCode, len(s.written))
	}
	res, _ = sendForm(t, h, "/ng/reglages/absence", url.Values{"active": {"on"}, "message": {strings.Repeat("é", 30000)}})
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("60 000 octets pass: %d", res.StatusCode)
	}
}

func TestReminderOfAPlainAbsenceHasNoWayToTurnItOffForGood(t *testing.T) {
	_, h := newPlainAbsence(t, "Europe/Paris")
	_, body := get(t, h, "/ng/d/2", map[string]string{"Cookie": cookieAbsence + "=simple"})
	if !strings.Contains(body, `value="couper"`) || strings.Contains(body, `value="plus"`) {
		t.Errorf("the banner offers to turn the reply off, and not to stop reminding:\n%.200s", body)
	}
	_, body = get(t, h, "/ng/d/2", map[string]string{"Cookie": cookieAbsence + "=rappel"})
	if !strings.Contains(body, `value="plus"`) {
		t.Error("another source keeps its « do not remind me again »")
	}
}

// sieveStore is a source whose sorting rules are a Sieve script, as the core's: the demo for the rest, its folders named as a script names them.
type sieveStore struct {
	*demo.Store
	status mail.RuleStatus
}

func newSieveStore(t *testing.T) (*sieveStore, http.Handler) {
	t.Helper()
	s := &sieveStore{Store: demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))}
	srv, err := New(s, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s, srv.Handler()
}

func (s *sieveStore) SieveRules() bool                                    { return true }
func (s *sieveStore) RuleStatus(context.Context) (mail.RuleStatus, error) { return s.status, nil }
func (s *sieveStore) Folders(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.Folders(ctx)
	for i := range l {
		if l[i].Path != "" && !l[i].IsTag && !l[i].Trash && l[i].Icon != "trash" && l[i].Icon != "junk" {
			l[i].RulePath = strings.TrimPrefix(l[i].Path, "/")
		}
	}
	return l, err
}

func TestTheRulesPageOfAScriptOffersWhatAScriptSays(t *testing.T) {
	s, h := newSieveStore(t)
	_ = s.Store.SaveRule(t.Context(), mail.Incoming, "", mail.Rule{Name: "Perdu", Active: true, All: true, Folder: "Disparu/Dossier",
		Conditions: []mail.Condition{{Field: mail.FieldFrom, Comparison: mail.CompContains, Value: "x"}}})
	_, body := get(t, h, "/ng/reglages/filtres", nil)
	if strings.Contains(body, "sens=envoi") || strings.Contains(body, "/reglages/regles/appliquer") {
		t.Error("a script has no rules for sent mail and applies nothing to what is there")
	}
	if !strings.Contains(body, "courrier indésirable ne sont pas filtrés") || !strings.Contains(body, "en créera un nouveau") {
		t.Errorf("the page says the junk folder is not filtered, and that a folder that is not one is made again:\n%.800s", body)
	}
	s.status = mail.RuleStatus{Error: "line 3: no such folder"}
	if _, body = get(t, h, "/ng/reglages/filtres", nil); !strings.Contains(body, "line 3: no such folder") || !strings.Contains(body, "aucun de ces filtres") {
		t.Error("the error of the script is said")
	}
	_, form := get(t, h, "/ng/reglages/regles/modifier", nil)
	for _, gone := range []string{`name="rediriger"`, `name="prioritaire"`, `value="date"`, `value="carnet"`, `value="invitation"`, `value="pj"`, `value="cci"`} {
		if strings.Contains(form, gone) {
			t.Errorf("the form of a script has no %s", gone)
		}
	}
	for _, want := range []string{`value="de"`, `value="objet"`, `value="corps"`, `value="taille"`, `value="echange"`, `value="accuse"`} {
		if !strings.Contains(form, want) {
			t.Errorf("the form lacks the field %s", want)
		}
	}
}

func TestTheRulesOfAScriptRefuseWhatItCannotSay(t *testing.T) {
	_, h := newSieveStore(t)
	base := func() url.Values {
		return url.Values{"nom": {"R"}, "mode": {"toutes"}, "active": {"on"}, "champ": {"de"}, "comparaison": {"contient"}, "entete": {""}, "valeur": {"x"}, "sujet": {"de"}, "partie": {""}, "casse": {""}, "suivi": {"on"}}
	}
	for name, mod := range map[string]func(url.Values){
		"redirection": func(f url.Values) { f.Set("rediriger", "a@exemple.fr") },
		"priority":    func(f url.Values) { f.Set("prioritaire", "on") },
		"date": func(f url.Values) {
			f.Set("champ", "date")
			f.Set("comparaison", "avant")
			f.Set("valeur", "2026-01-01")
		},
		"importance": func(f url.Values) {
			f.Set("champ", "echange")
			f.Set("comparaison", "haute")
		},
	} {
		f := base()
		mod(f)
		res, body := sendForm(t, h, "/ng/reglages/regles", f)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Ce serveur n") {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	f := base()
	f.Set("champ", "echange")
	f.Set("comparaison", "liste")
	if res, _ := sendForm(t, h, "/ng/reglages/regles", f); res.StatusCode != http.StatusSeeOther {
		t.Errorf("a list's message is said by a script: %d", res.StatusCode)
	}
}

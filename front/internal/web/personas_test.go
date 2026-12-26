// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func personaValues(name, address string) url.Values {
	return url.Values{"nom": {name}, "affichage": {"Accueil"}, "adresse": {address}, "auto": {"on"}}
}

func TestSavePersona(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/reglages/personas", personaValues("Accueil", "accueil@exemple.fr"))
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	l, _ := account.Personas(t.Context())
	i := slices.IndexFunc(l, func(p mail.Persona) bool { return p.Name == "Accueil" })
	if i < 0 || !l[i].AutoReply || !slices.Equal(l[i].AutoAddresses, []string{"accueil@exemple.fr"}) {
		t.Fatalf("an empty rule answers on the sending address: %+v", l)
	}
	f := personaValues("Accueil 2", "accueil@exemple.fr")
	f.Set("id", l[i].ID)
	f.Set("autoadresses", "a@exemple.fr, b@exemple.fr\nc@exemple.fr")
	f.Set("repondrea", "reponses@exemple.fr")
	f.Set("repondreanom", "Réponses")
	f.Set("signature", "sig-principale")
	f.Del("auto")
	sendForm(t, h, "/ng/reglages/personas", f)
	l, _ = account.Personas(t.Context())
	p := l[slices.IndexFunc(l, func(p mail.Persona) bool { return p.ID == f.Get("id") })]
	if p.Name != "Accueil 2" || p.AutoReply || len(p.AutoAddresses) != 3 || p.ReplyToAddress != "reponses@exemple.fr" || p.SignatureID != "sig-principale" {
		t.Errorf("%+v", p)
	}
}

// The server would not refuse these: it would send from the account's address without a word.
func TestPersonaRefusals(t *testing.T) {
	account, h := serverAccount(t)
	before, _ := account.Personas(t.Context())
	for name, c := range map[string]struct {
		f    url.Values
		want string
	}{
		"not allowed":  {personaValues("X", "ailleurs@exemple.fr"), "pas autorisée"},
		"no name":      {personaValues(" ", "accueil@exemple.fr"), "Donnez un nom"},
		"taken":        {personaValues("remplacement", "accueil@exemple.fr"), "porte déjà"},
		"reserved":     {personaValues("default", "accueil@exemple.fr"), "porte déjà"},
		"bad address":  {personaValues("X", "pas une adresse"), "pas valide"},
		"bad reply-to": {func() url.Values { f := personaValues("X", "accueil@exemple.fr"); f.Set("repondrea", "x"); return f }(), "réponse n’est pas valide"},
		"bad rule": {func() url.Values {
			f := personaValues("X", "accueil@exemple.fr")
			f.Set("autoadresses", "x@")
			return f
		}(), "réception invalide"},
	} {
		res, body := sendForm(t, h, "/ng/reglages/personas", c.f)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.want) {
			t.Errorf("%s : %d", name, res.StatusCode)
		}
		if !strings.Contains(body, `name="nom"`) {
			t.Errorf("%s : the form must come back", name)
		}
	}
	if after, _ := account.Personas(t.Context()); len(after) != len(before) {
		t.Error("nothing must be saved")
	}
}

// An address the server no longer allows must not block a change of signature, and must show.
func TestRefusedAddressShowsAndStaysEditable(t *testing.T) {
	account, h := serverAccount(t)
	l, _ := account.Personas(t.Context())
	p := l[1]
	p.FromAddress = "ancienne@exemple.fr"
	account.SavePersona(t.Context(), p)
	if _, body := get(t, h, "/ng/reglages/personas", nil); !strings.Contains(body, "n’autorise pas cette adresse") {
		t.Error("the persona must say it")
	}
	_, body := get(t, h, "/ng/reglages/personas/modifier?id="+p.ID, nil)
	if !strings.Contains(body, "ancienne@exemple.fr (non autorisée)") {
		t.Error("the form must keep and name the address")
	}
	f := personaValues(p.Name, "ancienne@exemple.fr")
	f.Set("id", p.ID)
	if res, _ := sendForm(t, h, "/ng/reglages/personas", f); res.StatusCode != http.StatusSeeOther {
		t.Errorf("code %d", res.StatusCode)
	}
}

func TestDefaultPersonaKeepsItsName(t *testing.T) {
	account, h := serverAccount(t)
	l, _ := account.Personas(t.Context())
	own := l[0]
	f := personaValues("Autre nom", own.FromAddress)
	f.Set("id", own.ID)
	sendForm(t, h, "/ng/reglages/personas", f)
	if l, _ = account.Personas(t.Context()); l[0].Name != own.Name {
		t.Errorf("%q", l[0].Name)
	}
	res, _ := sendForm(t, h, "/ng/reglages/personas/supprimer", url.Values{"id": {own.ID}})
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("code %d", res.StatusCode)
	}
	sendForm(t, h, "/ng/reglages/personas/supprimer", url.Values{"id": {l[1].ID}})
	if l, _ = account.Personas(t.Context()); len(l) != 1 {
		t.Errorf("%+v", l)
	}
}

func TestSignatures(t *testing.T) {
	account, h := serverAccount(t)
	f := url.Values{"nom": {"Nouvelle"}, "html": {`<p onclick="x()"><b>Moi</b><script>alert(1)</script></p><img src="https://exemple.fr/logo.png">`}}
	if res, _ := sendForm(t, h, "/ng/reglages/signatures", f); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	l, _ := account.Signatures(t.Context())
	s := l[slices.IndexFunc(l, func(s mail.Signature) bool { return s.Name == "Nouvelle" })]
	if strings.Contains(s.HTML, "script") || strings.Contains(s.HTML, "onclick") || !strings.Contains(s.HTML, "<b>Moi</b>") || !strings.Contains(s.HTML, "logo.png") {
		t.Errorf("%q", s.HTML)
	}
	if _, body := get(t, h, "/ng/reglages/signatures/modifier?id="+s.ID, nil); !strings.Contains(body, "<b>Moi</b>") || !strings.Contains(body, `contenteditable="true"`) {
		t.Error("the editor must show the formatted text")
	}
	res, body := sendForm(t, h, "/ng/reglages/signatures", url.Values{"nom": {"PRINCIPALE"}, "html": {"x"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "porte déjà") {
		t.Errorf("name taken: %d", res.StatusCode)
	}
}

func TestDeletedSignatureLeavesNoDanglingPersona(t *testing.T) {
	account, h := serverAccount(t)
	sendForm(t, h, "/ng/reglages/signatures/supprimer", url.Values{"id": {"sig-remplacement"}})
	l, _ := account.Personas(t.Context())
	for _, p := range l {
		if p.SignatureID == "sig-remplacement" || p.ReplySignatureID == "sig-remplacement" {
			t.Errorf("%+v", p)
		}
	}
	if s, _ := account.Signatures(t.Context()); len(s) != 1 {
		t.Errorf("%+v", s)
	}
}

func TestComposerOffersPersonas(t *testing.T) {
	account, h := serverAccount(t)
	in := map[string]string{"HX-Request": "true"}
	_, body := get(t, h, "/ng/nouveau", in)
	for _, want := range []string{"Remplacement · Service de remplacement", `data-signature="sig-remplacement"`,
		`<template data-signature="sig-remplacement" data-texte="-- `, `<div class="signature">`} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	if !strings.Contains(body, `selected>Camille`) {
		t.Error("the first persona is the default choice")
	}
	reply := &sentToPersona{Store: account}
	h = testServer(t, reply, "").Handler()
	_, body = get(t, h, "/ng/nouveau?type=r&m=99", in)
	if !strings.Contains(body, `selected>Remplacement ·`) || !strings.Contains(body, `<div class="signature"><p>Service de remplacement`) {
		t.Errorf("a reply must leave from the address the mail was sent to, with its signature: %.900s", body)
	}
}

type sentToPersona struct {
	*demo.Store
	sent *mail.Compose
}

func (s *sentToPersona) Message(context.Context, string) (*mail.Message, error) {
	return &mail.Message{ID: "99", Email: "julien.roux@exemple.fr", ReplyTo: mail.Address{Email: "julien.roux@exemple.fr"},
		ListTo: []mail.Address{{Email: "remplacement@exemple.fr"}}, Paragraphs: []string{"Bonjour"}}, nil
}

func (s *sentToPersona) Send(_ context.Context, r *mail.Compose) error {
	s.sent = r
	return nil
}

// What the form says of a persona is not what goes out: only its ID counts.
func TestSendUsesTheStoredPersona(t *testing.T) {
	account, _ := serverAccount(t)
	capture := &sentToPersona{Store: account}
	h := testServer(t, capture, "").Handler()
	l, _ := account.Personas(t.Context())
	p := l[1]
	p.ReplyToAddress, p.ReplyToName = "reponses@exemple.fr", "Réponses"
	account.SavePersona(t.Context(), p)
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Essai"},
		"corps": {"<p>x</p>"}, "de": {"pirate@exemple.fr|Pirate||" + p.ID}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	sent := capture.sent
	if sent == nil || sent.From == nil || sent.From.Email != p.FromAddress || sent.From.Persona == nil || sent.From.Persona.ReplyToAddress != "reponses@exemple.fr" {
		t.Errorf("%+v", sent.From)
	}
}

func TestQuotedTextCannotPassForTheSignature(t *testing.T) {
	got := lecture.PolicyCompose.Sanitize(`<div class="signature">quoted</div>`)
	if strings.Contains(got, "class") {
		t.Errorf("%s", got)
	}
	if got := lecture.PolicyDraft.Sanitize(`<div class="signature">mine</div>`); !strings.Contains(got, `class="signature"`) {
		t.Errorf("a reopened draft keeps its mark: %s", got)
	}
}

// Classic's order: an address decides first, then the folder, and the nearest folder wins.
func TestFolderRuleOrder(t *testing.T) {
	near := mail.Persona{ID: "near", FromAddress: "near@exemple.fr", FolderRule: true, FolderIDs: []string{"31"}}
	far := mail.Persona{ID: "far", FromAddress: "far@exemple.fr", FolderRule: true, FolderIDs: []string{"2"}}
	byAddress := mail.Persona{ID: "address", FromAddress: "a@exemple.fr", AutoReply: true, AutoAddresses: []string{"a@exemple.fr"}}
	off := mail.Persona{ID: "off", FromAddress: "off@exemple.fr", FolderIDs: []string{"40"}}
	senders := []mail.Sender{{Email: "moi@exemple.fr"}, {Email: "far@exemple.fr", Persona: &far}, {Email: "near@exemple.fr", Persona: &near},
		{Email: "a@exemple.fr", Persona: &byAddress}, {Email: "off@exemple.fr", Persona: &off}}
	to := func(a string) []mail.Address { return []mail.Address{{Email: a}} }
	for _, c := range []struct {
		name    string
		m       mail.Message
		folders []string
		want    string
	}{
		{"nearest folder", mail.Message{}, []string{"31", "30", "2"}, "near"},
		{"parent folder", mail.Message{}, []string{"30", "2"}, "far"},
		{"no rule here", mail.Message{}, []string{"30"}, ""},
		{"rule switched off", mail.Message{}, []string{"40"}, ""},
		{"an address rule goes first", mail.Message{ListTo: to("a@exemple.fr")}, []string{"31"}, "address"},
		{"the folder beats a plain address of the account", mail.Message{ListTo: to("off@exemple.fr")}, []string{"31"}, "near"},
	} {
		got := ""
		if e := senderFor(&c.m, senders, c.folders); e != nil {
			got = e.Persona.ID
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// inFolder is a mail in a sub-folder, sent to no address of a persona.
type inFolder struct {
	*sentToPersona
}

func (s *inFolder) Message(context.Context, string) (*mail.Message, error) {
	return &mail.Message{ID: "99", FolderID: "31", Email: "julien.roux@exemple.fr", ReplyTo: mail.Address{Email: "julien.roux@exemple.fr"},
		ListTo: []mail.Address{{Email: "camille@exemple.fr"}}, Paragraphs: []string{"Bonjour"}}, nil
}

func (s *inFolder) Folders(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.sentToPersona.Folders(ctx)
	return append(l, mail.Folder{ID: "30", Name: "Clients", Path: "/Inbox/Clients"}, mail.Folder{ID: "31", Name: "Acme", Path: "/Inbox/Clients/Acme", Depth: 1}), err
}

func TestComposerFollowsTheFolder(t *testing.T) {
	account, _ := serverAccount(t)
	l, _ := account.Personas(t.Context())
	p := l[1]
	p.FolderRule, p.FolderIDs = true, []string{"30"}
	if err := account.SavePersona(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	h := testServer(t, &inFolder{&sentToPersona{Store: account}}, "").Handler()
	in := map[string]string{"HX-Request": "true"}
	chosen := `selected>Remplacement ·`
	if _, body := get(t, h, "/ng/nouveau?type=r&m=99", in); !strings.Contains(body, chosen) || !strings.Contains(body, `<div class="signature"><p>Service de remplacement`) {
		t.Errorf("a reply from below the folder: %.900s", body)
	}
	if _, body := get(t, h, "/ng/nouveau?d=31", in); !strings.Contains(body, chosen) {
		t.Errorf("a new message written from below the folder: %.900s", body)
	}
	for _, path := range []string{"/ng/nouveau?d=2", "/ng/nouveau", "/ng/nouveau?d=recherche"} {
		if _, body := get(t, h, path, in); strings.Contains(body, chosen) {
			t.Errorf("%s: the rule does not hold here", path)
		}
	}
	if _, body := get(t, h, "/ng/d/2", nil); !strings.Contains(body, `href="/ng/nouveau?d=2"`) {
		t.Error("the composer must know which folder it opens from")
	}
}

func TestPersonaFolderForm(t *testing.T) {
	account, h := serverAccount(t)
	l, _ := account.Personas(t.Context())
	id := l[1].ID
	values := func(folders ...string) url.Values {
		v := personaValues("Remplacement", "remplacement@exemple.fr")
		v.Set("id", id)
		v.Set("regledossier", "on")
		v["dossier"] = folders
		return v
	}
	stored := func() mail.Persona {
		l, _ := account.Personas(t.Context())
		return l[slices.IndexFunc(l, func(p mail.Persona) bool { return p.ID == id })]
	}
	if res, body := sendForm(t, h, "/ng/reglages/personas", values()); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "au moins un dossier") {
		t.Errorf("a rule without a folder: %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/personas", values("2", "pas-un-dossier")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	if p := stored(); !p.FolderRule || !slices.Equal(p.FolderIDs, []string{"2"}) {
		t.Errorf("%+v", p)
	}
	_, body := get(t, h, "/ng/reglages/personas", nil)
	if !strings.Contains(body, "Choisi pour les messages de Boîte de réception") {
		t.Error("the list must say which folder")
	}
	_, body = get(t, h, "/ng/reglages/personas/modifier?id="+url.QueryEscape(id), nil)
	if !strings.Contains(body, `name="dossier" value="2" checked`) || !strings.Contains(body, `name="regledossier" checked`) {
		t.Error("the form must show the rule")
	}

	// A folder named in Classic that the form does not offer survives a save.
	p := stored()
	p.FolderIDs = []string{"proprio:7", "2"}
	account.SavePersona(t.Context(), p)
	sendForm(t, h, "/ng/reglages/personas", values("archive"))
	if got := stored().FolderIDs; !slices.Equal(got, []string{"proprio:7", "archive"}) {
		t.Errorf("%v", got)
	}
	v := values()
	v.Del("regledossier")
	if res, _ := sendForm(t, h, "/ng/reglages/personas", v); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	if stored().FolderRule {
		t.Error("the rule stays switched off")
	}
}

// A quick reply used to carry the persona's signature and leave from the account's address.
func TestQuickReplyLeavesFromThePersona(t *testing.T) {
	account, _ := serverAccount(t)
	capture := &sentToPersona{Store: account}
	h := testServer(t, capture, "").Handler()
	form := url.Values{"m": {"99"}, "type": {"r"}, "texte": {"Bien reçu."}}
	if res, _ := sendForm(t, h, "/ng/redaction/rapide", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	sent := capture.sent
	if sent == nil || sent.From == nil || sent.From.Email != "remplacement@exemple.fr" || sent.From.Persona == nil || sent.From.Persona.Name != "Remplacement" {
		t.Fatalf("%+v", sent)
	}
	if !strings.Contains(sent.HTML, "Service de remplacement") {
		t.Errorf("%s", sent.HTML)
	}
}

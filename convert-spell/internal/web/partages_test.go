// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func shareReceived(t *testing.T, s *demo.Store, path string) mail.ShareReceived {
	t.Helper()
	l, err := s.SharesReceived(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(p mail.ShareReceived) bool { return p.Path == path })
	if i < 0 {
		t.Fatalf("partage %q absent", path)
	}
	return l[i]
}

func TestShareFolder(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/partage/257", nil)
	if !strings.Contains(body, "Personne d’autre n’y a accès") {
		t.Fatalf("dialogue : %.300q", body)
	}
	_, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {"julien.roux@exemple.fr"}, "droits": {"rwidx"}})
	if !strings.Contains(body, "Accès donné à julien.roux@exemple.fr") || !strings.Contains(body, "Lecture et écriture") || !strings.Contains(body, "Retirer l’accès de julien.roux@exemple.fr") {
		t.Fatalf("après partage : %.500q", body)
	}
	// Sharing again changes the rights without doubling the row.
	_, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {"julien.roux@exemple.fr"}, "droits": {"r"}})
	if n := strings.Count(body, `class="acces-nom"`); n != 1 {
		t.Errorf("%d lignes d'accès", n)
	}
	l, _ := s.Access(t.Context(), "257")
	if len(l) != 1 || l[0].Rights != "r" {
		t.Errorf("accès : %+v", l)
	}
	_, body = sendScript(t, h, "/ng/partage/257/retirer", "/ng/d/2", url.Values{"zid": {l[0].ID}})
	if !strings.Contains(body, "Personne d’autre n’y a accès") {
		t.Errorf("après retrait : %.300q", body)
	}
}

func TestShareRefused(t *testing.T) {
	_, h := serverAccount(t)
	for _, c := range []struct{ address, rights, pattern string }{
		{"pas une adresse", "r", "pas valide"},
		{"camille.bernard@exemple.fr", "r", "propre compte"},
		{"julien.roux@exemple.fr", "x", "Choisissez"},
		{"inconnu@ailleurs.test", "r", "n’a pas de compte"},
	} {
		_, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", url.Values{"adresse": {c.address}, "droits": {c.rights}})
		if !strings.Contains(body, c.pattern) || !strings.Contains(body, `value="`+c.address+`"`) {
			t.Errorf("%s : motif ou saisie absents : %.300q", c.address, body)
		}
	}
	for _, id := range []string{"3", "4", "6", "flag", "t-rh"} {
		if res, _ := get(t, h, "/ng/partage/"+id, map[string]string{"HX-Request": "true"}); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%s ne se partage pas : code %d", id, res.StatusCode)
		}
	}
}

func TestSharesReceivedAndMounted(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/reglages/partages", nil)
	for _, expected := range []string{"Boîte de réception", "Toute la boîte", "Claire Martin", "Ajouter à ma liste"} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent des réglages", expected)
		}
	}
	res, _ := sendForm(t, h, "/ng/reglages/monter", url.Values{"zid": {"zid-claire"}, "rid": {"2"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	if !shareReceived(t, s, "/Inbox").Mounted {
		t.Error("le partage doit être marqué comme ajouté")
	}
	if res, _ = sendForm(t, h, "/ng/reglages/monter", url.Values{"zid": {"inconnu"}, "rid": {"2"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("un partage inventé par le navigateur : code %d", res.StatusCode)
	}
	if res, _ = sendForm(t, h, "/ng/reglages/monter", url.Values{"zid": {"zid-claire"}, "rid": {"2"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("second ajout : code %d", res.StatusCode)
	}

	// It appears in its own section, with its subfolder, and can be read.
	folders, _ := s.Folders(t.Context())
	var link, sub mail.Folder
	for _, d := range folders {
		if d.Link {
			link = d
		} else if d.Share {
			sub = d
		}
	}
	if link.ID == "" || sub.ID != "zid-claire:258" || sub.Depth != 1 {
		t.Fatalf("lien %+v, sous-dossier %+v", link, sub)
	}
	_, body = get(t, h, "/ng/d/"+link.ID, nil)
	if !strings.Contains(body, "Partagés avec moi") || !strings.Contains(body, "Remplacement de Claire Martin") {
		t.Fatalf("partage monté : %.300q", body)
	}

	// Read-only: it can be read, without being able to mark, and without error.
	res, body = get(t, h, "/ng/d/"+link.ID+"/m/zid-claire:901", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Peux-tu regarder ce dossier") {
		t.Fatalf("lecture d'un partage en lecture seule : code %d", res.StatusCode)
	}
	if res, body = sendScript(t, h, "/ng/d/"+link.ID+"/m/zid-claire:901/action", "/ng/d/"+link.ID, url.Values{"op": {"trash"}}); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "pas ce droit") {
		t.Errorf("action refusée : code %d, %q", res.StatusCode, body)
	}

	// It is not a destination, for lack of write permission.
	if _, body = get(t, h, "/ng/palette?mode=deplacer&dossier=2&conv=1", nil); strings.Contains(body, link.Name) {
		t.Error("un partage en lecture seule n'est pas une destination")
	}

	// Removing it makes it offerable again, and deleting it remains forbidden.
	if _, body = get(t, h, "/ng/palette?mode=dossier&dossier="+link.ID, nil); !strings.Contains(body, "Retirer de ma liste") || strings.Contains(body, "Renommer") {
		t.Errorf("actions d'un partage : %.300q", body)
	}
	if res, _ = sendScript(t, h, "/ng/dossiers/"+link.ID+"/action", "/ng/d/2", url.Values{"op": {"trash"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("mettre un partage à la corbeille : code %d", res.StatusCode)
	}
	if res, _ = sendScript(t, h, "/ng/dossiers/"+link.ID+"/renommer", "/ng/d/2", url.Values{"nom": {"X"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("renommer un partage : code %d", res.StatusCode)
	}
	if res, _ = sendScript(t, h, "/ng/dossiers/"+link.ID+"/action", "/ng/d/"+link.ID, url.Values{"op": {"retirer"}}); res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/" {
		t.Fatalf("retirer : code %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	if shareReceived(t, s, "/Inbox").Mounted {
		t.Error("retiré, le partage redevient proposable")
	}
}

func TestShareInWrite(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.Mount(t.Context(), shareReceived(t, s, "/")); err != nil {
		t.Fatal(err)
	}
	folders, _ := s.Folders(t.Context())
	i := slices.IndexFunc(folders, func(d mail.Folder) bool { return d.Link })
	link := folders[i]
	res, _ := sendScript(t, h, "/ng/d/"+link.ID+"/m/zid-accueil:901/action", "/ng/d/"+link.ID, url.Values{"op": {"flag"}})
	if res.StatusCode != http.StatusOK {
		t.Errorf("action permise : code %d", res.StatusCode)
	}
	if _, body := get(t, h, "/ng/palette?mode=deplacer&dossier=2&conv=1", nil); !strings.Contains(body, link.Name) {
		t.Error("un partage en écriture est une destination")
	}
}

func TestChooseSender(t *testing.T) {
	account, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
	for _, expected := range []string{`name="de"`, "Service de remplacement", "(de ma part)"} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent du panneau", expected)
		}
	}
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Essai"},
		"corps": {"<p>x</p>"}, "de": {"remplacement@exemple.fr|Service de remplacement||"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	l, _ := account.List(t.Context(), "5", "", 0, 50)
	if len(l) == 0 {
		t.Fatal("rien dans Envoyés")
	}
	f, err := account.Thread(t.Context(), l[0].ID, "5")
	if err != nil {
		t.Fatal(err)
	}
	if m := f.Messages[len(f.Messages)-1]; m.Email != "remplacement@exemple.fr" {
		t.Errorf("expéditeur : %q", m.Email)
	}
}

func TestReadSender(t *testing.T) {
	if e := readSender("", "moi@x.test"); e != nil {
		t.Errorf("aucun choix : %+v", e)
	}
	if e := readSender("MOI@x.test|Moi|", "moi@x.test"); e != nil {
		t.Errorf("le compte lui-même : %+v", e)
	}
	if e := readSender("rh@x.test|RH|d|", "moi@x.test"); e == nil || !e.Delegate || e.Email != "rh@x.test" {
		t.Errorf("délégué : %+v", e)
	}
	if e := readSender("moi@x.test|Moi||p1", "moi@x.test"); e == nil || e.Persona == nil || e.Persona.ID != "p1" {
		t.Errorf("un persona compte, même sur l'adresse du compte : %+v", e)
	}
}

// A remote identifier contains « : ». Written alone in an address, html/template would take it for
// a scheme and replace it with #ZgotmplZ.
func TestLinksToSubFolderShare(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.Mount(t.Context(), shareReceived(t, s, "/")); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/d/2", nil)
	if strings.Contains(body, "ZgotmplZ") || !strings.Contains(body, `href="/ng/d/zid-accueil:258"`) {
		t.Fatalf("lien du sous-dossier : %.200q", body)
	}
	res, body := get(t, h, "/ng/d/zid-accueil:258", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Archive du projet") || strings.Contains(body, "ZgotmplZ") {
		t.Fatalf("code %d : %.200q", res.StatusCode, body)
	}
	res, body = get(t, h, "/ng/d/zid-accueil:258/m/zid-accueil:902", nil)
	if res.StatusCode != http.StatusOK || strings.Contains(body, "ZgotmplZ") || !strings.Contains(body, "Le classement est à jour") {
		t.Errorf("message d'un sous-dossier : code %d", res.StatusCode)
	}
}

func TestFolderMissing(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := get(t, h, "/ng/d/123456", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("dossier inconnu : code %d", res.StatusCode)
	}
}

func TestArchiveFromShare(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.Mount(t.Context(), shareReceived(t, s, "/")); err != nil {
		t.Fatal(err)
	}
	folders, _ := s.Folders(t.Context())
	link := folders[slices.IndexFunc(folders, func(d mail.Folder) bool { return d.Link })]
	res, body := sendScript(t, h, "/ng/d/"+link.ID+"/m/zid-accueil:901/action", "/ng/d/"+link.ID, url.Values{"op": {"archive"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "partagé") {
		t.Errorf("code %d, %q", res.StatusCode, body)
	}
}

// An address serves a whole page or a fragment: the cache must know it.
func TestNoFragmentOnBack(t *testing.T) {
	res, _ := get(t, server(t), "/ng/d/2", nil)
	if !strings.Contains(res.Header.Get("Vary"), "HX-Request") || res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("%v", res.Header)
	}
}

func TestFromReuse(t *testing.T) {
	account, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/redaction/brouillon", url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Sous Direction"},
		"corps": {"<p>x</p>"}, "de": {"direction@exemple.fr|Direction|d"}})
	if res.StatusCode >= 400 {
		t.Fatalf("brouillon : code %d", res.StatusCode)
	}
	l, _ := account.List(t.Context(), "6", "", 0, 50)
	if len(l) == 0 {
		t.Fatal("pas de brouillon")
	}
	f, err := account.Thread(t.Context(), l[0].ID, "6")
	if err != nil {
		t.Fatal(err)
	}
	id := f.Messages[len(f.Messages)-1].ID
	_, body := get(t, h, "/ng/nouveau?m="+id+"&type=brouillon", map[string]string{"HX-Request": "true"})
	if !regexp.MustCompile(`value="direction@exemple\.fr\|Direction\|d\|"[^>]* selected`).MatchString(body) {
		t.Errorf("le brouillon garde son expéditeur : %.300q", body)
	}
}

func TestSenderFor(t *testing.T) {
	support := &mail.Persona{ID: "p1", AutoReply: true, AutoAddresses: []string{"aide@x.test", "support@x.test"}}
	accounting := &mail.Persona{ID: "p2", AutoReply: true, AutoAddresses: []string{"compta@x.test"}}
	off := &mail.Persona{ID: "p3", AutoAddresses: []string{"vieux@x.test"}}
	l := []mail.Sender{{Email: "moi@x.test", Persona: &mail.Persona{ID: "p0", Default: true}}, {Email: "support@x.test", Persona: support},
		{Email: "compta@x.test", Persona: accounting}, {Email: "vieux@x.test", Persona: off}, {Email: "rh@x.test", Delegate: true}}
	a := func(s ...string) []mail.Address {
		out := make([]mail.Address, len(s))
		for i, e := range s {
			out[i].Email = e
		}
		return out
	}
	for name, c := range map[string]struct {
		m    mail.Message
		want string
	}{
		"no relation":                   {mail.Message{Email: "a@x.test", ListTo: a("b@x.test")}, ""},
		"plain To":                      {mail.Message{Email: "a@x.test", ListTo: a("AIDE@x.test")}, "support@x.test"},
		"Cc":                            {mail.Message{Email: "a@x.test", ListTo: a("b@x.test"), ListCc: a("compta@x.test")}, "compta@x.test"},
		"To before Cc":                  {mail.Message{Email: "a@x.test", ListTo: a("compta@x.test"), ListCc: a("support@x.test")}, "compta@x.test"},
		"a rule before a bare address":  {mail.Message{Email: "a@x.test", ListTo: a("moi@x.test", "support@x.test")}, "support@x.test"},
		"a rule off, the address stays": {mail.Message{Email: "a@x.test", ListTo: a("vieux@x.test")}, "vieux@x.test"},
		"delegated address":             {mail.Message{Email: "a@x.test", ListTo: a("rh@x.test")}, "rh@x.test"},
		"a message of ours":             {mail.Message{Email: "compta@x.test", ListTo: a("support@x.test")}, "compta@x.test"},
		"a draft keeps its persona":     {mail.Message{Email: "moi@x.test", PersonaID: "p1", ListTo: a("compta@x.test")}, "support@x.test"},
	} {
		got := ""
		if e := senderFor(&c.m, l, nil); e != nil {
			got = e.Email
		}
		if got != c.want {
			t.Errorf("%s : %q", name, got)
		}
	}
}

// An address outside the server opens only after confirmation, for that very address.
func TestShareExternal(t *testing.T) {
	s, h := serverAccount(t)
	form := url.Values{"adresse": {"amie@ailleurs.test"}, "droits": {"rwidx"}}
	_, body := sendScript(t, h, "/ng/partage/257", "/ng/d/2", form)
	if !strings.Contains(body, "Partager à l’extérieur") || !strings.Contains(body, `name="externe" value="amie@ailleurs.test"`) {
		t.Fatalf("%.500s", body)
	}
	if l, _ := s.Access(t.Context(), "257"); len(l) != 0 {
		t.Fatalf("rien ne s'ouvre avant confirmation : %+v", l)
	}
	// A confirmation for another address is worth nothing.
	f := url.Values{"adresse": {"autre@ailleurs.test"}, "droits": {"r"}, "externe": {"amie@ailleurs.test"}}
	if _, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", f); !strings.Contains(body, "Partager à l’extérieur") {
		t.Errorf("%.400s", body)
	}
	if l, _ := s.Access(t.Context(), "257"); len(l) != 0 {
		t.Fatalf("%+v", l)
	}
	f = url.Values{"adresse": {"amie@ailleurs.test"}, "droits": {"r"}, "externe": {"amie@ailleurs.test"}}
	if _, body = sendScript(t, h, "/ng/partage/257", "/ng/d/2", f); !strings.Contains(body, "Invitation envoyée") || !strings.Contains(body, "Extérieur") {
		t.Errorf("%.500s", body)
	}
	l, _ := s.Access(t.Context(), "257")
	if len(l) != 1 || !l[0].External || l[0].Rights != mail.ReadRight {
		t.Fatalf("%+v", l)
	}
	if _, body = sendScript(t, h, "/ng/partage/257/retirer", "/ng/d/2", url.Values{"zid": {l[0].ID}}); !strings.Contains(body, "Accès retiré") {
		t.Errorf("%.300s", body)
	}
}

func TestShareAnnouncementByMail(t *testing.T) {
	s, h := serverAccount(t)
	link := "/ng/d/2/m/12/msg/12/partage"
	_, body := get(t, h, "/ng/d/2/m/12", nil)
	for _, expected := range []string{"Direction vous partage « Agenda »", "Lecture et écriture", "Ajouter à ma liste", `hx-post="` + link + `"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent du mail", expected)
		}
	}

	r := httptest.NewRequest(http.MethodPost, link, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || shareReceived(t, s, "/Calendar").Mounted {
		t.Fatalf("sans jeton CSRF : code %d", w.Code)
	}

	res, body := sendForm(t, h, link, url.Values{"zid": {"zid-claire"}, "rid": {"2"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	if !shareReceived(t, s, "/Calendar").Mounted || shareReceived(t, s, "/Inbox").Mounted {
		t.Error("seul le partage du mail s'ajoute, quoi qu'envoie le navigateur")
	}
	if !strings.Contains(res.Header.Get("HX-Trigger"), "annoncer") || res.Header.Get("HX-Retarget") != "#lecture" {
		t.Errorf("en-têtes : %v", res.Header)
	}
	if !strings.Contains(res.Header.Get("HX-Push-Url"), "/ng/d/2/m/") || strings.HasSuffix(res.Header.Get("HX-Push-Url"), "/m/12") {
		t.Errorf("la suivante doit s'ouvrir : %q", res.Header.Get("HX-Push-Url"))
	}
	if strings.Contains(body, `data-conv="12"`) {
		t.Error("l'avis doit quitter la liste")
	}
	if _, body = get(t, h, "/ng/d/3", nil); !strings.Contains(body, `data-conv="12"`) {
		t.Error("l'avis doit être à la corbeille")
	}
	if res, _ = sendForm(t, h, link, nil); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("un avis à la corbeille ne propose plus rien : code %d", res.StatusCode)
	}
	if res, _ = sendForm(t, h, "/ng/d/2/m/1/msg/1/partage", nil); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("un mail ordinaire : code %d", res.StatusCode)
	}
}

func TestNoticeShareAlreadyAdded(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.Mount(t.Context(), shareReceived(t, s, "/Calendar")); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/d/2/m/12", nil)
	if !strings.Contains(body, "Dans ma liste") || strings.Contains(body, "Ajouter à ma liste") {
		t.Error("un partage déjà ajouté ne se propose plus")
	}
}

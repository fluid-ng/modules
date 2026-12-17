// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestModulesInBar(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2", nil)
	for _, expected := range []string{`class="module on" href="/ng/"`, `href="/ng/agenda"`, `href="/ng/contacts"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent", expected)
		}
	}
	if res, _ := get(t, server(t), "/ng/contacts", nil); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/contacts/c/7" {
		t.Errorf("accueil : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

func TestAddressBook(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/contacts/c/7", nil)
	for _, expected := range []string{`class="module on" href="/ng/contacts"`, "Claire Martin", "Julien Roux", "Équipe planning", "Contacts émis", "Annuaire", "Nouveau contact", `id="palette"`, `id="redaction-zone"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent", expected)
		}
	}
	if !(strings.Index(body, "Claire Martin") < strings.Index(body, "Julien Roux")) {
		t.Error("le carnet se lit par ordre de nom")
	}
	// The filter returns only the rows.
	_, body = get(t, h, "/ng/contacts/c/7?q=lefevre", map[string]string{"HX-Request": "true", "HX-Target": "lignes"})
	if !strings.Contains(body, "Marc Lefèvre") || strings.Contains(body, "Claire Martin") || strings.Contains(body, "<html") {
		t.Errorf("filtre : %.300q", body)
	}
	if res, _ := get(t, h, "/ng/contacts/c/999", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("carnet inconnu : code %d", res.StatusCode)
	}
}

func TestCard(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/contacts/c/7/f/c1", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	for _, expected := range []string{"Claire Martin", "Coordinatrice · Service de remplacement", "claire.martin@exemple.fr", "06 12 34 56 78", "12 rue des Lilas", "75011 Paris", "Écrire", `/ng/contacts/c/7/f/c1/modifier`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent", expected)
		}
	}
	if strings.Contains(body, "<html") {
		t.Error("une requête htmx ne reçoit que la fiche")
	}
	if !strings.Contains(body, "/ng/nouveau?a=claire.martin%40exemple.fr%7CClaire&#43;Martin") {
		t.Errorf("le bouton Écrire doit préremplir le destinataire : %.600q", body)
	}
	_, body = get(t, h, "/ng/contacts/c/7/f/g1", nil)
	for _, expected := range []string{"Équipe planning", "Groupe de 3 membre(s)", "externe@exemple.fr"} {
		if !strings.Contains(body, expected) {
			t.Errorf("groupe : %q absent", expected)
		}
	}
	if res, _ := get(t, h, "/ng/contacts/c/7/f/inconnu", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("fiche inconnue : code %d", res.StatusCode)
	}
}

func TestCreateAndEditContact(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/contacts/c/7/nouveau", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	if !strings.Contains(body, `name="prenom"`) || !strings.Contains(body, "Nouveau contact") {
		t.Fatalf("formulaire : %.300q", body)
	}
	res, _ := sendScript(t, h, "/ng/contacts/c/7", "/ng/contacts/c/7", url.Values{"prenom": {"Inès"}, "nom": {"Garcia"}, "email": {"ines@exemple.fr"}, "email2": {"Inès G <ig@exemple.fr>"}, "date-type": {"birthday"}, "date-valeur": {"1990-02-01"}})
	if res.StatusCode != http.StatusNoContent || !strings.HasPrefix(res.Header.Get("HX-Redirect"), "/ng/contacts/c/7/f/") {
		t.Fatalf("code %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	id := res.Header.Get("HX-Redirect")[len("/ng/contacts/c/7/f/"):]
	c, err := s.Contact(t.Context(), "7", id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Label() != "Inès Garcia" || len(c.Emails) != 2 || c.Emails[1] != "ig@exemple.fr" {
		t.Errorf("%+v", c)
	}
	res, _ = sendScript(t, h, "/ng/contacts/c/7/f/"+id, "/ng/contacts/c/7", url.Values{"prenom": {"Inès"}, "nom": {"Garcia-Lopez"}, "email": {"ines@exemple.fr"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("modifier : code %d", res.StatusCode)
	}
	if c, _ = s.Contact(t.Context(), "7", id); c.NameFamily != "Garcia-Lopez" || len(c.Emails) != 1 {
		t.Errorf("%+v", c)
	}
}

func TestContactRefused(t *testing.T) {
	_, h := serverAccount(t)
	for name, c := range map[string]struct {
		form    url.Values
		pattern string
		keeps   string
	}{
		"vide":    {url.Values{"prenom": {"  "}}, "au moins un nom", ""},
		"adresse": {url.Values{"prenom": {"Inès"}, "email": {"pas une adresse"}}, "pas valide", `value="Inès"`},
		"date":    {url.Values{"prenom": {"Inès"}, "date-type": {"birthday"}, "date-valeur": {"31/02/2026"}}, "date n’est pas valide", `value="Inès"`},
		"sans an": {url.Values{"prenom": {"Inès"}, "date-type": {"birthday"}, "date-valeur": {"--02-30"}}, "date n’est pas valide", `value="--02-30"`},
		"groupe":  {url.Values{"groupe": {"1"}, "membres": {"a@exemple.fr"}}, "nom au groupe", "a@exemple.fr"},
		"membre":  {url.Values{"groupe": {"1"}, "nomgroupe": {"X"}, "membres": {"pas adresse"}}, "pas une adresse", "pas adresse"},
	} {
		res, body := sendScript(t, h, "/ng/contacts/c/7", "/ng/contacts/c/7", c.form)
		if res.StatusCode != http.StatusOK || !strings.Contains(body, c.pattern) || !strings.Contains(body, c.keeps) || !strings.Contains(body, `class="erreur"`) {
			t.Errorf("%s : code %d, %.300q", name, res.StatusCode, body)
		}
	}
}

func TestGroup(t *testing.T) {
	s, h := serverAccount(t)
	res, _ := sendScript(t, h, "/ng/contacts/c/7", "/ng/contacts/c/7", url.Values{"groupe": {"1"}, "nomgroupe": {"Bureau"}, "membres": {"Anne <anne@exemple.fr>\n\n  bob@exemple.fr  \n"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	id := res.Header.Get("HX-Redirect")[len("/ng/contacts/c/7/f/"):]
	c, _ := s.Contact(t.Context(), "7", id)
	if !c.Group || c.Label() != "Bureau" || len(c.Members) != 2 || c.Members[0] != (mail.Member{Name: "Anne", Email: "anne@exemple.fr"}) {
		t.Errorf("%+v", c)
	}
	_, body := get(t, h, "/ng/contacts/c/7/f/"+id+"/modifier", nil)
	if !strings.Contains(body, "Anne &lt;anne@exemple.fr&gt;") {
		t.Errorf("les membres reviennent dans le formulaire : %.200q", body)
	}
}

func TestTrashContacts(t *testing.T) {
	s, h := serverAccount(t)
	if res, _ := sendScript(t, h, "/ng/contacts/c/7/f/c4/action", "/ng/contacts/c/7", url.Values{"op": {"delete"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("suppression directe : code %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/contacts/c/7/f/c4/action", "/ng/contacts/c/7", url.Values{"op": {"trash"}}); res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/contacts/c/7" {
		t.Fatalf("corbeille : code %d", res.StatusCode)
	}
	_, body := get(t, h, "/ng/contacts/c/3/f/c4", nil)
	if !strings.Contains(body, "Restaurer") || !strings.Contains(body, `data-action="contact-detruire"`) || strings.Contains(body, "/modifier") {
		t.Errorf("fiche dans la corbeille : %.200q", body)
	}
	if res, _ := sendScript(t, h, "/ng/contacts/c/3/f/c4/action", "/ng/contacts/c/3", url.Values{"op": {"move"}, "cible": {"7"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("restaurer : code %d", res.StatusCode)
	}
	if c, err := s.Contact(t.Context(), "7", "c4"); err != nil || c.AddressBookID != "7" {
		t.Errorf("%+v %v", c, err)
	}
	if err := s.ActContact(t.Context(), "c4", mail.ContactTrash, ""); err != nil {
		t.Fatal(err)
	}
	if res, _ := sendScript(t, h, "/ng/contacts/c/3/f/c4/action", "/ng/contacts/c/3", url.Values{"op": {"delete"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("supprimer : code %d", res.StatusCode)
	}
	if _, err := s.Contact(t.Context(), "3", "c4"); err == nil {
		t.Error("la fiche doit avoir disparu")
	}
}

func TestDirectory(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/contacts/c/gal", nil)
	if !strings.Contains(body, "Direction") || strings.Contains(body, "/contacts/c/gal/nouveau") || strings.Contains(body, "Importer") {
		t.Errorf("annuaire : %.200q", body)
	}
	_, body = get(t, h, "/ng/contacts/c/gal/f/direction@exemple.fr", nil)
	if !strings.Contains(body, "Écrire") || strings.Contains(body, "/modifier") {
		t.Error("une fiche de l'annuaire se lit, sans se modifier")
	}
	if res, _ := get(t, h, "/ng/contacts/c/gal/nouveau", map[string]string{"HX-Request": "true"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("créer dans l'annuaire : code %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/contacts/c/gal/f/direction@exemple.fr/action", "/ng/contacts/c/gal", url.Values{"op": {"trash"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("supprimer de l'annuaire : code %d", res.StatusCode)
	}
}

func TestAddressBooksAsFolders(t *testing.T) {
	s, h := serverAccount(t)
	res, _ := sendScript(t, h, "/ng/contacts/carnets", "/ng/contacts/c/7", url.Values{"nom": {"Clients"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("créer : code %d", res.StatusCode)
	}
	if res, body := sendScript(t, h, "/ng/contacts/carnets", "/ng/contacts/c/7", url.Values{"nom": {"clients"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "porte déjà ce nom") {
		t.Errorf("doublon : code %d, %q", res.StatusCode, body)
	}
	if res, _ = sendScript(t, h, "/ng/contacts/carnets", "/ng/contacts/c/7", url.Values{"nom": {"a/b"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("nom invalide : code %d", res.StatusCode)
	}
	addressBooks, _ := s.AddressBooks(t.Context())
	var id string
	for _, c := range addressBooks {
		if c.Name == "Clients" {
			id = c.ID
		}
	}
	if id == "" {
		t.Fatal("carnet absent")
	}
	if folders, _ := s.Folders(t.Context()); strings.Contains(namesFolders(folders), "Clients") {
		t.Error("un carnet n'apparaît pas dans le courrier")
	}
	_, body := get(t, h, "/ng/palette?mode=dossier&dossier="+id, nil)
	if !strings.Contains(body, "Renommer") || !strings.Contains(body, "Partager…") || strings.Contains(body, "sous-dossier") {
		t.Errorf("actions d'un carnet : %.400q", body)
	}
	if _, body = get(t, h, "/ng/partage/"+id, nil); !strings.Contains(body, "Partager « Clients »") {
		t.Errorf("partage d'un carnet : %.200q", body)
	}
	if res, _ = sendScript(t, h, "/ng/dossiers/"+id+"/renommer", "/ng/contacts/c/"+id, url.Values{"nom": {"Fournisseurs"}}); res.StatusCode != http.StatusNoContent {
		t.Errorf("renommer : code %d", res.StatusCode)
	}
	if res, _ = sendScript(t, h, "/ng/dossiers/"+id+"/action", "/ng/contacts/c/"+id, url.Values{"op": {"trash"}}); res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/contacts" {
		t.Errorf("supprimer depuis sa page : code %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
}

func namesFolders(l []mail.Folder) string {
	var b strings.Builder
	for _, d := range l {
		b.WriteString(d.Name + "|")
	}
	return b.String()
}

func TestAddressBookShareInReading(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.Mount(t.Context(), shareReceived(t, s, "/Contacts")); err != nil {
		t.Fatal(err)
	}
	addressBooks, _ := s.AddressBooks(t.Context())
	var link mail.Folder
	for _, c := range addressBooks {
		if c.Link {
			link = c
		}
	}
	_, body := get(t, h, "/ng/contacts/c/"+link.ID, nil)
	if !strings.Contains(body, "Inès Garcia") || strings.Contains(body, "/contacts/c/"+link.ID+"/nouveau") {
		t.Errorf("carnet partagé : %.200q", body)
	}
	if _, body = get(t, h, "/ng/contacts/c/"+link.ID+"/f/zid-rh:301", nil); strings.Contains(body, "/modifier") {
		t.Error("en lecture seule, pas de modification")
	}
	if res, _ := sendScript(t, h, "/ng/contacts/c/"+link.ID, "/ng/contacts/c/"+link.ID, url.Values{"prenom": {"X"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("créer dans un partage en lecture : code %d", res.StatusCode)
	}
	if res, _ := sendScript(t, h, "/ng/contacts/c/"+link.ID+"/f/zid-rh:301/action", "/ng/contacts/c/"+link.ID, url.Values{"op": {"trash"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("supprimer dans un partage en lecture : code %d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/palette?mode=carnets&adresse=/ng/contacts/c/7/f/c1/action&dossier=7", nil); strings.Contains(body, link.Name) || strings.Contains(body, ">Contacts<") {
		t.Errorf("ni un partage en lecture, ni le carnet d'origine : %.300q", body)
	}
}

func TestExportAndImportVCard(t *testing.T) {
	s, h := serverAccount(t)
	res, body := get(t, h, "/ng/contacts/c/7/export.vcf", nil)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/vcard") || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") || !strings.Contains(body, "FN:Claire Martin") {
		t.Errorf("%v %.200q", res.Header, body)
	}
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	_ = m.WriteField("csrf", tokenTest)
	f, _ := m.CreateFormFile("fichier", "x.vcf")
	_, _ = f.Write([]byte("BEGIN:VCARD\r\nFN:Anne Import\r\nEMAIL:anne@exemple.fr\r\nEND:VCARD\r\nBEGIN:VCARD\nFN:Bob\nEND:VCARD\n"))
	m.Close()
	r := httptest.NewRequest(http.MethodPost, "/ng/contacts/c/7/import", &b)
	r.Header.Set("Content-Type", m.FormDataContentType())
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("X-Front", "1")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || !strings.HasSuffix(w.Header().Get("Location"), "?importes=2") {
		t.Fatalf("code %d, %q", w.Code, w.Header().Get("Location"))
	}
	if l, _ := s.ListContacts(t.Context(), "7", "anne", 0, 10); len(l) != 1 || l[0].Email() != "anne@exemple.fr" {
		t.Errorf("%+v", l)
	}
	if _, body = get(t, h, "/ng/contacts/c/7?importes=2", nil); !strings.Contains(body, "2 contacts importés") {
		t.Error("l'import doit dire ce qu'il a fait")
	}
}

// A trashed address book is restored from the trash, and no longer accepts records.
func TestAddressBookTrashed(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := sendForm(t, h, "/ng/contacts/carnets", url.Values{"nom": {"Ancien"}}); res.StatusCode >= 400 {
		t.Fatalf("création : %d", res.StatusCode)
	}
	_, body := get(t, h, "/ng/contacts/c/7", nil)
	i := strings.Index(body, ">Ancien<")
	if i < 0 {
		t.Fatal("carnet absent")
	}
	start := strings.LastIndex(body[:i], "/contacts/c/") + len("/contacts/c/")
	id := body[start : start+strings.IndexAny(body[start:], `"/?`)]
	if res, c := sendForm(t, h, "/ng/dossiers/"+id+"/action", url.Values{"op": {"trash"}}); res.StatusCode >= 400 {
		t.Fatalf("%d %s", res.StatusCode, c)
	}
	if _, body = get(t, h, "/ng/contacts/c/"+id, nil); strings.Contains(body, "Nouveau groupe") {
		t.Error("un carnet jeté n'accepte plus de fiches")
	}
	if _, body = get(t, h, "/ng/palette?mode=dossier&dossier="+id, nil); !strings.Contains(body, "Restaurer ce carnet") {
		t.Errorf("il doit se restaurer : %s", body)
	}
	if res, c := sendForm(t, h, "/ng/dossiers/"+id+"/action", url.Values{"op": {"restaurer"}}); res.StatusCode >= 400 {
		t.Fatalf("%d %s", res.StatusCode, c)
	}
	if _, body = get(t, h, "/ng/contacts/c/"+id, nil); !strings.Contains(body, "Nouveau groupe") {
		t.Error("restauré, il redevient un carnet")
	}
}

// Reading suffices to download a shared address book.
func TestExportAddressBookShare(t *testing.T) {
	s, h := serverAccount(t)
	received, _ := s.SharesReceived(t.Context())
	for _, p := range received {
		if p.View == "contact" {
			if err := s.Mount(t.Context(), p); err != nil {
				t.Fatal(err)
			}
		}
	}
	l, _ := s.AddressBooks(t.Context())
	i := slices.IndexFunc(l, func(c mail.Folder) bool { return c.Link })
	if i < 0 {
		t.Fatal("partage absent")
	}
	if res, body := get(t, h, "/ng/contacts/c/"+l[i].ID+"/export.vcf", nil); res.StatusCode != http.StatusOK {
		t.Errorf("%d %.200s", res.StatusCode, body)
	}
	if _, body := get(t, h, "/ng/contacts/c/"+l[i].ID, nil); !strings.Contains(body, "Exporter") || strings.Contains(body, "Importer") {
		t.Error("exporter oui, importer non")
	}
}

// A large address book is displayed in pages: nothing must be lost beyond the first.
func TestLargeAddressBook(t *testing.T) {
	s, h := serverAccount(t)
	for i := range 130 {
		if _, err := s.CreateContact(t.Context(), mail.Contact{AddressBookID: mail.AddressBookContacts, FirstName: "Zoé", NameFamily: fmt.Sprintf("Test%03d", i), Emails: []string{fmt.Sprintf("z%03d@exemple.fr", i)}}); err != nil {
			t.Fatal(err)
		}
	}
	_, body := get(t, h, "/ng/contacts/c/7", nil)
	if !strings.Contains(body, `class="plus"`) || !strings.Contains(body, "/plus?debut=100") {
		t.Fatalf("pas de suite : %d lignes", strings.Count(body, "ligne-contact"))
	}
	if n := strings.Count(body, `class="ligne ligne-contact`); n != 100 {
		t.Errorf("%d lignes", n)
	}
	_, body = get(t, h, "/ng/contacts/c/7/plus?debut=100", map[string]string{"HX-Request": "true"})
	if n := strings.Count(body, `class="ligne ligne-contact`); n == 0 || strings.Contains(body, "<html") {
		t.Errorf("suite : %d lignes", n)
	}
}

// Nothing about a person comes from the address of a new record: a proxy's access log keeps it.
func TestNewContactReadsNothingFromTheAddress(t *testing.T) {
	h := server(t)
	res, body := get(t, h, "/ng/contacts/c/7/nouveau?email=temoin%40exemple.invalid&nom=Jean+Temoin", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "<h2>Nouveau contact</h2>") || strings.Contains(body, "temoin@exemple.invalid") || strings.Contains(body, "Temoin") {
		t.Errorf("code %d ; l'adresse ou le nom repris de l'adresse", res.StatusCode)
	}
	if _, body := get(t, h, "/ng/contacts/c/7/nouveau?groupe=1", nil); !strings.Contains(body, "<h2>Nouveau groupe</h2>") {
		t.Error("?groupe=1 ouvre toujours un groupe")
	}
}

// The refusals of a record read in English too.
func TestContactFormInEnglish(t *testing.T) {
	noOtherwise(t)
	r := httptest.NewRequest(http.MethodPost, "/ng/contacts/fiche", strings.NewReader(url.Values{"nomgroupe": {""}, "groupe": {"1"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Language", "en")
	_ = r.ParseForm()
	if _, _, why := contactOfForm(r); why == "" || strings.Contains(why, "Donnez") {
		t.Errorf("%q", why)
	}
	if got := english.Nf(2, "%d contact imported.", "%d contacts imported."); got != "2 contacts imported." {
		t.Errorf("%q", got)
	}
	if got := french.Nf(1, "%d contact imported.", "%d contacts imported."); got != "1 contact importé." {
		t.Errorf("%q", got)
	}
}

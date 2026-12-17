// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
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

// sendScript posts as the browser does from a dialog, from the given page.
func sendScript(t *testing.T, h http.Handler, target, page string, form url.Values) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("X-Front", "1")
	r.Header.Set("HX-Request", "true")
	r.Header.Set("Referer", "http://exemple.test"+page)
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body, _ := io.ReadAll(w.Result().Body)
	return w.Result(), string(body)
}

func folder(t *testing.T, s *demo.Store, name string) mail.Folder {
	t.Helper()
	folders, err := s.Folders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.Short == name })
	if i < 0 {
		t.Fatalf("dossier %q absent", name)
	}
	return folders[i]
}

// Enter in the field triggers the form's first submit button: it must be Créer.
func TestDialogEnterDoesNotCancel(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2", nil)
	start := strings.Index(body, `<dialog id="nouveau-dossier"`)
	end := start + strings.Index(body[start:], `</dialog>`)
	if start < 0 || end < start {
		t.Fatal("dialogue absent")
	}
	buttons := regexp.MustCompile(`<button[^>]*type="submit"[^>]*>([^<]*)`).FindAllStringSubmatch(body[start:end], -1)
	if len(buttons) != 1 || buttons[0][1] != "Créer" {
		t.Errorf("un seul bouton submit, Créer, attendu : %v", buttons)
	}
}

func TestNameFolderRefused(t *testing.T) {
	_, h := serverAccount(t)
	for name, pattern := range map[string]string{
		"   ":                    "Donnez un nom",
		"a/b":                    "ni /",
		"a:b":                    "ni /",
		`a"b`:                    "ni /",
		"..":                     "ni /",
		strings.Repeat("é", 129): "trop long",
		"Projets":                "déjà ce nom",
		"PROJETS":                "déjà ce nom",
	} {
		res, body := sendScript(t, h, "/ng/dossiers", "/ng/d/2", url.Values{"nom": {name}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, pattern) {
			t.Errorf("%.20q : code %d, %q", name, res.StatusCode, body)
		}
	}
	// Without script, the refusal remains a page of the application.
	res, body := sendPlain(t, h, "/ng/dossiers", url.Values{"nom": {"   "}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "<html") || !strings.Contains(body, "Donnez un nom") {
		t.Errorf("sans script : code %d, %.120q", res.StatusCode, body)
	}
}

func TestSubFolderAndRename(t *testing.T) {
	s, h := serverAccount(t)
	res, _ := sendScript(t, h, "/ng/dossiers", "/ng/d/2", url.Values{"nom": {"Clients"}, "parent": {"257"}})
	if res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/d/2" {
		t.Fatalf("code %d, redirection %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	c := folder(t, s, "Clients")
	if c.Depth != 1 {
		t.Errorf("sous-dossier : profondeur %d", c.Depth)
	}
	// The same name is free at another level, not at the same one.
	if res, _ = sendScript(t, h, "/ng/dossiers", "/ng/d/2", url.Values{"nom": {"Clients"}}); res.StatusCode != http.StatusNoContent {
		t.Errorf("même nom à la racine : code %d", res.StatusCode)
	}
	if res, _ = sendScript(t, h, "/ng/dossiers/"+c.ID+"/renommer", "/ng/d/2", url.Values{"nom": {"clients"}}); res.StatusCode != http.StatusNoContent {
		t.Errorf("changer la casse de son propre nom : code %d", res.StatusCode)
	}
	if res, _ = sendScript(t, h, "/ng/dossiers/"+c.ID+"/renommer", "/ng/d/2", url.Values{"nom": {"Fournisseurs"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("renommer : code %d", res.StatusCode)
	}
	if folder(t, s, "Fournisseurs").ID != c.ID {
		t.Error("le dossier renommé doit garder son identifiant")
	}
	if res, body := sendScript(t, h, "/ng/dossiers/2/renommer", "/ng/d/2", url.Values{"nom": {"Courrier"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("la boîte de réception ne se renomme pas : code %d %q", res.StatusCode, body)
	}
}

func TestDeleteRestoreDestroy(t *testing.T) {
	s, h := serverAccount(t)
	action := func(id, op, page string) *http.Response {
		res, _ := sendScript(t, h, "/ng/dossiers/"+id+"/action", page, url.Values{"op": {op}})
		return res
	}
	if res := action("257", "delete", "/ng/d/2"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("détruire sans passer par la corbeille : code %d", res.StatusCode)
	}
	res := action("257", "trash", "/ng/d/257/m/1")
	if res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/" {
		t.Fatalf("depuis le dossier supprimé, retour à l'accueil : code %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	if d := folder(t, s, "Projets"); !d.Trash || d.Name != "Corbeille / Projets" {
		t.Errorf("à la corbeille : %+v", d)
	}
	if res = action("257", "restaurer", "/ng/d/2"); res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/d/2" {
		t.Fatalf("restaurer : code %d", res.StatusCode)
	}
	if d := folder(t, s, "Projets"); d.Trash || d.Name != "Projets" {
		t.Errorf("restauré : %+v", d)
	}
	action("257", "trash", "/ng/d/2")
	if res = action("257", "delete", "/ng/d/2"); res.StatusCode != http.StatusNoContent {
		t.Fatalf("détruire : code %d", res.StatusCode)
	}
	folders, _ := s.Folders(t.Context())
	if slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.ID == "257" }) {
		t.Error("le dossier doit avoir disparu")
	}
	for _, id := range []string{"2", "5", "6", "flag"} {
		if res = action(id, "empty", "/ng/d/2"); res.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("vider %s : code %d", id, res.StatusCode)
		}
	}
	if res = action("3", "empty", "/ng/d/3"); res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/d/3" {
		t.Errorf("vider la corbeille : code %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	if res = action("999999", "trash", "/ng/d/2"); res.StatusCode != http.StatusNotFound {
		t.Errorf("dossier inconnu : code %d", res.StatusCode)
	}
}

func TestPaletteFolder(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=dossier&dossier=257", nil)
	for _, expected := range []string{"Renommer ce dossier", "Créer un sous-dossier", "Supprimer ce dossier", `data-action="dossier-renommer"`, `data-id="257"`, `data-nom="Projets"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent de %.300q", expected, body)
		}
	}
	if _, body = get(t, h, "/ng/palette?mode=dossier&dossier=3", nil); !strings.Contains(body, "Vider la corbeille") || strings.Contains(body, "Renommer") {
		t.Errorf("corbeille : %.300q", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=dossier&dossier=2", nil); strings.Contains(body, `dossier-renommer`) || strings.Contains(body, `dossier-supprimer`) {
		t.Errorf("la boîte de réception ne se renomme ni ne se supprime : %.300q", body)
	}
	if err := s.ActFolder(t.Context(), "257", mail.FolderTrash); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/palette?mode=dossier&dossier=257", nil); !strings.Contains(body, "Restaurer ce dossier") || strings.Contains(body, "Renommer") {
		t.Errorf("dans la corbeille : %.300q", body)
	}
	// Nor moving a message into a deleted folder.
	if _, body = get(t, h, "/ng/palette?mode=deplacer&dossier=2&conv=1", nil); strings.Contains(body, "Corbeille / Projets") {
		t.Error("un dossier de la corbeille n'est pas une destination")
	}
}

// Only folders that have actions carry the button; the bar's menu takes it up.
func TestButtonActionsFolder(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2", nil)
	if n := strings.Count(body, `data-palette="dossier"`); n != 8 {
		t.Errorf("Réception, Envoyés, Indésirables, Corbeille, Projets et les trois étiquettes attendus : %d boutons", n)
	}
}

// An action whose name was typed comes before what the search suggests.
func TestPaletteTypesBeforeSuggests(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?q=dossier", nil)
	create, filter := strings.Index(body, `data-action="dossier"`), strings.Index(body, "Ne montrer que")
	if create < 0 || filter < 0 || create > filter {
		t.Errorf("créer %d, filtre %d", create, filter)
	}
}

func TestRuleDuplicate(t *testing.T) {
	_, h := serverAccount(t)
	vals := url.Values{"email": {"compta@exemple.fr"}, "tag": {"Finance"}}
	if res, _ := sendScript(t, h, "/ng/regle", "/ng/d/2", vals); res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	if res, body := sendScript(t, h, "/ng/regle", "/ng/d/2", vals); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "existe déjà") {
		t.Errorf("code %d, %q", res.StatusCode, body)
	}
}

func TestSettingsRefusal(t *testing.T) {
	s, h := serverAccount(t)
	for name, c := range map[string]struct {
		target  string
		form    url.Values
		pattern string
		keeps   string
	}{
		"dates inversées": {"/ng/reglages/absence", url.Values{"du": {"2026-12-20"}, "au": {"2026-12-01"}, "message": {"Je reviens"}}, "précède", "Je reviens"},
		"date illisible":  {"/ng/reglages/absence", url.Values{"du": {"demain"}, "message": {"Je reviens"}}, "pas valides", "Je reviens"},
		"message vide":    {"/ng/reglages/absence", url.Values{"active": {"on"}, "du": {"2026-12-01"}, "message": {"  "}}, "Écrivez le message", `value="2026-12-01"`},
		"signature":       {"/ng/reglages/signatures", url.Values{"nom": {"Longue"}, "html": {strings.Repeat("x", maxSignatureHTML+1)}}, "trop longue", "Longue"},
	} {
		res, body := sendForm(t, h, c.target, c.form)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, c.pattern) || !strings.Contains(body, c.keeps) {
			t.Errorf("%s : code %d, motif ou saisie absents", name, res.StatusCode)
		}
	}
	a, err := s.Absence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if a.Active || a.Message != "" {
		t.Errorf("rien ne doit avoir été enregistré : %+v", a)
	}
	// The unchecked box does not require a message.
	if res, _ := sendForm(t, h, "/ng/reglages/absence", url.Values{"message": {""}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("sans réponse automatique : code %d", res.StatusCode)
	}
}

func ranks(body string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-conv="(\d+)"`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// From a search, opening an unread message changes the list: it must remain the search,
// not the message's folder.
func TestSearchKeepsItsResults(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/recherche?q=est:nonlu", nil)
	if !strings.Contains(body, "<h1 title=\"Messages non lus\">") || !strings.Contains(body, `/m/1?r=est%3Anonlu`) {
		t.Fatalf("titre ou lien : %.200q", body)
	}
	_, body = get(t, h, "/ng/d/2/m/1?r=est:nonlu", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	if l := ranks(body[strings.Index(body, `id="lignes"`):]); slices.Contains(l, "3") || !slices.Contains(l, "2") {
		t.Errorf("la liste doit rester celle de la recherche : %v", l)
	}
	if strings.Contains(body, `id="filtres"`) {
		t.Error("une recherche n'a pas de filtres à mettre à jour")
	}
	// Reloading the page gives the same list again, with the message open.
	_, body = get(t, h, "/ng/d/2/m/2?r=est:nonlu", nil)
	for _, expected := range []string{`data-dossier="recherche"`, `data-requete="est:nonlu"`, `value="est:nonlu"`, `<div class="fil" data-dossier="2" data-conv="2">`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent", expected)
		}
	}
}

func TestActionFromSearch(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.Act(t.Context(), "3", mail.Unread, ""); err != nil {
		t.Fatal(err)
	}
	res, body := sendScript(t, h, "/ng/d/2/m/1/action", "/ng/d/2/m/1", url.Values{"op": {"archive"}, "r": {"est:nonlu"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	if p := res.Header.Get("HX-Push-Url"); !strings.Contains(p, "/m/") || !strings.HasSuffix(p, "?r=est%3Anonlu") {
		t.Errorf("la suivante doit garder la recherche : %q", p)
	}
	if l := ranks(body[strings.Index(body, `id="lignes"`):]); slices.Contains(l, "4") {
		t.Errorf("la liste doit rester celle de la recherche : %v", l)
	}
}

func TestToggleRead(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2/m/3", nil)
	if !strings.Contains(body, `aria-label="Marquer comme non lu (U)"`) {
		t.Fatal("bouton non lu absent de la lecture")
	}
	res, body := sendScript(t, h, "/ng/d/2/m/3/action", "/ng/d/2/m/3", url.Values{"op": {"!read"}})
	if res.Header.Get("HX-Reswap") != "none" || !strings.Contains(body, `id="bouton-lu"`) || !strings.Contains(body, `aria-label="Marquer comme lu (U)"`) {
		t.Errorf("le bouton doit basculer, sans recharger le message : %q, %.200q", res.Header.Get("HX-Reswap"), body)
	}
	if !regexp.MustCompile(`class="ligne[^"]*nonlu`).MatchString(body) {
		t.Error("la ligne doit repasser en non lu")
	}
	// From the list, on a conversation other than the open one, the button does not move.
	_, body = sendScript(t, h, "/ng/d/2/m/4/action", "/ng/d/2/m/3", url.Values{"op": {"!read"}, "liste": {"1"}, "ouverte": {"3"}})
	if strings.Contains(body, `id="bouton-lu"`) {
		t.Error("le bouton de la conversation ouverte n'a pas à changer")
	}
}

func TestPaletteOffersMarkUnread(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?q=non+lu&conv=3&fil=2", nil)
	mark, show := strings.Index(body, "Marquer"), strings.Index(body, "Afficher")
	if mark < 0 || show < 0 || mark > show {
		t.Errorf("marquer %d, afficher %d : %.400q", mark, show, body)
	}
	if !strings.Contains(body, `/ng/d/2/m/3/action`) {
		t.Error("l'action doit viser la conversation ouverte")
	}
	if _, body = get(t, h, "/ng/palette?q=lu&conv=3&fil=2&nonlu=1", nil); !strings.Contains(body, `{&#34;op&#34;:&#34;read&#34;}`) {
		t.Errorf("conversation non lue : marquer comme lu attendu : %.400q", body)
	}
	if _, body = get(t, h, "/ng/palette?q=non+lu", nil); strings.Contains(body, "Marquer") {
		t.Error("sans conversation ouverte, rien à marquer")
	}
}

// A button without text must say what it does on hover.
func TestButtonsWithTooltip(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/3", nil)
	for _, b := range regexp.MustCompile(`<(?:button|a) class="ibtn[^>]*>`).FindAllString(body, -1) {
		if !strings.Contains(b, ` title="`) {
			t.Errorf("infobulle absente : %s", b)
		}
	}
}

// The Trash folds what it holds, as the sections of the sidebar do.
func TestTrashFoldsItsFolders(t *testing.T) {
	s, h := serverAccount(t)
	if _, body := get(t, h, "/ng/d/2", nil); strings.Contains(body, "section-corbeille") {
		t.Error("nothing to fold in a Trash without folders")
	}
	if err := s.ActFolder(t.Context(), "257", mail.FolderTrash); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/d/2", nil)
	start, end := strings.Index(body, `id="section-corbeille"`), strings.Index(body, `id="section-dossiers"`)
	if start < 0 || end < start || !strings.Contains(body[start:end], "Projets") {
		t.Fatalf("the folder is not in its section: %d %d", start, end)
	}
	if !strings.Contains(body[:start], `data-section="corbeille"`) {
		t.Error("the Trash line has no way to fold them")
	}
}

// Zimbra has one Trash per account: emptying the calendars must leave everything else in it.
func TestEmptyCalendarsLeavesTheRestOfTheTrash(t *testing.T) {
	s, h := serverAccount(t)
	for _, id := range []string{"258", "257"} { // a calendar, and a mail folder
		if err := s.ActFolder(t.Context(), id, mail.FolderTrash); err != nil {
			t.Fatal(err)
		}
	}
	_, body := get(t, h, "/ng/agenda", nil)
	for _, expected := range []string{`data-section="agenda-corbeille"`, `data-action="corbeille-vider"`, `id="section-agenda-corbeille"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%s is missing", expected)
		}
	}
	if res, body := sendScript(t, h, "/ng/agenda/corbeille/vider", "/ng/agenda", url.Values{}); res.StatusCode >= 300 && res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	calendars, _ := s.Calendars(t.Context())
	for _, a := range calendars {
		if a.Trash {
			t.Errorf("%s is still there", a.Name)
		}
	}
	if d := folder(t, s, "Projets"); !d.Trash {
		t.Error("the mail folder must stay in the Trash")
	}
	if _, body = get(t, h, "/ng/agenda", nil); strings.Contains(body, "section-agenda-corbeille") {
		t.Error("nothing is left to show")
	}
}

// The same fold in the other modules, each with a folder in its Trash.
func TestTrashFoldsInEveryModule(t *testing.T) {
	s, h := serverAccount(t)
	if res, body := sendScript(t, h, "/ng/contacts/carnets", "/ng/contacts/c/7", url.Values{"nom": {"Clients"}}); res.StatusCode >= 300 && res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	addressBooks, err := s.AddressBooks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	clients := addressBooks[slices.IndexFunc(addressBooks, func(f mail.Folder) bool { return f.Name == "Clients" })].ID
	for page, id := range map[string]string{"/ng/contacts/c/7": clients, "/ng/taches/l/15": "259", "/ng/fichiers/d/16": "280"} {
		if _, body := get(t, h, page, nil); strings.Contains(body, `id="section-corbeille"`) {
			t.Errorf("%s: nothing to fold yet", page)
		}
		if err := s.ActFolder(t.Context(), id, mail.FolderTrash); err != nil {
			t.Fatal(err)
		}
		if _, body := get(t, h, page, nil); !strings.Contains(body, `id="section-corbeille"`) || !strings.Contains(body, `data-section="corbeille"`) {
			t.Errorf("%s: the Trash does not fold", page)
		}
	}
}

// Each module empties its own part of the Trash: mail and the other modules stay.
func TestEmptyTrashStaysInItsModule(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.ActFolder(t.Context(), "257", mail.FolderTrash); err != nil { // a mail folder
		t.Fatal(err)
	}
	if err := s.ActFolder(t.Context(), "280", mail.FolderTrash); err != nil { // a files folder
		t.Fatal(err)
	}
	if err := s.ActFolder(t.Context(), "259", mail.FolderTrash); err != nil { // a task list
		t.Fatal(err)
	}
	contacts, err := s.ListContacts(t.Context(), mail.AddressBookContacts, "", 0, 1)
	if err != nil || len(contacts) == 0 {
		t.Fatalf("%d contacts: %v", len(contacts), err)
	}
	if err := s.ActContact(t.Context(), contacts[0].ID, mail.ContactTrash, ""); err != nil {
		t.Fatal(err)
	}
	empty := func(module string) {
		t.Helper()
		if res, body := sendScript(t, h, "/ng/"+module+"/corbeille/vider", "/ng/"+module, url.Values{}); res.StatusCode >= 300 && res.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s: %d %s", module, res.StatusCode, body)
		}
	}
	empty("contacts")
	if l, _ := s.ListContacts(t.Context(), mail.AddressBookTrash, "", 0, 10); len(l) != 0 {
		t.Errorf("%d contacts left", len(l))
	}
	if l, _ := s.FoldersFiles(t.Context()); !slices.ContainsFunc(l, func(f mail.Folder) bool { return f.ID == "280" && f.Trash }) {
		t.Error("emptying the contacts took the files")
	}
	empty("fichiers")
	if l, _ := s.FoldersFiles(t.Context()); slices.ContainsFunc(l, func(f mail.Folder) bool { return f.ID == "280" }) {
		t.Error("the trashed files folder is still there")
	}
	if l, _ := s.ListsTasks(t.Context()); !slices.ContainsFunc(l, func(f mail.Folder) bool { return f.ID == "259" && f.Trash }) {
		t.Error("emptying the files took the task list")
	}
	empty("taches")
	if l, _ := s.ListsTasks(t.Context()); slices.ContainsFunc(l, func(f mail.Folder) bool { return f.ID == "259" }) {
		t.Error("the trashed list is still there")
	}
	if d := folder(t, s, "Projets"); !d.Trash {
		t.Error("mail must stay in the Trash")
	}
}

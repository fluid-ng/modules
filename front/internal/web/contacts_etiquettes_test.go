// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func namesTagsContact(t *testing.T, s *demo.Store, addressBook, id string) []string {
	t.Helper()
	c, err := s.Contact(t.Context(), addressBook, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range c.Tags {
		out = append(out, e.Name)
	}
	return out
}

// A record shows its labels; they are set and removed from the record, as on a conversation.
func TestContactTagsCard(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/contacts/c/7/f/c5", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	for _, expected := range []string{
		`id="element-etiquette"`, `data-tags="RH"`, `class="pastille c-vert"`, `aria-label="Retirer RH"`,
		`hx-post="/ng/contacts/c/7/f/c5/action"`, `data-palette="etiqueter-element" data-adresse="/ng/contacts/c/7/f/c5/action" data-touche="l"`,
		`data-palette="etiqueter-element" data-adresse="/ng/contacts/c/7/f/c5/action" aria-label="Ajouter une étiquette (L)"`,
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent : %.1500q", expected, body)
		}
	}
	// Without a label, the record still offers to add one.
	if _, body = get(t, h, "/ng/contacts/c/7/f/c1", map[string]string{"HX-Request": "true", "HX-Target": "lecture"}); !strings.Contains(body, `id="element-etiquette" class="fil-tags element-tags" data-tags=""`) || !strings.Contains(body, "Ajouter une étiquette") {
		t.Errorf("fiche sans étiquette : %.1500q", body)
	}
	// The list shows them as dots, in a place the answer to a label can reach.
	_, body = get(t, h, "/ng/contacts/c/7", nil)
	if !strings.Contains(body, `<span id="pastilles-c5" class="pastilles"><span class="pastille c-vert" title="RH">`) || !strings.Contains(body, `<span id="pastilles-c1" class="pastilles"></span>`) {
		t.Errorf("liste : %.3000q", body)
	}
	// The directory has no label, and nothing to add one.
	if _, body = get(t, h, "/ng/contacts/c/gal/f/rh@exemple.fr", map[string]string{"HX-Request": "true", "HX-Target": "lecture"}); strings.Contains(body, "element-etiquette") || strings.Contains(body, "etiqueter-element") {
		t.Errorf("annuaire : %.1500q", body)
	}
}

func TestContactTagsAction(t *testing.T) {
	s, h := serverAccount(t)
	res, body := sendScript(t, h, "/ng/contacts/c/7/f/c5/action", "/ng/contacts/c/7", url.Values{"op": {"tag"}, "cible": {"Finance"}})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("étiqueter : code %d, %q", res.StatusCode, body)
	}
	if got := namesTagsContact(t, s, "7", "c5"); !slices.Equal(got, []string{"RH", "Finance"}) {
		t.Errorf("étiquettes : %v", got)
	}
	// The record comes back with its labels, and its dots in the list follow.
	for _, expected := range []string{"Sarah Benali", `data-tags="RH,Finance"`, `aria-label="Retirer Finance"`,
		`<span id="pastilles-c5" class="pastilles" hx-swap-oob="true"><span class="pastille c-vert" title="RH"><span class="masque">RH</span></span><span class="pastille c-orange" title="Finance">`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent : %.2000q", expected, body)
		}
	}
	if strings.Contains(body, "<html") {
		t.Error("seule la fiche revient")
	}
	res, _ = sendScript(t, h, "/ng/contacts/c/7/f/c5/action", "/ng/contacts/c/7", url.Values{"op": {"!tag"}, "cible": {"RH"}})
	if got := namesTagsContact(t, s, "7", "c5"); res.StatusCode != http.StatusOK || !slices.Equal(got, []string{"Finance"}) {
		t.Errorf("retirer : code %d, %v", res.StatusCode, got)
	}
	// An unknown name typed in the palette creates the label, then sets it.
	res, _ = sendScript(t, h, "/ng/contacts/c/7/f/c5/action", "/ng/contacts/c/7", url.Values{"op": {"tag"}, "cible": {"  Clients VIP "}, "creer": {"1"}})
	if got := namesTagsContact(t, s, "7", "c5"); res.StatusCode != http.StatusOK || !slices.Equal(got, []string{"Finance", "Clients VIP"}) {
		t.Errorf("créer : code %d, %v", res.StatusCode, got)
	}
	folders, err := s.Folders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.IsTag && f.Name == "Clients VIP" }) {
		t.Error("l’étiquette doit exister dans le compte")
	}
	// Created a second time, it already exists: it is only set.
	if res, _ = sendScript(t, h, "/ng/contacts/c/7/f/c1/action", "/ng/contacts/c/7", url.Values{"op": {"tag"}, "cible": {"Clients VIP"}, "creer": {"1"}}); res.StatusCode != http.StatusOK {
		t.Errorf("déjà créée : code %d", res.StatusCode)
	}
	if got := namesTagsContact(t, s, "7", "c1"); !slices.Equal(got, []string{"Clients VIP"}) {
		t.Errorf("déjà créée : %v", got)
	}
	// A refused name creates nothing.
	if res, body = sendScript(t, h, "/ng/contacts/c/7/f/c1/action", "/ng/contacts/c/7", url.Values{"op": {"tag"}, "cible": {"a/b"}, "creer": {"1"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ni /") {
		t.Errorf("nom refusé : code %d, %q", res.StatusCode, body)
	}
	if got := namesTagsContact(t, s, "7", "c1"); !slices.Equal(got, []string{"Clients VIP"}) {
		t.Errorf("nom refusé : %v", got)
	}
	// Without creer, a name is only set: the palette offers creation, never a mere click.
	if res, _ = sendScript(t, h, "/ng/contacts/c/7/f/c1/action", "/ng/contacts/c/7", url.Values{"op": {"tag"}, "cible": {"Hors liste"}}); res.StatusCode != http.StatusOK {
		t.Errorf("sans creer : code %d", res.StatusCode)
	}
	if folders, _ = s.Folders(t.Context()); slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.Name == "Hors liste" }) {
		t.Error("sans creer, aucune étiquette n’est créée")
	}
	if res, _ = sendScript(t, h, "/ng/contacts/c/7/f/c1/action", "/ng/contacts/c/7", url.Values{"op": {"!tag"}, "cible": {"Hors liste"}}); res.StatusCode != http.StatusOK {
		t.Errorf("retirer : code %d", res.StatusCode)
	}
	// An address book that does not exist shows nothing.
	if res, _ = sendScript(t, h, "/ng/contacts/c/999/f/c1/action", "/ng/contacts/c/7", url.Values{"op": {"!tag"}, "cible": {"Clients VIP"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("carnet inconnu : code %d", res.StatusCode)
	}
	// Without a label, nothing is asked of the server.
	for _, op := range []string{"tag", "!tag"} {
		if res, _ = sendScript(t, h, "/ng/contacts/c/7/f/c1/action", "/ng/contacts/c/7", url.Values{"op": {op}}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s sans cible : code %d", op, res.StatusCode)
		}
	}
	// The directory is not labelled from here.
	if res, _ = sendScript(t, h, "/ng/contacts/c/gal/f/rh@exemple.fr/action", "/ng/contacts/c/gal", url.Values{"op": {"tag"}, "cible": {"Finance"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("annuaire : code %d", res.StatusCode)
	}
	// Without htmx, the browser goes back to the record.
	res, _ = sendForm(t, h, "/ng/contacts/c/7/f/c1/action", url.Values{"op": {"!tag"}, "cible": {"Clients VIP"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/contacts/c/7/f/c1" {
		t.Errorf("sans htmx : code %d, %q", res.StatusCode, res.Header.Get("Location"))
	}
	if got := namesTagsContact(t, s, "7", "c1"); len(got) != 0 {
		t.Errorf("sans htmx : %v", got)
	}
}

// Editing a record does not touch its labels; renaming or deleting a label follows on the records.
func TestContactTagsKept(t *testing.T) {
	s, h := serverAccount(t)
	res, _ := sendScript(t, h, "/ng/contacts/c/7/f/c5", "/ng/contacts/c/7", url.Values{"prenom": {"Sarah"}, "nom": {"Benali-Roux"}, "email": {"sarah.benali@exemple.fr"}})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("modifier : code %d", res.StatusCode)
	}
	if got := namesTagsContact(t, s, "7", "c5"); !slices.Equal(got, []string{"RH"}) {
		t.Errorf("après modification : %v", got)
	}
	if err := s.RenameTag(t.Context(), "t-rh", "Personnel"); err != nil {
		t.Fatal(err)
	}
	if got := namesTagsContact(t, s, "7", "c5"); !slices.Equal(got, []string{"Personnel"}) {
		t.Errorf("après renommage : %v", got)
	}
	if err := s.DeleteTag(t.Context(), "t-personnel"); err != nil {
		t.Fatal(err)
	}
	if got := namesTagsContact(t, s, "7", "c5"); len(got) != 0 {
		t.Errorf("après suppression : %v", got)
	}
}

// In the trash, a record shows its labels without offering to change them.
func TestContactTagsTrash(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.ActContact(t.Context(), "c5", mail.ContactTrash, ""); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/contacts/c/3/f/c5", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	if !strings.Contains(body, `data-tags="RH"`) || strings.Contains(body, "Retirer RH") || strings.Contains(body, "etiqueter-element") {
		t.Errorf("corbeille : %.1500q", body)
	}
}

// For a selection of conversations, the existing labels say what they did, and every choice says it
// acts from the list.
func TestTagsPaletteSelection(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=etiqueter&dossier=2&conv=1,2&liste=1&q=Fi", nil)
	if !strings.Contains(body, `&#34;cible&#34;:&#34;Finance&#34;,&#34;liste&#34;:&#34;1&#34;,&#34;op&#34;:&#34;tag&#34;`) || !strings.Contains(body, `data-annonce="Étiquettes mises à jour."`) {
		t.Errorf("sélection : %.2000q", body)
	}
	_, body = get(t, h, "/ng/palette?mode=etiqueter&dossier=2&conv=1,2&liste=1&tag=RH&q=RH", nil)
	if !strings.Contains(body, "Retirer « RH »") || !strings.Contains(body, `data-annonce="Étiquettes mises à jour."`) {
		t.Errorf("retirer, sélection : %.2000q", body)
	}
	_, body = get(t, h, "/ng/palette?mode=etiqueter&dossier=2&conv=1,2&liste=1&q=Neuve", nil)
	if !strings.Contains(body, `&#34;creer&#34;:&#34;1&#34;,&#34;liste&#34;:&#34;1&#34;`) || strings.Contains(body, "data-annonce") {
		t.Errorf("créer, sélection : %.2000q", body)
	}
}

// The palette labels the record whose action address it receives, and no other address.
func TestContactTagsPalette(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=etiqueter-element&adresse=/ng/contacts/c/7/f/c5/action&tag=RH", nil)
	for _, expected := range []string{"Étiqueter", "Retirer « RH »", `{&#34;cible&#34;:&#34;RH&#34;,&#34;op&#34;:&#34;!tag&#34;}`,
		`{&#34;cible&#34;:&#34;Finance&#34;,&#34;op&#34;:&#34;tag&#34;}`, `hx-post="/ng/contacts/c/7/f/c5/action"`, `hx-target="#lecture"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent : %.2000q", expected, body)
		}
	}
	if strings.Contains(body, `hx-swap="none"`) {
		t.Error("la fiche doit revenir dans la lecture")
	}
	_, body = get(t, h, "/ng/palette?mode=etiqueter-element&adresse=/ng/contacts/c/7/f/c5/action&tag=RH&q=Clients", nil)
	if !strings.Contains(body, "Créer l’étiquette « Clients »") || !strings.Contains(body, `&#34;creer&#34;:&#34;1&#34;`) {
		t.Errorf("créer : %.2000q", body)
	}
	// The search ignores case and accents; a name that exists in another case is not created again.
	_, body = get(t, h, "/ng/palette?mode=etiqueter-element&adresse=/ng/contacts/c/7/f/c5/action&q=fin", nil)
	if !strings.Contains(body, `&#34;cible&#34;:&#34;Finance&#34;`) || strings.Contains(body, "Planning") {
		t.Errorf("fin : %.2000q", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=etiqueter-element&adresse=/ng/contacts/c/7/f/c5/action&q=finance", nil); strings.Contains(body, "Créer") || !strings.Contains(body, `&#34;cible&#34;:&#34;Finance&#34;`) {
		t.Errorf("finance : %.2000q", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=etiqueter-element&adresse=/ng/contacts/c/7/f/c5/action&q=a/b", nil); !strings.Contains(body, "ni /") || strings.Contains(body, "Créer") {
		t.Errorf("nom refusé : %.2000q", body)
	}
	for _, address := range []string{"", "/ng/d/2/m/1/action", "/ng/contacts/c/7/f/c5", "/ng/contacts/c/7/f/../../../../d/2/m/1/action", "https://ailleurs.invalid/ng/contacts/c/7/f/c5/action"} {
		if res, _ := get(t, h, "/ng/palette?mode=etiqueter-element&adresse="+url.QueryEscape(address), nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q : code %d", address, res.StatusCode)
		}
	}
}

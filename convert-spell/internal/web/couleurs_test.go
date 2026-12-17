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
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	freeDot      = `<svg class="pastille" viewBox="0 0 1 1" preserveAspectRatio="none" aria-hidden="true"><rect width="1" height="1" fill="#3366ff"/></svg>`
	freeDotNamed = `<svg class="pastille" viewBox="0 0 1 1" preserveAspectRatio="none" role="img" aria-label="Finance"><title>Finance</title><rect width="1" height="1" fill="#3366ff"/></svg>`
)

// A label in a free color, set by another client, shows it as is wherever its dot is, and never as
// a text color: the page allows no inline style.
func TestTagFreeColor(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.FreeColorTag("t-finance", "#3366ff", "bleu"); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/d/2", nil)
	for _, expected := range []string{`data-depot-tag="Finance">` + freeDot, `data-tags="Finance"`, freeDotNamed} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent", expected)
		}
	}
	if strings.Contains(body, "style=") || strings.Contains(body, "c-orange\" title=\"Finance\"") {
		t.Error("ni style en ligne, ni l'ancienne couleur")
	}
	_, body = get(t, h, "/ng/d/2/m/2", map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, `<span class="chip">`+freeDot+`Finance`) {
		t.Errorf("fil : %.3000q", body)
	}
	for _, set := range []string{"", "Finance"} {
		if _, body = get(t, h, "/ng/palette?mode=etiqueter&dossier=2&conv=2&tag="+set, nil); !strings.Contains(body, `<span class="it-pastille" aria-hidden="true">`+freeDot+`</span>`) {
			t.Errorf("palette, posées %q : %.3000q", set, body)
		}
	}
	// A record carries the label as the account colors it.
	if err := s.ActContact(t.Context(), "c1", mail.ContactTag, "Finance"); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/contacts/c/7", nil); !strings.Contains(body, `<span id="pastilles-c1" class="pastilles">`+freeDotNamed+`</span>`) {
		t.Errorf("contacts : %.3000q", body)
	}
}

// Renaming a label does not rewrite its free color.
func TestTagRenameKeepsFreeColor(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.FreeColorTag("t-finance", "#3366ff", "bleu"); err != nil {
		t.Fatal(err)
	}
	res, _ := sendScript(t, h, "/ng/etiquettes/t-finance/renommer", "/ng/d/2", url.Values{"nom": {"Budget"}})
	if res.StatusCode >= 400 {
		t.Fatalf("renommer : code %d", res.StatusCode)
	}
	folders, err := s.Folders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.IsTag && f.Name == "Budget" })
	if i < 0 || folders[i].RGB != "#3366ff" || folders[i].Color != "bleu" {
		t.Fatalf("après renommage : %+v", folders)
	}
	budget := mail.Tag{Name: "Budget", Color: "bleu", RGB: "#3366ff"}
	if f, _ := s.Thread(t.Context(), "2", "2"); !slices.Contains(f.Tags, budget) || !slices.ContainsFunc(f.Messages, func(m mail.Message) bool { return slices.Contains(m.Tags, budget) }) {
		t.Errorf("sur la conversation et ses messages : %+v", f)
	}
	if _, body := get(t, h, "/ng/d/2", nil); !strings.Contains(body, `data-depot-tag="Budget">`+freeDot) {
		t.Errorf("colonne : %.200q", body)
	}
}

// freeCalendar is the demo whose main calendar has a free color, as another client may give it.
type freeCalendar struct{ *demo.Store }

func (f freeCalendar) Calendars(ctx context.Context) ([]mail.Folder, error) {
	l, err := f.Store.Calendars(ctx)
	for i := range l {
		if l[i].ID == mail.PrimaryCalendar {
			l[i].Color, l[i].RGB = "cyan", "#14b8a6"
		}
	}
	return l, err
}

// A calendar in a free color: its dot shows the color as is, its events' blocks the closest palette
// color, which they can show.
func TestCalendarFreeColor(t *testing.T) {
	_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return freeCalendar{s} })
	dot := `<svg class="pastille" viewBox="0 0 1 1" preserveAspectRatio="none" aria-hidden="true"><rect width="1" height="1" fill="#14b8a6"/></svg>`
	_, body := get(t, h, "/ng/agenda?vue=liste&d=2026-11-02", nil)
	if !strings.Contains(body, `aria-label="Afficher Agenda">`+dot) || !strings.Contains(body, `hx-target="#evenement-contenu">`+dot+`<span class="ag-ligne-heure">`) {
		t.Errorf("vue liste : %.4000q", body)
	}
	if _, body = get(t, h, "/ng/agenda?vue=semaine&d=2026-11-02", nil); !strings.Contains(body, `class="ev c-cyan`) || strings.Contains(body, "style=") {
		t.Errorf("semaine : %.4000q", body)
	}
}

// A malformed free color never reaches the page: the store keeps only #rrggbb (zimbra.tint), and the
// page escapes what it writes.
func TestFreeColorEscaped(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.FreeColorTag("t-finance", `#fff" onmouseover="x`, "bleu"); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/d/2", nil)
	if strings.Contains(body, `onmouseover="x`) || !strings.Contains(body, `fill="#fff&#34; onmouseover=&#34;x"`) {
		t.Errorf("%.200q", body)
	}
}

// A folder's color shows in its column, as a dot after its icon: as is when it is a free one. A
// folder without one shows none.
func TestFolderColorsInColumns(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2", nil)
	if !strings.Contains(body, `<span class="pastille c-vert" aria-hidden="true"></span><span class="nom">Projets</span>`) ||
		strings.Contains(body, `</svg><span class="pastille c-" aria-hidden="true"></span>`) {
		t.Errorf("courrier : %.200q", body)
	}
	_, body = get(t, h, "/ng/taches/l/15", nil)
	if !strings.Contains(body, `<rect width="1" height="1" fill="#14b8a6"/></svg><span class="nom">Maison</span>`) ||
		strings.Contains(body, `aria-hidden="true"></span><span class="nom">Tâches</span>`) {
		t.Errorf("tâches : %.200q", body)
	}
	if _, body = get(t, h, "/ng/contacts/c/7", nil); !strings.Contains(body, `<span class="pastille c-jaune" aria-hidden="true"></span><span class="nom">Contacts émis</span>`) {
		t.Errorf("contacts : %.200q", body)
	}
	if _, body = get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, `<span class="pastille c-orange" aria-hidden="true"></span><span class="nom">Contrats</span>`) {
		t.Errorf("fichiers : %.200q", body)
	}
}

// « Couleur… » is offered for what takes a color: a folder, a label, a calendar; not for Suivis,
// the trash or a shared folder's subfolder.
func TestColorOffered(t *testing.T) {
	_, h := serverAccount(t)
	for _, id := range []string{"257", "t-finance", "10", "2", "259", "16"} {
		if _, body := get(t, h, "/ng/palette?mode=dossier&dossier="+id, nil); !strings.Contains(body, `data-action="dossier-couleur" data-id="`+id+`"`) {
			t.Errorf("%s : « Couleur… » absent : %.1500q", id, body)
		}
	}
	for _, id := range []string{"flag", "3", "4"} {
		if _, body := get(t, h, "/ng/palette?mode=dossier&dossier="+id, nil); strings.Contains(body, "dossier-couleur") {
			t.Errorf("%s : « Couleur… » offert", id)
		}
	}
}

// A share's mount point is the account's: it takes a color; the owner's folders under it do not.
// A folder in the trash takes none either.
func TestColorShareAndTrash(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.Mount(t.Context(), shareReceived(t, s, "/")); err != nil {
		t.Fatal(err)
	}
	folders, _ := s.Folders(t.Context())
	link := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.Link })
	sub := slices.IndexFunc(folders, func(f mail.Folder) bool { return f.Share && !f.Link })
	if link < 0 || sub < 0 {
		t.Fatalf("partage monté : %+v", folders)
	}
	if res, _ := sendScript(t, h, "/ng/couleur/"+folders[link].ID, "/ng/d/2", url.Values{"couleur": {"rose"}}); res.StatusCode != http.StatusNoContent {
		t.Errorf("point de montage : code %d", res.StatusCode)
	}
	if res, _ := get(t, h, "/ng/palette?mode=couleur&dossier="+url.QueryEscape(folders[sub].ID), nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("sous-dossier du propriétaire : code %d", res.StatusCode)
	}
	if err := s.ActFolder(t.Context(), "257", mail.FolderTrash); err != nil {
		t.Fatal(err)
	}
	if res, _ := sendScript(t, h, "/ng/couleur/257", "/ng/d/2", url.Values{"couleur": {"bleu"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("dans la corbeille : code %d", res.StatusCode)
	}
}

// The palette offers Classic's colors, in its order and by its names; « Aucune » for a folder only.
func TestColorPalette(t *testing.T) {
	_, h := serverAccount(t)
	order := []string{"Bleu", "Cyan", "Vert", "Violet", "Rouge", "Jaune", "Rose", "Gris", "Orange"}
	positions := func(body string, names []string) bool {
		last := -1
		for _, n := range names {
			i := strings.Index(body, `<span class="it-titre">`+n+`</span>`)
			if i <= last {
				return false
			}
			last = i
		}
		return true
	}
	_, body := get(t, h, "/ng/palette?mode=couleur&dossier=257", nil)
	if !positions(body, append([]string{"Aucune"}, order...)) || !strings.Contains(body, `Couleur de « Projets »`) ||
		!strings.Contains(body, `hx-post="/ng/couleur/257" hx-vals="{&#34;couleur&#34;:&#34;rouge&#34;}" hx-swap="none"`) ||
		!strings.Contains(body, `<span class="it-titre">Vert</span></span>
  <span class="discret">actuelle</span>`) || strings.Count(body, "actuelle") != 1 {
		t.Errorf("dossier : %.4000q", body)
	}
	for _, id := range []string{"t-finance", "10"} {
		if _, body = get(t, h, "/ng/palette?mode=couleur&dossier="+id, nil); !positions(body, order) || strings.Contains(body, "Aucune") || strings.Count(body, "actuelle") != 1 {
			t.Errorf("%s : %.3000q", id, body)
		}
	}
	// A free color is no choice of the menu: none is current, and the title says it will be replaced.
	if _, body = get(t, h, "/ng/palette?mode=couleur&dossier=259", nil); strings.Contains(body, "actuelle") || !strings.Contains(body, "une couleur libre, que votre choix remplacera") {
		t.Errorf("couleur libre : %.3000q", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=couleur&dossier=257&q=ro", nil); !strings.Contains(body, "<mark>Ro</mark>uge") || !strings.Contains(body, "<mark>Ro</mark>se") || strings.Contains(body, "Bleu") {
		t.Errorf("filtre : %.3000q", body)
	}
	for _, id := range []string{"flag", "3", "inconnu", ""} {
		if res, _ := get(t, h, "/ng/palette?mode=couleur&dossier="+id, nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q : code %d", id, res.StatusCode)
		}
	}
}

// The color chosen is written, then the page comes back with it; a free color is replaced.
func TestColorWrite(t *testing.T) {
	s, h := serverAccount(t)
	color := func(id string) string {
		for _, read := range []func(context.Context) ([]mail.Folder, error){s.Folders, s.ListsTasks, s.Calendars, s.AddressBooks} {
			l, _ := read(t.Context())
			if i := slices.IndexFunc(l, func(f mail.Folder) bool { return f.ID == id }); i >= 0 {
				return l[i].Color + l[i].RGB
			}
		}
		return "?"
	}
	res, _ := sendScript(t, h, "/ng/couleur/257", "/ng/d/2", url.Values{"couleur": {"rouge"}})
	if res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/d/2" || color("257") != "rouge" {
		t.Fatalf("rouge : code %d, %q, %q", res.StatusCode, res.Header.Get("HX-Redirect"), color("257"))
	}
	if res, _ = sendScript(t, h, "/ng/couleur/257", "/ng/d/2", url.Values{"couleur": {""}}); res.StatusCode != http.StatusNoContent || color("257") != "" {
		t.Errorf("aucune : code %d, %q", res.StatusCode, color("257"))
	}
	if res, _ = sendScript(t, h, "/ng/couleur/259", "/ng/taches/l/259", url.Values{"couleur": {"jaune"}}); res.StatusCode != http.StatusNoContent || color("259") != "jaune" {
		t.Errorf("libre remplacée : code %d, %q", res.StatusCode, color("259"))
	}
	if res, _ = sendScript(t, h, "/ng/couleur/2", "/ng/d/2", url.Values{"couleur": {"violet"}}); res.StatusCode != http.StatusNoContent || color("2") != "violet" {
		t.Errorf("réception : code %d, %q", res.StatusCode, color("2"))
	}
	if _, body := get(t, h, "/ng/d/2", nil); !strings.Contains(body, `<span class="pastille c-violet" aria-hidden="true"></span><span class="nom">Boîte de réception</span>`) {
		t.Errorf("colonne : %.200q", body)
	}
	// A label's new color follows on what carries it, and replaces a free one.
	if err := s.FreeColorTag("t-finance", "#3366ff", "bleu"); err != nil {
		t.Fatal(err)
	}
	if res, _ = sendScript(t, h, "/ng/couleur/t-finance", "/ng/d/2", url.Values{"couleur": {"vert"}}); res.StatusCode != http.StatusNoContent || color("t-finance") != "vert" {
		t.Errorf("étiquette : code %d, %q", res.StatusCode, color("t-finance"))
	}
	if f, _ := s.Thread(t.Context(), "2", "2"); !slices.Contains(f.Tags, mail.Tag{Name: "Finance", Color: "vert"}) {
		t.Errorf("sur la conversation : %+v", f.Tags)
	}
	// Refused: no color for a label or a calendar, a name off the menu, what takes none, no token.
	for _, c := range []struct {
		id, color string
		code      int
	}{{"t-finance", "", http.StatusUnprocessableEntity}, {"10", "", http.StatusUnprocessableEntity}, {"257", "sarcelle", http.StatusBadRequest},
		{"257", "#ff0000", http.StatusBadRequest}, {"flag", "bleu", http.StatusUnprocessableEntity}, {"3", "bleu", http.StatusUnprocessableEntity},
		{"inconnu", "bleu", http.StatusNotFound}} {
		if res, _ := sendScript(t, h, "/ng/couleur/"+c.id, "/ng/d/2", url.Values{"couleur": {c.color}}); res.StatusCode != c.code {
			t.Errorf("%s %q : code %d, attendu %d", c.id, c.color, res.StatusCode, c.code)
		}
	}
	if color("t-finance") != "vert" || color("10") != "bleu" {
		t.Errorf("rien d'écrit : %q %q", color("t-finance"), color("10"))
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/couleur/257", nil, url.Values{"couleur": {"bleu"}}, nil); res.StatusCode != http.StatusForbidden || color("257") != "" {
		t.Errorf("sans jeton : code %d", res.StatusCode)
	}
}

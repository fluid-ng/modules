// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
)

func tagsOf(t *testing.T, s *demo.Store, conv string) string {
	t.Helper()
	f, err := s.Thread(t.Context(), conv, "2")
	if err != nil {
		t.Fatal(err)
	}
	return namesTags(f.Tags)
}

// The case from the screenshot: an account without a label, and no way to create one.
func TestPaletteTagWithoutTag(t *testing.T) {
	s, h := serverAccount(t)
	for _, id := range []string{"t-planning", "t-finance", "t-rh"} {
		if err := s.DeleteTag(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	_, body := get(t, h, "/ng/palette?mode=etiqueter&dossier=2&conv=3", nil)
	if !strings.Contains(body, "Tapez un nom pour en créer une") {
		t.Errorf("le vide doit dire quoi faire : %.300q", body)
	}
	_, body = get(t, h, "/ng/palette?mode=etiqueter&dossier=2&conv=3&q=Urgent", nil)
	if !strings.Contains(body, "Créer l’étiquette « Urgent »") {
		t.Fatalf("création attendue : %.300q", body)
	}
	res, body := sendScript(t, h, "/ng/d/2/m/3/action", "/ng/d/2/m/3", url.Values{"op": {"tag"}, "cible": {"Urgent"}, "creer": {"1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `data-tags="Urgent"`) || !strings.Contains(body, `hx-swap-oob="true"`) {
		t.Fatalf("code %d : %.300q", res.StatusCode, body)
	}
	if got := tagsOf(t, s, "3"); got != "Urgent" {
		t.Errorf("étiquettes : %q", got)
	}
	folders, _ := s.Folders(t.Context())
	if d := folders[len(folders)-1]; !d.IsTag || d.Name != "Urgent" || d.Color == "" {
		t.Errorf("l'étiquette doit exister sur le compte, en couleur : %+v", d)
	}
}

func TestSeveralTags(t *testing.T) {
	s, h := serverAccount(t)
	set := func(tag string) {
		t.Helper()
		if res, _ := sendScript(t, h, "/ng/d/2/m/3/action", "/ng/d/2/m/3", url.Values{"op": {"tag"}, "cible": {tag}}); res.StatusCode != http.StatusOK {
			t.Fatalf("code %d", res.StatusCode)
		}
	}
	set("Finance")
	set("Finance") // a second time does not double it
	if got := tagsOf(t, s, "3"); got != "RH,Finance" {
		t.Fatalf("étiquettes : %q", got)
	}
	_, body := get(t, h, "/ng/d/2/m/3", nil)
	for _, expected := range []string{`data-tags="RH,Finance"`, `aria-label="Retirer RH"`, `aria-label="Retirer Finance"`, `aria-label="Ajouter une étiquette (L)"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent", expected)
		}
	}
	_, body = get(t, h, "/ng/palette?mode=etiqueter&dossier=2&conv=3&tag=RH,Finance", nil)
	if !strings.Contains(body, "Retirer « RH »") || !strings.Contains(body, "Retirer « Finance »") || strings.Contains(body, "Retirer « Planning »") {
		t.Errorf("palette : %.500q", body)
	}
	res, body := sendScript(t, h, "/ng/d/2/m/3/action", "/ng/d/2/m/3", url.Values{"op": {"!tag"}, "cible": {"RH"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `data-tags="Finance"`) {
		t.Fatalf("retirer une étiquette : code %d, %.300q", res.StatusCode, body)
	}
	// Both views of the remaining label find it.
	if l, _ := s.List(t.Context(), "t-finance", "", 0, 10); len(l) != 2 {
		t.Errorf("vue Finance : %d conversations", len(l))
	}
	if l, _ := s.Search(t.Context(), "étiquette:finance", 10); len(l) != 2 {
		t.Errorf("recherche étiquette: %d conversations", len(l))
	}
}

func TestNameTagRefused(t *testing.T) {
	_, h := serverAccount(t)
	for name, pattern := range map[string]string{"   ": "Donnez un nom", "a,b": "virgule", "a/b": "virgule", strings.Repeat("é", 129): "trop long", "finance": "porte déjà"} {
		res, body := sendScript(t, h, "/ng/etiquettes", "/ng/d/2", url.Values{"nom": {name}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, pattern) {
			t.Errorf("%.20q : code %d, %q", name, res.StatusCode, body)
		}
	}
	// From the palette, the refusal goes out as an announcement rather than a page.
	res, body := sendScript(t, h, "/ng/d/2/m/3/action", "/ng/d/2/m/3", url.Values{"op": {"tag"}, "cible": {"a,b"}, "creer": {"1"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "virgule") {
		t.Errorf("code %d, %q", res.StatusCode, body)
	}
}

func TestRenameDeleteTag(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=dossier&dossier=t-rh", nil)
	if !strings.Contains(body, `data-action="etiquette-renommer"`) || !strings.Contains(body, `data-action="etiquette-supprimer"`) || !strings.Contains(body, `data-nom="RH"`) {
		t.Fatalf("palette : %.400q", body)
	}
	res, _ := sendScript(t, h, "/ng/etiquettes/t-rh/renommer", "/ng/d/t-rh", url.Values{"nom": {"Personnel"}})
	if res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/" {
		t.Fatalf("renommer : code %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	if got := tagsOf(t, s, "3"); got != "Personnel" {
		t.Errorf("le nouveau nom doit suivre sur les conversations : %q", got)
	}
	if res, body := sendScript(t, h, "/ng/etiquettes/t-personnel/renommer", "/ng/d/2", url.Values{"nom": {"Finance"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "porte déjà") {
		t.Errorf("nom pris : code %d, %q", res.StatusCode, body)
	}
	if res, _ := sendScript(t, h, "/ng/etiquettes/t-personnel/supprimer", "/ng/d/2", nil); res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/d/2" {
		t.Fatalf("supprimer : code %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	if got := tagsOf(t, s, "3"); got != "" {
		t.Errorf("l'étiquette doit avoir quitté ses conversations : %q", got)
	}
	if f, err := s.Thread(t.Context(), "3", "2"); err != nil || len(f.Messages) == 0 {
		t.Errorf("les messages restent : %v", err)
	}
	if res, _ := sendScript(t, h, "/ng/etiquettes/2/supprimer", "/ng/d/2", nil); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("un dossier n'est pas une étiquette : code %d", res.StatusCode)
	}
}

func TestSectionTagsAlwaysVisible(t *testing.T) {
	s, h := serverAccount(t)
	for _, id := range []string{"t-planning", "t-finance", "t-rh"} {
		_ = s.DeleteTag(t.Context(), id)
	}
	_, body := get(t, h, "/ng/d/2", nil)
	if !strings.Contains(body, `data-action="etiquette"`) {
		t.Error("sans étiquette, le + doit rester : c'est le seul moyen d'en créer depuis la colonne")
	}
}

// A name the server would refuse is reported in the palette, before losing what was typed.
func TestPaletteRefusesTagName(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?mode=etiqueter&dossier=2&conv=1&q="+url.QueryEscape("R&D/test"), nil)
	if strings.Contains(body, "Créer l’étiquette") || !strings.Contains(body, "ne peut contenir") {
		t.Errorf("%.400s", body)
	}
}

// A search without results is relaunched with Enter: a filter must not come first.
func TestPaletteWithoutResultOffersSearch(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?q=zzzqqq", nil)
	if i, j := strings.Index(body, "Rechercher « zzzqqq »"), strings.Index(body, "pièces jointes"); i < 0 || (j >= 0 && j < i) {
		t.Errorf("%d %d", i, j)
	}
}

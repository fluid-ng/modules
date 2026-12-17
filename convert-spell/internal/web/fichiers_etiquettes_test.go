// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func namesTagsFile(t *testing.T, s *demo.Store, id string) []string {
	t.Helper()
	f, err := s.File(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range f.Tags {
		out = append(out, x.Name)
	}
	return out
}

// A file shows its labels, in the list and on its record; they are set and removed there.
func TestFileTags(t *testing.T) {
	s, h := serverAccount(t)
	base := "/ng/fichiers/d/16/f/f2"
	_, body := get(t, h, base, map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	for _, expected := range []string{`id="element-etiquette"`, `data-tags="Finance"`, `aria-label="Retirer Finance"`,
		`data-palette="etiqueter-element" data-adresse="/ng/fichiers/d/16/f/f2/action" data-touche="l"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent : %.2000q", expected, body)
		}
	}
	if _, body = get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, `<span class="pastilles"><span class="pastille c-orange" title="Finance">`) {
		t.Errorf("liste : %.3000q", body)
	}
	res, body := postFrom(t, h, base+"/action", base, url.Values{"op": {"tag"}, "cible": {"RH"}})
	if res.StatusCode != http.StatusOK || !slices.Equal(namesTagsFile(t, s, "f2"), []string{"Finance", "RH"}) {
		t.Fatalf("étiqueter : code %d, %v", res.StatusCode, namesTagsFile(t, s, "f2"))
	}
	if !strings.Contains(body, `data-tags="Finance,RH"`) || !strings.Contains(body, `title="RH"><span class="masque">RH</span>`) ||
		!strings.Contains(res.Header.Get("HX-Trigger"), strconv.QuoteToASCII("Étiquette posée.")) {
		t.Errorf("réponse : %q %.2000q", res.Header.Get("HX-Trigger"), body)
	}
	res, _ = postFrom(t, h, base+"/action", base, url.Values{"op": {"!tag"}, "cible": {"Finance"}})
	if res.StatusCode != http.StatusOK || !slices.Equal(namesTagsFile(t, s, "f2"), []string{"RH"}) || !strings.Contains(res.Header.Get("HX-Trigger"), strconv.QuoteToASCII("Étiquette retirée.")) {
		t.Errorf("retirer : code %d, %v, %q", res.StatusCode, namesTagsFile(t, s, "f2"), res.Header.Get("HX-Trigger"))
	}
	res, _ = postFrom(t, h, base+"/action", base, url.Values{"op": {"tag"}, "cible": {"Contrats"}, "creer": {"1"}})
	if folders, _ := s.Folders(t.Context()); res.StatusCode != http.StatusOK || !slices.Equal(namesTagsFile(t, s, "f2"), []string{"RH", "Contrats"}) ||
		!slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.IsTag && f.Name == "Contrats" }) {
		t.Errorf("créer : code %d, %v", res.StatusCode, namesTagsFile(t, s, "f2"))
	}
	if res, body = postFrom(t, h, base+"/action", base, url.Values{"op": {"tag"}, "cible": {"a,b"}, "creer": {"1"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "virgule") {
		t.Errorf("nom refusé : code %d, %q", res.StatusCode, body)
	}
	for _, op := range []string{"tag", "!tag"} {
		if res, _ = postFrom(t, h, base+"/action", base, url.Values{"op": {op}}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s sans cible : code %d", op, res.StatusCode)
		}
	}
	// Renamed or deleted in the account, the label follows on the files.
	if err := s.RenameTag(t.Context(), "t-rh", "Personnel"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTag(t.Context(), "t-contrats"); err != nil {
		t.Fatal(err)
	}
	if got := namesTagsFile(t, s, "f2"); !slices.Equal(got, []string{"Personnel"}) {
		t.Errorf("après renommage et suppression : %v", got)
	}
	// In the trash, the labels are read, not offered.
	if err := s.TrashFile(t.Context(), "f2"); err != nil {
		t.Fatal(err)
	}
	if _, body = get(t, h, "/ng/fichiers/d/3/f/f2", map[string]string{"HX-Request": "true", "HX-Target": "lecture"}); !strings.Contains(body, `data-tags="Personnel"`) || strings.Contains(body, "etiqueter-element") || strings.Contains(body, "Retirer Personnel") {
		t.Errorf("corbeille : %.2000q", body)
	}
	// What the record does not offer, the handler refuses, before the server.
	for _, folder := range []string{"3", "999"} {
		page := "/ng/fichiers/d/" + folder + "/f/f2"
		res, body := postFrom(t, h, page+"/action", page, url.Values{"op": {"!tag"}, "cible": {"Personnel"}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Vous ne pouvez pas étiqueter ce fichier.") || !slices.Equal(namesTagsFile(t, s, "f2"), []string{"Personnel"}) {
			t.Errorf("dossier %s : code %d, %q", folder, res.StatusCode, body)
		}
	}
}

// The palette labels a file; its address has the exact form of the route.
func TestFileTagsPalette(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=etiqueter-element&adresse=/ng/fichiers/d/16/f/f2/action&tag=Finance", nil)
	if !strings.Contains(body, "Retirer « Finance »") || !strings.Contains(body, `hx-post="/ng/fichiers/d/16/f/f2/action"`) || !strings.Contains(body, `hx-target="#lecture"`) {
		t.Errorf("palette : %.2000q", body)
	}
	for _, address := range []string{"/ng/fichiers/d/16/action", "/ng/fichiers/d/16/f/f2/renommer", "/ng/fichiers/d/16/x/f/f2/action", "/ng/fichiers/f/f2/action"} {
		if res, _ := get(t, h, "/ng/palette?mode=etiqueter-element&adresse="+url.QueryEscape(address), nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q : code %d", address, res.StatusCode)
		}
	}
}

// readsFailing is the demo whose reads of an event and of the files' folders fail, as an
// unreachable server would.
type readsFailing struct{ *demo.Store }

func (readsFailing) Event(context.Context, string, string) (*mail.Event, error) {
	return nil, errors.New("GetMsg : panne")
}

func (readsFailing) FoldersFiles(context.Context) ([]mail.Folder, error) {
	return nil, errors.New("GetFolder : panne")
}

// When what the handler checks cannot be read, nothing is labelled.
func TestTagsGuardsUnreadable(t *testing.T) {
	s, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return readsFailing{s} })
	res, _ := sendScript(t, h, "/ng/agenda/e/ev2/etiquette?a=10", "/ng/agenda", url.Values{"op": {"tag"}, "cible": {"RH"}})
	if e, _ := s.Event(t.Context(), "ev2", ""); res.StatusCode != http.StatusInternalServerError || len(e.Tags) != 1 {
		t.Errorf("rendez-vous : code %d, %v", res.StatusCode, e.Tags)
	}
	res, _ = postFrom(t, h, "/ng/fichiers/d/16/f/f2/action", "/ng/fichiers/d/16/f/f2", url.Values{"op": {"tag"}, "cible": {"RH"}})
	if got := namesTagsFile(t, s, "f2"); res.StatusCode != http.StatusInternalServerError || !slices.Equal(got, []string{"Finance"}) {
		t.Errorf("fichier : code %d, %v", res.StatusCode, got)
	}
}

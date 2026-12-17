// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// postFrom posts an action as htmx does from the page shown at page: what is open there stays open.
func postFrom(t *testing.T, h http.Handler, target, page string, form url.Values) (*http.Response, string) {
	t.Helper()
	return submit(t, h, http.MethodPost, target, map[string]string{cookieCSRF: tokenTest}, form, map[string]string{
		"X-CSRF-Token": tokenTest, "X-Front": "1", "HX-Request": "true", "HX-Current-URL": "http://exemple.test" + page})
}

func namesTagsTask(t *testing.T, s *demo.Store, id string) []string {
	t.Helper()
	x, err := s.Task(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range x.Tags {
		out = append(out, e.Name)
	}
	return out
}

// A task shows its labels, in the list and on its record, and they are set and removed there.
func TestTaskTags(t *testing.T) {
	s, h := serverAccount(t)
	base := "/ng/taches/l/15/t/t1"
	_, body := get(t, h, base, map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	for _, expected := range []string{`id="element-etiquette"`, `data-tags="Finance"`, `aria-label="Retirer Finance"`,
		`data-palette="etiqueter-element" data-adresse="/ng/taches/l/15/t/t1/action" data-touche="l"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent : %.1500q", expected, body)
		}
	}
	if _, body = get(t, h, "/ng/taches/l/15", nil); !strings.Contains(body, `<span class="pastilles"><span class="pastille c-orange" title="Finance">`) {
		t.Errorf("liste : %.3000q", body)
	}
	res, body := postFrom(t, h, base+"/action", base, url.Values{"op": {"tag"}, "cible": {"RH"}})
	if res.StatusCode != http.StatusOK || !slices.Equal(namesTagsTask(t, s, "t1"), []string{"Finance", "RH"}) {
		t.Fatalf("étiqueter : code %d, %v", res.StatusCode, namesTagsTask(t, s, "t1"))
	}
	// The record comes back with its labels, and the list follows out of band.
	if !strings.Contains(body, `data-tags="Finance,RH"`) || !strings.Contains(body, `hx-swap-oob="innerHTML"`) || !strings.Contains(body, `title="RH"><span class="masque">RH</span>`) {
		t.Errorf("réponse : %.3000q", body)
	}
	if !strings.Contains(res.Header.Get("HX-Trigger"), strconv.QuoteToASCII("Étiquette posée.")) {
		t.Errorf("annonce : %q", res.Header.Get("HX-Trigger"))
	}
	res, _ = postFrom(t, h, base+"/action", base, url.Values{"op": {"!tag"}, "cible": {"Finance"}})
	if res.StatusCode != http.StatusOK || !slices.Equal(namesTagsTask(t, s, "t1"), []string{"RH"}) || !strings.Contains(res.Header.Get("HX-Trigger"), strconv.QuoteToASCII("Étiquette retirée.")) {
		t.Errorf("retirer : code %d, %v, %q", res.StatusCode, namesTagsTask(t, s, "t1"), res.Header.Get("HX-Trigger"))
	}
	// A name typed in the palette is created, then set.
	res, _ = postFrom(t, h, base+"/action", base, url.Values{"op": {"tag"}, "cible": {" Urgent "}, "creer": {"1"}})
	if folders, _ := s.Folders(t.Context()); res.StatusCode != http.StatusOK || !slices.Equal(namesTagsTask(t, s, "t1"), []string{"RH", "Urgent"}) ||
		!slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.IsTag && f.Name == "Urgent" }) {
		t.Errorf("créer : code %d, %v", res.StatusCode, namesTagsTask(t, s, "t1"))
	}
	if res, body = postFrom(t, h, base+"/action", base, url.Values{"op": {"tag"}, "cible": {"a:b"}, "creer": {"1"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ni :") {
		t.Errorf("nom refusé : code %d, %q", res.StatusCode, body)
	}
	for _, op := range []string{"tag", "!tag"} {
		if res, _ = postFrom(t, h, base+"/action", base, url.Values{"op": {op}}); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s sans cible : code %d", op, res.StatusCode)
		}
	}
	// Editing a task keeps its labels.
	if res, _ = postFrom(t, h, base, base, url.Values{"titre": {"Envoyer le bilan"}, "statut": {mail.StatusToDo}, "priorite": {mail.PriorityNormal}}); res.StatusCode >= 400 {
		t.Fatalf("modifier : code %d", res.StatusCode)
	}
	if x, _ := s.Task(t.Context(), "t1"); x.Title != "Envoyer le bilan" || !slices.Equal(namesTagsTask(t, s, "t1"), []string{"RH", "Urgent"}) {
		t.Errorf("après modification : %q, %v", x.Title, namesTagsTask(t, s, "t1"))
	}
	// Renamed or deleted in the account, the label follows on the tasks.
	if err := s.RenameTag(t.Context(), "t-rh", "Personnel"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTag(t.Context(), "t-urgent"); err != nil {
		t.Fatal(err)
	}
	if got := namesTagsTask(t, s, "t1"); !slices.Equal(got, []string{"Personnel"}) {
		t.Errorf("après renommage et suppression : %v", got)
	}
	// In the trash, the labels are read, not changed.
	if err := s.TrashTask(t.Context(), "t1"); err != nil {
		t.Fatal(err)
	}
	trashed := "/ng/taches/l/3/t/t1"
	if _, body = get(t, h, trashed, map[string]string{"HX-Request": "true", "HX-Target": "lecture"}); !strings.Contains(body, `data-tags="Personnel"`) || strings.Contains(body, "etiqueter-element") || strings.Contains(body, "Retirer Personnel") {
		t.Errorf("corbeille : %.1500q", body)
	}
	if res, _ = postFrom(t, h, trashed+"/action", trashed, url.Values{"op": {"!tag"}, "cible": {"Personnel"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("corbeille : code %d", res.StatusCode)
	}
}

// The palette labels a task as a record; any other address stays refused.
func TestTaskTagsPalette(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=etiqueter-element&adresse=/ng/taches/l/15/t/t1/action&tag=Finance", nil)
	if !strings.Contains(body, "Retirer « Finance »") || !strings.Contains(body, `hx-post="/ng/taches/l/15/t/t1/action"`) {
		t.Errorf("palette : %.2000q", body)
	}
	for _, address := range []string{"/ng/contacts/c/7/action", "/ng/taches/l/15/action", "/ng/taches/l/15/t/t1/modifier", "/ng/taches/l/15/t/t1/x/action",
		"/ng/taches/l/./t/t1/action", "/ng/taches/l/15/t/t1/actionx", "/ng/taches/l/15/x/t/t1/action", "/ng/contacts/c/7/x/f/c5/action", "/ng/taches/l/15/t//action", "/ng/agenda/a/10/e/1/action", "/ngx/taches/l/15/t/t1/action", "/taches/l/15/t/t1/action"} {
		if res, _ := get(t, h, "/ng/palette?mode=etiqueter-element&adresse="+url.QueryEscape(address), nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q : code %d", address, res.StatusCode)
		}
	}
}

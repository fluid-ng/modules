// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func namesTagsEvent(t *testing.T, s *demo.Store, id, occurrence string) []string {
	t.Helper()
	e, err := s.Event(t.Context(), id, occurrence)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range e.Tags {
		out = append(out, x.Name)
	}
	return out
}

// An event shows its labels in its dialog; they are set and removed there, and the record comes
// back as it was opened.
func TestEventTags(t *testing.T) {
	s, h := serverAccount(t)
	hx := map[string]string{"HX-Request": "true"}
	_, body := get(t, h, "/ng/agenda/e/ev2?a=10", hx)
	for _, expected := range []string{`id="element-etiquette"`, `data-tags="Planning"`, `aria-label="Retirer Planning"`,
		`hx-post="/ng/agenda/e/ev2/etiquette?a=10" hx-vals="{&#34;cible&#34;:&#34;Planning&#34;,&#34;op&#34;:&#34;!tag&#34;}" hx-target="#evenement-contenu"`,
		`data-palette="etiqueter-element" data-adresse="/ng/agenda/e/ev2/etiquette?a=10"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent : %.2000q", expected, body)
		}
	}
	// The list view shows its dots.
	if _, body = get(t, h, "/ng/agenda?vue=liste&d=2026-11-02", nil); !strings.Contains(body, `<span class="ag-ligne-titre">Revue du contrat</span><span class="pastilles"><span class="pastille c-bleu" title="Planning">`) {
		i := strings.Index(body, "Revue du contrat")
		t.Errorf("vue liste : %q", body[max(0, i-300):min(len(body), i+300)])
	}
	res, body := sendScript(t, h, "/ng/agenda/e/ev2/etiquette?a=10", "/ng/agenda", url.Values{"op": {"tag"}, "cible": {"Finance"}})
	if res.StatusCode != http.StatusOK || !slices.Equal(namesTagsEvent(t, s, "ev2", ""), []string{"Planning", "Finance"}) {
		t.Fatalf("étiqueter : code %d, %v", res.StatusCode, namesTagsEvent(t, s, "ev2", ""))
	}
	if !strings.Contains(body, "Revue du contrat") || !strings.Contains(body, `data-tags="Planning,Finance"`) || !strings.Contains(body, `hx-post="/ng/agenda/e/ev2/etiquette?a=10"`) {
		t.Errorf("la fiche revient comme ouverte : %.2000q", body)
	}
	res, _ = sendScript(t, h, "/ng/agenda/e/ev2/etiquette?a=10", "/ng/agenda", url.Values{"op": {"!tag"}, "cible": {"Planning"}})
	if res.StatusCode != http.StatusOK || !slices.Equal(namesTagsEvent(t, s, "ev2", ""), []string{"Finance"}) {
		t.Errorf("retirer : code %d, %v", res.StatusCode, namesTagsEvent(t, s, "ev2", ""))
	}
	res, _ = sendScript(t, h, "/ng/agenda/e/ev2/etiquette?a=10", "/ng/agenda", url.Values{"op": {"tag"}, "cible": {"Comité"}, "creer": {"1"}})
	if folders, _ := s.Folders(t.Context()); res.StatusCode != http.StatusOK || !slices.ContainsFunc(folders, func(f mail.Folder) bool { return f.IsTag && f.Name == "Comité" }) {
		t.Errorf("créer : code %d", res.StatusCode)
	}
	if res, body = sendScript(t, h, "/ng/agenda/e/ev2/etiquette?a=10", "/ng/agenda", url.Values{"op": {"tag"}, "cible": {`a"b`}, "creer": {"1"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("nom refusé : code %d, %q", res.StatusCode, body)
	}
	for _, form := range []url.Values{{"op": {"tag"}}, {"op": {"!tag"}}, {"op": {"move"}, "cible": {"Finance"}}, {"cible": {"Finance"}}} {
		if res, _ = sendScript(t, h, "/ng/agenda/e/ev2/etiquette?a=10", "/ng/agenda", form); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%v : code %d", form, res.StatusCode)
		}
	}
	if res, _ = submit(t, h, http.MethodPost, "/ng/agenda/e/ev2/etiquette?a=10", nil, url.Values{"op": {"!tag"}, "cible": {"Comité"}}, nil); res.StatusCode != http.StatusForbidden || !slices.Contains(namesTagsEvent(t, s, "ev2", ""), "Comité") {
		t.Errorf("sans jeton : code %d", res.StatusCode)
	}
	// Editing the event keeps its labels; renaming or deleting a label follows.
	// The form does not carry the labels.
	e, _ := s.Event(t.Context(), "ev2", "")
	e.Title, e.Tags = "Revue du contrat, suite", nil
	if err := s.EditEvent(t.Context(), *e); err != nil {
		t.Fatal(err)
	}
	if got := namesTagsEvent(t, s, "ev2", ""); !slices.Equal(got, []string{"Finance", "Comité"}) {
		t.Errorf("après modification : %v", got)
	}
	if err := s.RenameTag(t.Context(), "t-finance", "Budget"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTag(t.Context(), "t-comite"); err != nil {
		t.Fatal(err)
	}
	if got := namesTagsEvent(t, s, "ev2", ""); !slices.Equal(got, []string{"Budget"}) {
		t.Errorf("après renommage et suppression : %v", got)
	}
}

// demoFrom is the Monday before serverAccount's date, where the demo's week starts.
var demoFrom = time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)

// A date of a series shows the series' labels, even modified on its own.
func TestEventTagsOccurrence(t *testing.T) {
	s, _ := serverAccount(t)
	l, err := s.Events(t.Context(), []mail.Folder{{ID: "10"}}, demoFrom, demoFrom.AddDate(0, 0, 28))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(l, func(e mail.Event) bool { return e.ID == "ev1" && e.Occurrence != "" })
	if i < 0 {
		t.Fatal("une date de ev1 attendue")
	}
	date := l[i]
	date.Title = "Point d’équipe déplacé"
	if err := s.EditOccurrence(t.Context(), date); err != nil {
		t.Fatal(err)
	}
	if err := s.TagEvent(t.Context(), "ev1", "RH", true); err != nil {
		t.Fatal(err)
	}
	if got := namesTagsEvent(t, s, "ev1", date.Occurrence); !slices.Equal(got, []string{"RH"}) {
		t.Errorf("date modifiée : %v", got)
	}
	l, _ = s.Events(t.Context(), []mail.Folder{{ID: "10"}}, demoFrom, demoFrom.AddDate(0, 0, 28))
	for _, e := range l {
		if e.ID == "ev1" && (len(e.Tags) != 1 || e.Tags[0].Name != "RH") {
			t.Errorf("%s %s : %v", e.Title, e.Occurrence, e.Tags)
		}
	}
}

// Who only reads a calendar sees the labels without changing them; the palette sends the record
// back to its dialog.
func TestEventTagsReadOnlyAndPalette(t *testing.T) {
	s, h := serverAccount(t)
	share := shareReceived(t, s, "/Calendar")
	share.Rights = "r"
	if err := s.Mount(t.Context(), share); err != nil {
		t.Fatal(err)
	}
	calendars, _ := s.Calendars(t.Context())
	i := slices.IndexFunc(calendars, func(f mail.Folder) bool { return f.Share && f.Name == "Agenda (Direction)" })
	if i < 0 {
		t.Fatal("agenda partagé absent")
	}
	shared := share.IDOwner + ":700-701"
	if err := s.TagEvent(t.Context(), shared, "Finance", true); err == nil {
		t.Error("la démo refuse comme le serveur : lecture seule")
	}
	if _, body := get(t, h, "/ng/agenda/e/"+url.PathEscape(shared)+"?a="+calendars[i].ID, map[string]string{"HX-Request": "true"}); strings.Contains(body, "etiqueter-element") || !strings.Contains(body, "Comité de direction") {
		t.Errorf("agenda en lecture : %.2000q", body)
	}
	// What the record does not offer, the handler refuses, before the server.
	for _, a := range []string{calendars[i].ID, "999"} {
		res, body := sendScript(t, h, "/ng/agenda/e/"+url.PathEscape(shared)+"/etiquette?a="+a, "/ng/agenda", url.Values{"op": {"tag"}, "cible": {"Finance"}})
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Vous ne pouvez pas étiqueter ce rendez-vous.") {
			t.Errorf("a=%s : code %d, %q", a, res.StatusCode, body)
		}
	}
	if res, _ := sendScript(t, h, "/ng/agenda/e/inconnu/etiquette?a=10", "/ng/agenda", url.Values{"op": {"tag"}, "cible": {"Finance"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("événement inconnu : code %d", res.StatusCode)
	}
	// A calendar the account cannot write in, here unknown to it: the labels are only read.
	_, body := get(t, h, "/ng/agenda/e/ev2?a=999", map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, `data-tags="Planning"`) || strings.Contains(body, "etiqueter-element") || strings.Contains(body, "Retirer Planning") {
		t.Errorf("lecture seule : %.2000q", body)
	}
	if _, body = get(t, h, "/ng/agenda/e/ev6?a=999", map[string]string{"HX-Request": "true"}); strings.Contains(body, "element-etiquette") {
		t.Errorf("sans étiquette ni droit, rien : %.2000q", body)
	}
	_, body = get(t, h, "/ng/palette?mode=etiqueter-element&adresse="+url.QueryEscape("/ng/agenda/e/ev2/etiquette?a=10&o=20261103T130000Z%7C2")+"&tag=Planning", nil)
	if !strings.Contains(body, "Retirer « Planning »") || !strings.Contains(body, `hx-post="/ng/agenda/e/ev2/etiquette?a=10&amp;o=20261103T130000Z%7C2"`) || !strings.Contains(body, `hx-target="#evenement-contenu"`) || strings.Contains(body, `hx-target="#lecture"`) {
		t.Errorf("palette : %.2000q", body)
	}
	for _, address := range []string{"/ng/agenda/e/ev2/supprimer", "/ng/agenda/e/a/b/etiquette", "/ng/agenda/e/ev2/etiquette/x", "/ng/agenda/e/../e/ev2/etiquette", "/ng/agenda/e/ev2/etiquette?a=<x>",
		"/ng/agenda/e/ev2/etiquette?a=10#x", "/ng/agenda/e/ev2/etiquette?a=1?0", "/ng/agenda/e/ev2/etiquette?a=10/../x", "/ng/agenda/e/ev2/etiquette?a=1/0"} {
		if res, _ := get(t, h, "/ng/palette?mode=etiqueter-element&adresse="+url.QueryEscape(address), nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q : code %d", address, res.StatusCode)
		}
	}
}

// A share the account may not write, but whose events it may label (the core's right to write one's own values): the card offers the
// labels, the handler takes them, and the server keeps them.
func TestEventTagsOwnValuesRight(t *testing.T) {
	s, h := serverAccount(t)
	share := shareReceived(t, s, "/Calendar")
	share.Rights = "r" + mail.TagRight
	if err := s.Mount(t.Context(), share); err != nil {
		t.Fatal(err)
	}
	calendars, _ := s.Calendars(t.Context())
	i := slices.IndexFunc(calendars, func(f mail.Folder) bool { return f.Share && f.Name == "Agenda (Direction)" })
	if i < 0 {
		t.Fatal("agenda partagé absent")
	}
	shared := share.IDOwner + ":700-701"
	_, body := get(t, h, "/ng/agenda/e/"+url.PathEscape(shared)+"?a="+calendars[i].ID, map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, "etiqueter-element") || strings.Contains(body, "Modifier") {
		t.Errorf("le droit d'étiqueter sans écrire : %.2000q", body)
	}
	res, _ := sendScript(t, h, "/ng/agenda/e/"+url.PathEscape(shared)+"/etiquette?a="+calendars[i].ID, "/ng/agenda", url.Values{"op": {"tag"}, "cible": {"Finance"}})
	if res.StatusCode >= 400 {
		t.Errorf("étiqueter avec ce droit : code %d", res.StatusCode)
	}
	if got := namesTagsEvent(t, s, shared, ""); !slices.Contains(got, "Finance") {
		t.Errorf("étiquettes %v", got)
	}
}

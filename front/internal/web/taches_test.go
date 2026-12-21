// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestModuleTasks(t *testing.T) {
	h := server(t)
	res, _ := get(t, h, "/ng/taches", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d", res.StatusCode)
	}
	res, body := get(t, h, "/ng/taches/l/15", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, x := range []string{`class="module on" href="/ng/taches"`, "Envoyer le bilan du trimestre", "En retard", "Aujourd’hui", "Sans échéance", "Nouvelle tâche", "Ajouter une tâche"} {
		if !strings.Contains(body, x) {
			t.Errorf("%q absent", x)
		}
	}
	if strings.Contains(body, "Commander les badges") {
		t.Error("une tâche terminée ne reste pas dans À faire")
	}
	if strings.Contains(body, "ZgotmplZ") {
		t.Error("attribut refusé par le gabarit")
	}
	if _, body = get(t, h, "/ng/taches/l/15?f=faites", nil); !strings.Contains(body, "Commander les badges") || strings.Contains(body, "Rappeler Claire") {
		t.Errorf("filtre terminées : %.300s", body)
	}
	if res, _ = get(t, h, "/ng/taches/l/999", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("liste inconnue : %d", res.StatusCode)
	}
	// The lists do not enter the mail folders.
	if _, body = get(t, h, "/ng/d/2", nil); strings.Contains(body, "Maison") {
		t.Error("une liste de tâches dans le courrier")
	}
}

func TestAdditionQuickAndComplete(t *testing.T) {
	s, h := serverAccount(t)
	res, body := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", url.Values{"titre": {"  Acheter du café "}, "rapide": {"1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Acheter du café") || !strings.Contains(body, `hx-swap-oob="innerHTML"`) {
		t.Fatalf("%d %.300s", res.StatusCode, body)
	}
	if res, _ = sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", url.Values{"titre": {"  "}, "rapide": {"1"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("sans titre : %d", res.StatusCode)
	}
	l, _ := s.ListTasks(t.Context(), "15", mail.TasksToDo)
	i := slices.IndexFunc(l, func(x mail.Task) bool { return x.Title == "Acheter du café" })
	if i < 0 {
		t.Fatalf("%+v", l)
	}
	base := "/ng/taches/l/15/t/" + url.PathEscape(l[i].ID)
	if res, body = sendScript(t, h, base+"/action", "/ng/taches/l/15", url.Values{"op": {"terminer"}, "fait": {"1"}}); res.StatusCode != http.StatusOK || strings.Contains(body, "Acheter du café") {
		t.Fatalf("terminée, elle quitte À faire : %d %.300s", res.StatusCode, body)
	}
	f, _ := s.ListTasks(t.Context(), "15", mail.TasksDone)
	j := slices.IndexFunc(f, func(x mail.Task) bool { return x.Title == "Acheter du café" })
	if j < 0 || f[j].Progress != 100 || f[j].Finished.IsZero() {
		t.Fatalf("%+v", f)
	}
	if res, _ = sendScript(t, h, "/ng/taches/l/15/t/"+url.PathEscape(f[j].ID)+"/action", "/ng/taches/l/15", url.Values{"op": {"terminer"}, "fait": {"0"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	l, _ = s.ListTasks(t.Context(), "15", mail.TasksToDo)
	if i = slices.IndexFunc(l, func(x mail.Task) bool { return x.Title == "Acheter du café" }); i < 0 || l[i].Progress != 0 {
		t.Errorf("rouverte : %+v", l)
	}
}

func TestFormTask(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/taches/l/15/nouvelle", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	if !strings.Contains(body, `name="echeance"`) || strings.Contains(body, "<html") {
		t.Fatalf("%.300s", body)
	}
	good := func() url.Values {
		return url.Values{"titre": {"Rapport"}, "statut": {"NEED"}, "priorite": {"1"}, "avancement": {"20"}, "debut": {"2026-11-03"}, "echeance": {"2026-11-05"}, "liste": {"15"}, "lieu": {"Salle"}, "description": {"Notes"}, "prive": {"1"}}
	}
	for pattern, change := range map[string]func(url.Values){
		"titre à la tâche":        func(f url.Values) { f.Set("titre", " ") },
		"de 0 à 100":              func(f url.Values) { f.Set("avancement", "120") },
		"précéder le début":       func(f url.Values) { f.Set("echeance", "2026-11-01") },
		"sans elle":               func(f url.Values) { f.Del("echeance") },
		"dates ne sont pas":       func(f url.Values) { f.Set("debut", "demain") },
		"choix n’est pas reconnu": func(f url.Values) { f.Set("statut", "XXX") },
	} {
		f := good()
		change(f)
		if _, body := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", f); !strings.Contains(body, pattern) || !strings.Contains(body, `name="titre"`) {
			t.Errorf("%s : %.300s", pattern, body)
		}
	}
	res, body := sendScript(t, h, "/ng/taches/l/15", "/ng/taches/l/15", good())
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "fiche-tache") || !strings.Contains(res.Header.Get("HX-Push-Url"), "/t/") {
		t.Fatalf("%d %v %.300s", res.StatusCode, res.Header, body)
	}
	l, _ := s.ListTasks(t.Context(), "15", mail.TasksToDo)
	i := slices.IndexFunc(l, func(x mail.Task) bool { return x.Title == "Rapport" })
	if i < 0 || !l[i].Private || l[i].Location != "Salle" || l[i].Deadline.Format("2006-01-02") != "2026-11-05" {
		t.Fatalf("%+v", l)
	}
	base := "/ng/taches/l/15/t/" + url.PathEscape(l[i].ID)
	if _, body = get(t, h, base+"/modifier", map[string]string{"HX-Request": "true", "HX-Target": "lecture"}); !strings.Contains(body, `value="2026-11-05"`) || !strings.Contains(body, `<option value="1" selected`) {
		t.Errorf("%.600s", body)
	}
	// At 100 %, it is finished; and it changes list if asked.
	f := good()
	f.Set("avancement", "100")
	f.Set("liste", "259")
	if res, _ = sendScript(t, h, base, base, f); !strings.Contains(res.Header.Get("HX-Redirect"), "/l/259/t/") {
		t.Fatalf("tout l'écran suit la nouvelle liste : %d %v", res.StatusCode, res.Header)
	}
	m, _ := s.ListTasks(t.Context(), "259", mail.TasksAll)
	if i = slices.IndexFunc(m, func(x mail.Task) bool { return x.Title == "Rapport" }); i < 0 || !m[i].Done() {
		t.Errorf("%+v", m)
	}
}

func TestTrashOfTasks(t *testing.T) {
	s, h := serverAccount(t)
	l, _ := s.ListTasks(t.Context(), "15", mail.TasksToDo)
	id := l[0].ID
	base := "/ng/taches/l/15/t/" + url.PathEscape(id)
	res, body := sendScript(t, h, base+"/action", base, url.Values{"op": {"trash"}})
	if res.StatusCode != http.StatusOK || strings.Contains(body, l[0].Title) {
		t.Fatalf("%d %.300s", res.StatusCode, body)
	}
	if _, body = get(t, h, "/ng/taches/l/3", nil); !strings.Contains(body, l[0].Title) || strings.Contains(body, "Ajouter une tâche") {
		t.Errorf("corbeille : %.300s", body)
	}
	trashed := "/ng/taches/l/3/t/" + url.PathEscape(id)
	if _, body = get(t, h, trashed, nil); !strings.Contains(body, "Restaurer") || strings.Contains(body, `data-touche="t"`) {
		t.Errorf("fiche à la corbeille : %.300s", body)
	}
	if res, _ = sendScript(t, h, trashed+"/action", trashed, url.Values{"op": {"terminer"}, "fait": {"1"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("à la corbeille, on restaure d'abord : %d", res.StatusCode)
	}
	if res, _ = sendScript(t, h, trashed+"/action", trashed, url.Values{"op": {"restaurer"}}); res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	if x, _ := s.Task(t.Context(), id); x.ListID != mail.TaskList {
		t.Errorf("%+v", x)
	}
	if res, _ = sendScript(t, h, base+"/action", base, url.Values{"op": {"move"}, "cible": {"999"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("liste inconnue : %d", res.StatusCode)
	}
}

func TestListsOfTasksAsOfFolders(t *testing.T) {
	s, h := serverAccount(t)
	if res, body := sendScript(t, h, "/ng/taches/listes", "/ng/taches/l/15", url.Values{"nom": {"Courses"}}); res.StatusCode >= 400 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	l, _ := s.ListsTasks(t.Context())
	i := slices.IndexFunc(l, func(f mail.Folder) bool { return f.Name == "Courses" })
	if i < 0 {
		t.Fatalf("%+v", l)
	}
	if _, body := get(t, h, "/ng/palette?mode=dossier&dossier="+l[i].ID, nil); !strings.Contains(body, "Renommer") || !strings.Contains(body, "Partager…") {
		t.Errorf("%.400s", body)
	}
	if _, body := get(t, h, "/ng/palette?mode=dossier&dossier=15", nil); strings.Contains(body, "Renommer") || !strings.Contains(body, "Partager…") {
		t.Errorf("la liste principale se partage, sans se renommer : %.400s", body)
	}
	if _, body := get(t, h, "/ng/palette?mode=listes&dossier=15&adresse="+url.QueryEscape("/ng/taches/l/15/t/t1/action"), nil); !strings.Contains(body, "Maison") || strings.Contains(body, ">Tâches<") {
		t.Errorf("%.400s", body)
	}
	if res, _ := get(t, h, "/ng/palette?mode=listes&dossier=15&adresse="+url.QueryEscape("https://piege.example/"), nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("adresse externe : %d", res.StatusCode)
	}
}

func TestGroupsOfTasks(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 11, 5, 15, 0, 0, 0, loc) // a Thursday
	j := func(n int) time.Time { return time.Date(2026, 11, 5+n, 0, 0, 0, 0, loc) }
	g := groupTasks(french, []mail.Task{{Title: "dimanche", Deadline: j(3)}, {Title: "lundi", Deadline: j(4)}, {Title: "sans"}, {Title: "hier", Deadline: j(-1)},
		{Title: "b", Deadline: j(0)}, {Title: "a", Deadline: j(0), Priority: "1"}, {Title: "demain", Deadline: j(1)}, {Title: "faite", Deadline: j(0), Status: mail.StatusDone}}, mail.TasksAll, mail.OrderTasksUsual, now, loc)
	var says []string
	for _, x := range g {
		says = append(says, x.Title+":")
		for _, t := range x.Tasks {
			says = append(says, t.Title)
		}
	}
	expected := "En retard: hier Aujourd’hui: a b Demain: demain Cette semaine: dimanche Plus tard: lundi Sans échéance: sans Terminées: faite"
	if s := strings.Join(says, " "); s != expected {
		t.Errorf("%s", s)
	}
}

func TestWhenTask(t *testing.T) {
	v := TasksView{L: french, Loc: time.UTC, Now: time.Date(2026, 11, 5, 23, 30, 0, 0, time.UTC)}
	for n, expected := range map[int]string{0: "Aujourd’hui", 1: "Demain", -1: "Hier", 2: "sam. 7", 30: "5 décembre", -3: "2 novembre"} {
		if q := v.WhenTask(time.Date(2026, 11, 5+n, 0, 0, 0, 0, time.UTC)); q != expected {
			t.Errorf("%d : %s", n, q)
		}
	}
	if q := v.WhenTask(time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)); q != "3 janvier 2027" {
		t.Errorf("%s", q)
	}
}

// In a share without the right to delete, a task can be edited but not removed.
func TestCanRemove(t *testing.T) {
	reading := TasksView{List: mail.Folder{ID: "290", Share: true, Rights: "rwi"}}
	write := TasksView{List: mail.Folder{ID: "290", Share: true, Rights: "rwidx"}}
	if !reading.Editable() || reading.CanRemove() || !write.CanRemove() {
		t.Errorf("%v %v %v", reading.Editable(), reading.CanRemove(), write.CanRemove())
	}
}

func TestTaskFromMail(t *testing.T) {
	h := server(t)
	_, body := get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2", nil)
	if !strings.Contains(body, `href="/ng/taches/l/15/nouvelle?fil=2&amp;conv=2"`) {
		t.Fatalf("action absente :\n%s", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=plus&dossier=2&conv=2,3", nil); strings.Contains(body, "Créer une tâche") {
		t.Error("une sélection n'a pas de mail d'où partir")
	}
	if _, body = get(t, h, "/ng/d/2/m/2", nil); !strings.Contains(body, `data-touche="t"`) {
		t.Error("la touche T ne mène nulle part")
	}
	_, body = get(t, h, "/ng/taches/l/15/nouvelle?fil=2&conv=2", nil)
	for _, x := range []string{`value="Facture d’octobre à valider"`, "De : Comptabilité &lt;compta@exemple.fr&gt;", "Objet : Facture d’octobre à valider",
		`<a class="btn" href="/ng/d/2/m/2" data-annuler-form>`} {
		if !strings.Contains(body, x) {
			t.Errorf("%q absent :\n%s", x, body)
		}
	}
	if res, _ := get(t, h, "/ng/taches/l/15/nouvelle?fil=2&conv=99999", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("conversation inconnue : %d", res.StatusCode)
	}
}

func TestBareSubject(t *testing.T) {
	for in, want := range map[string]string{
		"Facture":             "Facture",
		"Re: Tr: Facture":     "Facture",
		"  FWD:  RE: Facture": "Facture",
		"Retour de congés":    "Retour de congés",
		"Re:":                 "",
	} {
		if got := bareSubject(in); got != want {
			t.Errorf("%q : %q", in, got)
		}
	}
	if got := bareSubject(strings.Repeat("é", 300)); utf8.RuneCountInString(got) != 255 {
		t.Errorf("%d caractères", utf8.RuneCountInString(got))
	}
}

func TestMailNotesSkipsQuoteAndStyle(t *testing.T) {
	m := &mail.Message{From: "Qonto", Email: "a@exemple.fr", Subject: "Relevé", Date: time.Date(2026, 11, 4, 9, 15, 0, 0, time.UTC),
		HTML: `<style>p{color:red}</style><p>Votre relevé est prêt.</p><blockquote>Ancien message</blockquote>`}
	got := mailNotes(french, m)
	if !strings.HasPrefix(got, "De : Qonto <a@exemple.fr>\nDate : 4 novembre 2026 à 09:15\nObjet : Relevé\n\nVotre relevé est prêt.") {
		t.Errorf("%q", got)
	}
	if strings.Contains(got, "Ancien") || strings.Contains(got, "color") {
		t.Errorf("%q", got)
	}
}

// The refusals and announcements of Tasks read in English too.
func TestTasksInEnglish(t *testing.T) {
	noOtherwise(t)
	h := server(t)
	_, body := get(t, h, "/ng/taches", map[string]string{"Accept-Language": "en"})
	if body == "" {
		t.Fatal("empty page")
	}
	if got := english.Tf("%d tasks moved to the trash of their owner.", 2); got != "2 tasks moved to the trash of their owner." {
		t.Errorf("%q", got)
	}
	if got := french.Tf("%d tasks moved to the trash of their owner.", 2); got != "2 tâches mises à la corbeille de son propriétaire." {
		t.Errorf("%q", got)
	}
}

// readOnlyLists gives the task lists as shared with the right to read only.
type readOnlyLists struct{ mail.Store }

func (r readOnlyLists) ListsTasks(ctx context.Context) ([]mail.Folder, error) {
	ls, err := r.Store.ListsTasks(ctx)
	for i := range ls {
		ls[i].Share, ls[i].Rights = true, "r"
	}
	return ls, err
}

// A form refused to a GET is not a 422 (RFC 9110, 15.5.21: the request has no content to process): not being allowed to add a task
// here is a 403, in the same words.
func TestNewTaskInAReadOnlyListIsForbiddenNotUnprocessable(t *testing.T) {
	h := serverWith(t, readOnlyLists{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))})
	res, body := get(t, h, "/ng/taches/l/15/nouvelle", nil)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(body, "ajouter") {
		t.Errorf("nouvelle tâche, liste en lecture seule : %d %.200s", res.StatusCode, body)
	}
	l, _ := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)).ListTasks(context.Background(), "15", mail.TasksToDo)
	if len(l) == 0 {
		t.Fatal("no task in the list")
	}
	if res, body = get(t, h, "/ng/taches/l/15/t/"+url.PathEscape(l[0].ID)+"/modifier", nil); res.StatusCode != http.StatusForbidden || !strings.Contains(body, "modifier") {
		t.Errorf("modifier une tâche, liste en lecture seule : %d %.200s", res.StatusCode, body)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestCalendarViews(t *testing.T) {
	_, h := serverAccount(t)
	monday := "2026-11-02" // the week of the test date does not count: each view must render
	for mode, expected := range map[string]string{"semaine": "2 – 8 novembre 2026", "jour": "Lundi 2 novembre 2026", "mois": "Novembre 2026", "liste": "Dès le 2 novembre 2026"} {
		res, body := get(t, h, "/ng/agenda?vue="+mode+"&d="+monday, nil)
		if res.StatusCode != http.StatusOK || !strings.Contains(body, expected) {
			t.Errorf("%s : code %d, %q absent", mode, res.StatusCode, expected)
		}
		for _, x := range []string{`class="module on" href="/ng/agenda"`, `id="evenement"`, "agenda.js", "Nouvel événement", "ZgotmplZ"} {
			if strings.Contains(body, x) == (x == "ZgotmplZ") {
				t.Errorf("%s : %q", mode, x)
			}
		}
	}
	if res, _ := get(t, h, "/ng/agenda?vue=nimporte&d=pas-une-date", nil); res.StatusCode != http.StatusOK {
		t.Errorf("paramètres fantaisistes : code %d", res.StatusCode)
	}
}

func TestMarker(t *testing.T) {
	d := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC) // a Friday, straddling two years
	start, end, before, after, title := marker(french, "semaine", d, mail.DefaultCalendarPrefs())
	if start.Format("2006-01-02") != "2026-12-28" || end.Format("2006-01-02") != "2027-01-04" || title != "28 décembre – 3 janvier 2027" {
		t.Errorf("%v %v %q", start, end, title)
	}
	if before.Format("2006-01-02") != "2026-12-21" || after.Format("2006-01-02") != "2027-01-04" {
		t.Errorf("voisines : %v %v", before, after)
	}
	// The work week: the week's bounds, the title of its worked days; a single one, in words.
	p := mail.DefaultCalendarPrefs()
	if start, end, _, _, title = marker(french, "travail", d, p); start.Format("2006-01-02") != "2026-12-28" || end.Format("2006-01-02") != "2027-01-04" || title != "28 décembre – 1er janvier 2027" {
		t.Errorf("semaine de travail : %v %v %q", start, end, title)
	}
	p.Work = [7]mail.WorkDay{time.Wednesday: {On: true, Start: 480, End: 600}}
	if _, _, _, _, title = marker(french, "travail", d, p); title != "Mercredi 30 décembre 2026" {
		t.Errorf("un seul jour : %q", title)
	}
	start, end, before, after, title = marker(french, "mois", time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC), mail.DefaultCalendarPrefs())
	if title != "Août 2026" || start.Weekday() != time.Monday || end.Weekday() != time.Monday || before.Month() != time.July || after.Month() != time.September {
		t.Errorf("le 31 août ne doit pas sauter septembre : %v %v %v %v %q", start, end, before, after, title)
	}
}

func TestClockChange(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip(err)
	}
	start, end, _, _, _ := marker(french, "semaine", time.Date(2026, 10, 25, 12, 0, 0, 0, paris), mail.DefaultCalendarPrefs())
	if start.Weekday() != time.Monday || start.Hour() != 0 || end.Hour() != 0 || !end.Equal(time.Date(2026, 10, 26, 0, 0, 0, 0, paris)) {
		t.Errorf("une semaine de 169 heures reste une semaine : %v %v", start, end)
	}
}

func TestColumns(t *testing.T) {
	l := []EventView{{Minute: 600, Duration: 60}, {Minute: 630, Duration: 60}, {Minute: 660, Duration: 60}, {Minute: 800, Duration: 30}}
	columns(l)
	if l[0].Col != 0 || l[1].Col != 1 || l[2].Col != 0 || l[0].Cols != 2 || l[2].Cols != 2 {
		t.Errorf("chevauchements : %+v", l)
	}
	if l[3].Col != 0 || l[3].Cols != 1 {
		t.Errorf("seul sur son créneau : %+v", l[3])
	}
}

func TestDistributeOnSeveralDays(t *testing.T) {
	j1 := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	days := []*DayView{{Date: j1}, {Date: j1.AddDate(0, 0, 1)}, {Date: j1.AddDate(0, 0, 2)}}
	evs := []mail.Event{
		{ID: "a", WholeDay: true, Start: j1.AddDate(0, 0, 1), End: j1.AddDate(0, 0, 3)},
		{ID: "b", Start: j1.Add(22 * time.Hour), End: j1.Add(26 * time.Hour)},
		{ID: "c", Start: j1.Add(-time.Hour), End: j1}, // ends at midnight: nothing that day
	}
	distribute(evs, days, nil, time.UTC)
	if len(days[0].AllDay) != 0 || len(days[1].AllDay) != 1 || len(days[2].AllDay) != 1 {
		t.Errorf("journées : %d %d %d", len(days[0].AllDay), len(days[1].AllDay), len(days[2].AllDay))
	}
	if len(days[0].Timed) != 1 || days[0].Timed[0].Minute != 22*60 || days[0].Timed[0].Duration != 120 {
		t.Errorf("fin de soirée : %+v", days[0].Timed)
	}
	if len(days[1].Timed) != 1 || days[1].Timed[0].Minute != 0 || !days[1].Timed[0].Continued {
		t.Errorf("suite de nuit : %+v", days[1].Timed)
	}
}

func eventDemo(t *testing.T, s *demo.Store, title string) mail.Event {
	t.Helper()
	calendars, _ := s.Calendars(t.Context())
	l, err := s.Events(t.Context(), calendars, time.Now().AddDate(0, 0, -60), time.Now().AddDate(0, 0, 60))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range l {
		if e.Title == title {
			return e
		}
	}
	t.Fatalf("événement %q absent", title)
	return mail.Event{}
}

func formEvent(title string) url.Values {
	return url.Values{"titre": {title}, "agenda": {"10"}, "datedebut": {"2030-03-05"}, "heuredebut": {"10:00"}, "datefin": {"2030-03-05"}, "heurefin": {"11:00"}, "dispo": {"B"}, "rappel": {"15"}}
}

func TestCreateEvent(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/agenda/nouveau?debut=2030-03-05T14:00&fin=2030-03-05T15:30", map[string]string{"HX-Request": "true"})
	for _, x := range []string{`value="2030-03-05"`, `value="14:00"`, `value="15:30"`, "Nouvel événement"} {
		if !strings.Contains(body, x) {
			t.Errorf("%q absent du formulaire", x)
		}
	}
	form := formEvent("Comité")
	form.Set("participants", "Claire Martin <claire.martin@exemple.fr>\n\"Roux, Julien\" <julien.roux@exemple.fr>")
	form.Set("frequence", "WEE")
	res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda?vue=mois&d=2030-03-01", form)
	if res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/agenda?vue=mois&d=2030-03-01" {
		t.Fatalf("code %d, %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	calendars, _ := s.Calendars(t.Context())
	l, _ := s.Events(t.Context(), calendars, time.Date(2030, 3, 1, 0, 0, 0, 0, time.Local), time.Date(2030, 3, 31, 0, 0, 0, 0, time.Local))
	var n int
	var e mail.Event
	for _, x := range l {
		if x.Title == "Comité" {
			n, e = n+1, x
		}
	}
	if n != 4 {
		t.Errorf("une récurrence hebdomadaire en mars : %d occurrences", n)
	}
	if len(e.Participants) != 2 || e.Participants[1].Name != "Roux, Julien" || e.OrganizerEmail != "camille.bernard@exemple.fr" {
		t.Errorf("%+v", e)
	}
}

func TestEventRefused(t *testing.T) {
	_, h := serverAccount(t)
	for name, c := range map[string]struct {
		lookupKey, val, pattern string
	}{
		"titre":   {"titre", "  ", "Donnez un titre"},
		"date":    {"datedebut", "31/02", "pas valides"},
		"ordre":   {"heurefin", "09:00", "après le début"},
		"adresse": {"participants", "pas une adresse", "pas valide"},
		"choix":   {"frequence", "XXX", "pas reconnu"},
	} {
		f := formEvent("Essai")
		f.Set(c.lookupKey, c.val)
		res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", f)
		if res.StatusCode != http.StatusOK || !strings.Contains(body, c.pattern) || !strings.Contains(body, `class="erreur"`) || !strings.Contains(body, `<option value="10"`) {
			t.Errorf("%s : code %d, %.200q", name, res.StatusCode, body)
		}
	}
	// An all-day event can start and end on the same day.
	f := formEvent("Férié")
	f.Set("jourentier", "1")
	f.Set("heurefin", "")
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", f); res.StatusCode != http.StatusNoContent {
		t.Errorf("journée entière : code %d", res.StatusCode)
	}
}

func TestCardAndSeries(t *testing.T) {
	s, h := serverAccount(t)
	e := eventDemo(t, s, "Point d’équipe")
	if e.Occurrence == "" {
		t.Fatal("une série a des occurrences")
	}
	link := "/ng/agenda/e/" + e.ID + "?a=10&o=" + e.Occurrence + "&s=" + strconv.FormatInt(e.Start.UnixMilli(), 10) + "&f=" + strconv.FormatInt(e.End.UnixMilli(), 10)
	_, body := get(t, h, link, map[string]string{"HX-Request": "true"})
	for _, x := range []string{"Point d’équipe", "Salle Monet", "Chaque semaine", "Claire Martin", "Accepté", "Supprimer cette date", "Modifier la série", "Modifier cette date"} {
		if !strings.Contains(body, x) {
			t.Errorf("%q absent de la fiche", x)
		}
	}
	// Modifying a date leaves the series intact.
	f := formEvent("Point exceptionnel")
	f.Set("occurrence", e.Occurrence)
	f.Set("datedebut", e.Start.Format("2006-01-02"))
	f.Set("datefin", e.Start.Format("2006-01-02"))
	if res, _ := sendScript(t, h, "/ng/agenda/e/"+e.ID, "/ng/agenda", f); res.StatusCode != http.StatusNoContent {
		t.Fatalf("exception : code %d", res.StatusCode)
	}
	eventDemo(t, s, "Point exceptionnel")
	eventDemo(t, s, "Point d’équipe")
	// Deleting a date does not take the others along.
	other := eventDemo(t, s, "Point d’équipe")
	if res, _ := sendScript(t, h, "/ng/agenda/e/"+e.ID+"/supprimer", "/ng/agenda", url.Values{"o": {other.Occurrence}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("supprimer une date : code %d", res.StatusCode)
	}
	if eventDemo(t, s, "Point d’équipe").Occurrence == other.Occurrence {
		t.Error("l'occurrence supprimée doit avoir disparu")
	}
	if res, _ := sendScript(t, h, "/ng/agenda/e/"+e.ID+"/supprimer", "/ng/agenda", url.Values{}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("supprimer la série : code %d", res.StatusCode)
	}
	if _, err := s.Event(t.Context(), e.ID, ""); err == nil {
		t.Error("la série doit avoir disparu")
	}
}

func TestMoveEvent(t *testing.T) {
	s, h := serverAccount(t)
	e := eventDemo(t, s, "Revue du contrat")
	start := e.Start.Add(26 * time.Hour)
	form := url.Values{"debut": {strconv.FormatInt(start.UnixMilli(), 10)}, "fin": {strconv.FormatInt(start.Add(30*time.Minute).UnixMilli(), 10)}}
	if res, _ := sendScript(t, h, "/ng/agenda/e/"+e.ID+"/horaire", "/ng/agenda?vue=semaine", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("code %d", res.StatusCode)
	}
	if x := eventDemo(t, s, "Revue du contrat"); !x.Start.Equal(start) || x.End.Sub(x.Start) != 30*time.Minute || x.Location != "Visio" {
		t.Errorf("%+v", x)
	}
	if res, _ := sendScript(t, h, "/ng/agenda/e/"+e.ID+"/horaire", "/ng/agenda", url.Values{"debut": {"10"}, "fin": {"5"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("créneau à l'envers : code %d", res.StatusCode)
	}
}

func TestInvitationInMessage(t *testing.T) {
	s, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2/m/8", nil)
	for _, x := range []string{`class="invitation"`, "Réunion de rentrée", "Grande salle", "Accepter", "Voir dans l’agenda"} {
		if !strings.Contains(body, x) {
			t.Errorf("%q absent", x)
		}
	}
	// Replying files the mail: it leaves the inbox, and the pane moves on to the next one.
	res, body := sendScript(t, h, "/ng/d/2/m/8/msg/8/invitation", "/ng/d/2/m/8", url.Values{"verbe": {"ACCEPT"}})
	if res.StatusCode != http.StatusOK || strings.Contains(body, "<html") || res.Header.Get("HX-Retarget") != "#lecture" || res.Header.Get("HX-Reswap") != "innerHTML" {
		t.Fatalf("code %d, %v : %.200q", res.StatusCode, res.Header, body)
	}
	if !strings.Contains(res.Header.Get("HX-Push-Url"), "/ng/d/2") || strings.Contains(res.Header.Get("HX-Push-Url"), "/m/8") {
		t.Errorf("adresse : %q", res.Header.Get("HX-Push-Url"))
	}
	if strings.Contains(body, `href="/ng/d/2/m/8"`) {
		t.Error("l'invitation reste dans la liste renvoyée")
	}
	if a := res.Header.Get("HX-Trigger"); a != `{"annoncer":"Invitation accept\u00e9e."}` {
		t.Errorf("annonce : %q", a)
	}
	if e, _ := s.Event(t.Context(), "8", ""); e.Response != mail.ResponseAccepted {
		t.Errorf("%+v", e)
	}
	if _, body = get(t, h, "/ng/d/2", nil); strings.Contains(body, `href="/ng/d/2/m/8"`) {
		t.Error("l'invitation est encore dans la boîte")
	}
	// Reopened in the trash, it says what was replied and only offers changing one's mind.
	_, body = get(t, h, "/ng/d/3/m/8", nil)
	if !strings.Contains(body, `class="reponse-etat reponse-AC"`) || !strings.Contains(body, "Refuser") || strings.Contains(body, ">Accepter<") {
		t.Errorf("carte après réponse : %.400s", body[strings.Index(body, `class="invitation"`):])
	}
	if res, _ = sendScript(t, h, "/ng/d/3/m/8/msg/8/invitation", "/ng/d/3/m/8", url.Values{"verbe": {"PEUTETRE"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("réponse inconnue : code %d", res.StatusCode)
	}
	// It stays in the trash: only the card changes.
	res, body = sendScript(t, h, "/ng/d/3/m/8/msg/8/invitation", "/ng/d/3/m/8", url.Values{"verbe": {"DECLINE"}})
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Retarget") != "" || !strings.Contains(body, `reponse-etat reponse-DE`) || !strings.Contains(body, `class="btn" type="button"`) {
		t.Errorf("%v : %.300s", res.Header, body)
	}
	if res, _ = sendScript(t, h, "/ng/agenda/e/8/reponse", "/ng/agenda", url.Values{"verbe": {"PEUTETRE"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("réponse inconnue : code %d", res.StatusCode)
	}
	// The calendar shows an unanswered invitation differently, and offers to reply to it.
	_, body = get(t, h, "/ng/agenda/e/ev2?a=10", map[string]string{"HX-Request": "true"})
	if strings.Contains(body, "Accepter") {
		t.Error("on ne répond pas à son propre événement")
	}
}

func TestTickAndCreateCalendar(t *testing.T) {
	s, h := serverAccount(t)
	if res, _ := sendScript(t, h, "/ng/agenda/a/258/coche", "/ng/agenda?vue=mois", url.Values{}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("décocher : code %d", res.StatusCode)
	}
	l, _ := s.Calendars(t.Context())
	if l[1].Ticked {
		t.Error("décoché, l'agenda ne s'affiche plus")
	}
	if res, _ := sendScript(t, h, "/ng/agenda/agendas", "/ng/agenda", url.Values{"nom": {"Vacances"}}); res.StatusCode != http.StatusNoContent {
		t.Fatalf("créer : code %d", res.StatusCode)
	}
	if res, body := sendScript(t, h, "/ng/agenda/agendas", "/ng/agenda", url.Values{"nom": {"projets"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "porte déjà") {
		t.Errorf("collision avec un dossier : code %d, %q", res.StatusCode, body)
	}
	l, _ = s.Calendars(t.Context())
	newItem := l[len(l)-1]
	if newItem.Name != "Vacances" {
		t.Fatalf("%+v", l)
	}
	_, body := get(t, h, "/ng/palette?mode=dossier&dossier="+newItem.ID, nil)
	if !strings.Contains(body, "Renommer") || !strings.Contains(body, "Partager…") {
		t.Errorf("actions d'un agenda : %.300q", body)
	}
	if _, body = get(t, h, "/ng/palette?mode=dossier&dossier=10", nil); !strings.Contains(body, "Partager") || strings.Contains(body, "Supprimer") {
		t.Errorf("l'agenda principal se partage, sans se supprimer : %.300q", body)
	}
}

func TestCalendarShare(t *testing.T) {
	s, h := serverAccount(t)
	if err := s.Mount(t.Context(), shareReceived(t, s, "/Calendar")); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/agenda?vue=semaine", nil)
	if !strings.Contains(body, "Agenda (Direction)") || !strings.Contains(body, "Comité de direction") {
		t.Errorf("agenda partagé : %.300q", body)
	}
	if folders, _ := s.Folders(t.Context()); strings.Contains(namesFolders(folders), "Agenda (Direction)") {
		t.Error("un agenda n'apparaît pas dans le courrier")
	}
}

func TestAvailabilities(t *testing.T) {
	_, h := serverAccount(t)
	f := formEvent("")
	f.Set("participants", "claire.martin@exemple.fr\njulien.roux@exemple.fr")
	f.Set("heuredebut", "10:30")
	f.Set("heurefin", "11:30")
	_, body := sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", f)
	if !strings.Contains(body, "Occupé de 10:00 à 11:00") || !strings.Contains(body, "Disponible") {
		t.Errorf("%.400q", body)
	}
	f.Del("participants")
	if _, body = sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", f); !strings.Contains(body, "Ajoutez d’abord") {
		t.Errorf("%.200q", body)
	}
	// What the server knows nothing of is not « Disponible ».
	_, hn, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return noData{s, false} })
	f.Set("participants", "claire.martin@exemple.fr")
	f.Set("heuredebut", "13:00")
	f.Set("heurefin", "13:30")
	if _, body = sendScript(t, hn, "/ng/agenda/dispos", "/ng/agenda", f); !strings.Contains(body, "Disponibilité inconnue") || strings.Contains(body, "Disponible<") || !strings.Contains(body, "c-gris") {
		t.Errorf("sans données : %.400q", body)
	}
}

func TestPositionsNotInTemplate(t *testing.T) {
	_, body := get(t, server(t), "/ng/agenda?vue=semaine", nil)
	if regexp.MustCompile(`<[a-z]+[^>]* style="`).MatchString(body) {
		t.Error("la CSP interdit style= : les positions passent par data-*")
	}
}

// Corrections from the agent's pass over contacts.
func TestMemberWithComma(t *testing.T) {
	s, h := serverAccount(t)
	res, _ := sendScript(t, h, "/ng/contacts/c/7", "/ng/contacts/c/7", url.Values{"groupe": {"1"}, "nomgroupe": {"G"}, "membres": {`"Carl, D" <carl@exemple.fr>` + "\nÉric <eric@exemple.fr>\nÉric B <ERIC@exemple.fr>"}})
	id := res.Header.Get("HX-Redirect")[len("/ng/contacts/c/7/f/"):]
	c, _ := s.Contact(t.Context(), "7", id)
	if len(c.Members) != 2 {
		t.Errorf("une adresse en double ne compte qu'une fois : %+v", c.Members)
	}
	_, body := get(t, h, "/ng/contacts/c/7/f/"+id+"/modifier", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	if !strings.Contains(body, "&#34;Carl, D&#34; &lt;carl@exemple.fr&gt;") || !strings.Contains(body, "Éric &lt;eric@exemple.fr&gt;") {
		t.Fatalf("relecture : %.1000q", body)
	}
	// Saving without changing anything must work.
	res, _ = sendScript(t, h, "/ng/contacts/c/7/f/"+id, "/ng/contacts/c/7", url.Values{"groupe": {"1"}, "nomgroupe": {"G"}, "membres": {`"Carl, D" <carl@exemple.fr>` + "\nÉric <eric@exemple.fr>"}})
	if res.StatusCode != http.StatusNoContent {
		t.Errorf("code %d", res.StatusCode)
	}
}

func TestAddressFaultyKept(t *testing.T) {
	_, h := serverAccount(t)
	_, body := sendScript(t, h, "/ng/contacts/c/7", "/ng/contacts/c/7", url.Values{"prenom": {"X"}, "email": {"pas une adresse"}})
	if !strings.Contains(body, `value="pas une adresse"`) {
		t.Errorf("%.500q", body)
	}
}

func TestWriteToGroup(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/contacts/c/7/f/g1", nil)
	if !strings.Contains(body, "Écrire au groupe") {
		t.Fatal("bouton absent")
	}
	_, body = get(t, h, "/ng/nouveau?a=a@exemple.fr%7CAnne&a=b@exemple.fr%7CBob", map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, "a@exemple.fr|Anne") || !strings.Contains(body, "b@exemple.fr|Bob") {
		t.Errorf("%.400q", body)
	}
}

func TestNoDirectoryExport(t *testing.T) {
	if res, _ := get(t, server(t), "/ng/contacts/c/gal/export.vcf", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("code %d", res.StatusCode)
	}
}

func TestAddressBookDeletedOutsideOfList(t *testing.T) {
	s, h := serverAccount(t)
	if res, _ := sendScript(t, h, "/ng/contacts/carnets", "/ng/contacts/c/7", url.Values{"nom": {"Clients"}}); res.StatusCode != http.StatusNoContent {
		t.Fatal(res.StatusCode)
	}
	l, _ := s.AddressBooks(t.Context())
	var id string
	for _, c := range l {
		if c.Name == "Clients" {
			id = c.ID
		}
	}
	if err := s.ActFolder(t.Context(), id, mail.FolderTrash); err != nil {
		t.Fatal(err)
	}
	_, body := get(t, h, "/ng/contacts/c/7", nil)
	addressBooks := body[strings.Index(body, "<span>Carnets</span>"):strings.Index(body, "<span>Partagés avec moi</span>")]
	if strings.Contains(addressBooks, "Clients") {
		t.Error("un carnet supprimé quitte la liste des carnets")
	}
	if !strings.Contains(body[strings.Index(body, "<span>Partagés avec moi</span>"):], "Clients") {
		t.Error("il reste visible sous la corbeille, pour se restaurer")
	}
}

func formSeries() url.Values {
	return url.Values{"titre": {"Série"}, "agenda": {"10"}, "datedebut": {"2026-11-02"}, "heuredebut": {"09:00"}, "datefin": {"2026-11-02"}, "heurefin": {"10:00"},
		"dispo": {"B"}, "frequence": {"WEE"}, "intervalle": {"2"}, "jours": {"MO", "WE"}, "fintype": {"nombre"}, "nombre": {"3"}}
}

func TestRecurrenceOfForm(t *testing.T) {
	s, h := serverAccount(t)
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", formSeries()); res.StatusCode >= 300 && res.StatusCode != http.StatusNoContent {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	start := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	calendars, _ := s.Calendars(t.Context())
	l, _ := s.Events(t.Context(), calendars, start, start.AddDate(0, 3, 0))
	var dates []string
	for _, e := range l {
		if e.Title == "Série" {
			dates = append(dates, e.Start.Format("01-02"))
		}
	}
	if !slices.Equal(dates, []string{"11-02", "11-04", "11-16"}) {
		t.Errorf("un lundi et un mercredi sur deux, trois fois : %v", dates)
	}
	for pattern, change := range map[string]func(url.Values){
		"de 1 à 99":               func(f url.Values) { f.Set("intervalle", "100") },
		"va de 1":                 func(f url.Values) { f.Set("intervalle", "0") },
		"nombre de fois":          func(f url.Values) { f.Set("nombre", "0") },
		"date de fin":             func(f url.Values) { f.Set("fintype", "date") },
		"finir après le début":    func(f url.Values) { f.Set("fintype", "date"); f.Set("findate", "2026-11-01") },
		"choix n’est pas reconnu": func(f url.Values) { f["jours"] = []string{"XX"} },
	} {
		f := formSeries()
		change(f)
		if _, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", f); !strings.Contains(body, pattern) {
			t.Errorf("%s : %.300s", pattern, body)
		}
	}
}

// Like the server: changing a series' time erases its exceptions, changing its title does not.
func TestSeriesKeepsOrLosesItsExceptions(t *testing.T) {
	s, _ := serverAccount(t)
	calendars, _ := s.Calendars(t.Context())
	start := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	series := func() []mail.Event {
		l, _ := s.Events(t.Context(), calendars, start, start.AddDate(0, 0, 21))
		return slices.DeleteFunc(l, func(e mail.Event) bool { return e.Occurrence == "" })
	}
	e := series()[0]
	if err := s.DeleteEvent(t.Context(), e.ID, series()[1].Occurrence); err != nil {
		t.Fatal(err)
	}
	n := len(series())
	b, _ := s.Event(t.Context(), e.ID, "")
	b.Title = "Renommé"
	if err := s.EditEvent(t.Context(), *b); err != nil {
		t.Fatal(err)
	}
	if len(series()) != n {
		t.Error("changer le titre garde la date supprimée")
	}
	b.Start, b.End = b.Start.Add(time.Hour), b.End.Add(time.Hour)
	if err := s.EditEvent(t.Context(), *b); err != nil {
		t.Fatal(err)
	}
	if len(series()) != n+1 {
		t.Error("changer l'heure la fait revenir")
	}
}

func TestCardSaysMyResponse(t *testing.T) {
	s, h := serverAccount(t)
	calendars, _ := s.Calendars(t.Context())
	l, _ := s.Events(t.Context(), calendars, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	i := slices.IndexFunc(l, func(e mail.Event) bool { return e.Response == mail.ResponseWaiting })
	if i < 0 {
		t.Fatal("pas d'invitation")
	}
	if err := s.RespondInvitation(t.Context(), l[i].ID, "", "DECLINE", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, h, "/ng/agenda/e/"+l[i].ID, map[string]string{"HX-Request": "true"}); strings.Contains(body, "Sans réponse") {
		t.Errorf("le compte a répondu : %s", body)
	}
	if _, body := get(t, h, "/ng/agenda?vue=semaine&d=2026-11-04", nil); !strings.Contains(body, "ev-refuse") {
		t.Error("un refus se voit dans la grille")
	}
}

func TestNewCalendarTickedAndColored(t *testing.T) {
	s, h := serverAccount(t)
	sendForm(t, h, "/ng/agenda/agendas", url.Values{"nom": {"Perso"}})
	l, _ := s.Calendars(t.Context())
	i := slices.IndexFunc(l, func(f mail.Folder) bool { return f.Name == "Perso" })
	if i < 0 || !l[i].Ticked || l[i].Color == "" || l[i].Color == "bleu" || l[i].Color == "sarcelle" {
		t.Errorf("%+v", l)
	}
	// « Agenda » is a taken name on screen, even if the server calls it Calendar.
	if res, body := sendForm(t, h, "/ng/agenda/agendas", url.Values{"nom": {"agenda"}}); res.StatusCode < 400 || !strings.Contains(body, "porte déjà ce nom") {
		t.Errorf("%d %s", res.StatusCode, body)
	}
	if res, body := sendForm(t, h, "/ng/dossiers/"+l[i].ID+"/renommer", url.Values{"nom": {"Agenda"}}); res.StatusCode < 400 || !strings.Contains(body, "porte déjà ce nom") {
		t.Errorf("%d %s", res.StatusCode, body)
	}
}

func TestPalettePerModule(t *testing.T) {
	h := server(t)
	if _, body := get(t, h, "/ng/palette?module=agenda", nil); !strings.Contains(body, "Nouvel événement") || !strings.Contains(body, `hx-target="#evenement-contenu"`) {
		t.Errorf("%s", body)
	}
	if _, body := get(t, h, "/ng/palette?module=contacts", nil); !strings.Contains(body, "Nouveau contact") {
		t.Errorf("%s", body)
	}
	if _, body := get(t, h, "/ng/palette", nil); strings.Contains(body, "Nouvel événement") || !strings.Contains(body, "Nouveau message") {
		t.Errorf("%s", body)
	}
}

// Zimbra gives the account's reply only in the list of guests.
func TestAccountResponse(t *testing.T) {
	e := mail.Event{Participants: []mail.Participant{{Email: "Moi@x.fr", Response: mail.ResponseAccepted}, {Email: "b@x.fr", Response: mail.ResponseRefused}}}
	accountResponse(&e, "moi@x.fr")
	if e.Response != mail.ResponseAccepted {
		t.Errorf("%q", e.Response)
	}
	// The grid, for its part, knows what it has replied since.
	e.Response = mail.ResponseProvisional
	accountResponse(&e, "moi@x.fr")
	if e.Participants[0].Response != mail.ResponseProvisional || e.Participants[1].Response != mail.ResponseRefused {
		t.Errorf("%+v", e.Participants)
	}
}

// Via a direct link, a record would be a fragment without a stylesheet.
func TestCardByLinkDirect(t *testing.T) {
	res, _ := get(t, server(t), "/ng/agenda/e/ev2", nil)
	if res.StatusCode != http.StatusSeeOther || !strings.Contains(res.Header.Get("Location"), "/ng/agenda?") {
		t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// Dragging in the month or the « jour » band opens the form over the whole range.
func TestSpanOfDays(t *testing.T) {
	_, body := get(t, server(t), "/ng/agenda/nouveau?d=2026-11-10&f=2026-11-13&jour=1", nil)
	for _, expected := range []string{`name="datedebut" type="date" value="2026-11-10"`, `name="datefin" type="date" value="2026-11-13"`, `name="jourentier" value="1" checked`} {
		if !strings.Contains(body, expected) {
			t.Errorf("%s manque : %.400s", expected, body)
		}
	}
	// An end before the start is worth nothing: we fall back to the day.
	if _, body := get(t, server(t), "/ng/agenda/nouveau?d=2026-11-10&f=2026-11-02&jour=1", nil); !strings.Contains(body, `name="datefin" type="date" value="2026-11-10"`) {
		t.Errorf("fin ignorée : %.400s", body)
	}
}

func TestWorkWeekAndChosenDays(t *testing.T) {
	s, h := serverAccount(t)
	start := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	dates := func(title string) (l []string) {
		calendars, _ := s.Calendars(t.Context())
		ev, _ := s.Events(t.Context(), calendars, start, start.AddDate(0, 0, 14))
		for _, e := range ev {
			if e.Title == title {
				l = append(l, e.Start.Format("01-02"))
			}
		}
		return l
	}
	for _, c := range []struct {
		title, choice string
		days          []string
		expected      []string
		recurrence    string
	}{
		{"Ouvrés", "OUV", nil, []string{"11-02", "11-03", "11-04", "11-05", "11-06", "11-09"}, "Du lundi au vendredi"},
		{"Choisis", "JOU", []string{"MO", "TU", "TH", "FR"}, []string{"11-02", "11-03", "11-05", "11-06", "11-09"}, "lundi, mardi, jeudi, vendredi"},
	} {
		f := formSeries()
		f.Set("titre", c.title)
		f.Set("frequence", c.choice)
		f.Set("intervalle", "1")
		f.Set("nombre", strconv.Itoa(len(c.expected)))
		f["jours"] = c.days
		if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", f); res.StatusCode >= 300 && res.StatusCode != http.StatusNoContent {
			t.Fatalf("%s : %d %s", c.title, res.StatusCode, body)
		}
		if l := dates(c.title); !slices.Equal(l, c.expected) {
			t.Errorf("%s : %v", c.title, l)
		}
		calendars, _ := s.Calendars(t.Context())
		ev, _ := s.Events(t.Context(), calendars, start, start.AddDate(0, 0, 14))
		i := slices.IndexFunc(ev, func(e mail.Event) bool { return e.Title == c.title })
		if ev[i].Frequence != "WEE" || !strings.Contains(ev[i].Recurrence(french), c.recurrence) {
			t.Errorf("%s : %s %q", c.title, ev[i].Frequence, ev[i].Recurrence(french))
		}
		// Read again, the series finds its line in the list, and its checked days.
		_, form := get(t, h, "/ng/agenda/e/"+url.PathEscape(ev[i].ID)+"/modifier", map[string]string{"HX-Request": "true"})
		if !strings.Contains(form, `data-frequence="`+c.choice+`"`) || !strings.Contains(form, `<option value="`+c.choice+`" selected`) {
			t.Errorf("%s relue : %.500s", c.title, form)
		}
	}
	f := formSeries()
	f.Set("frequence", "JOU")
	delete(f, "jours")
	if _, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", f); !strings.Contains(body, "Cochez au moins un jour") {
		t.Errorf("aucun jour coché : %.300s", body)
	}
}

// By default the reply applies to the series; checked, to the open date alone.
func TestRespondToSingleDate(t *testing.T) {
	s, h := serverAccount(t)
	calendars, _ := s.Calendars(t.Context())
	series := func() (l []mail.Event) {
		ev, _ := s.Events(t.Context(), calendars, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		for _, e := range ev {
			if e.Title == "Point de l’équipe" {
				l = append(l, e)
			}
		}
		return l
	}
	l := series()
	if len(l) < 3 || !l[1].Invite() {
		t.Fatalf("%+v", l)
	}
	if _, body := get(t, h, "/ng/agenda/e/"+l[1].ID+"?o="+l[1].Occurrence, map[string]string{"HX-Request": "true"}); !strings.Contains(body, "Seulement cette date") {
		t.Errorf("le choix manque : %.600s", body)
	}
	if res, body := sendScript(t, h, "/ng/agenda/e/"+l[1].ID+"/reponse", "/ng/agenda", url.Values{"verbe": {"DECLINE"}, "o": {l[1].Occurrence}, "portee": {"date"}}); res.StatusCode >= 400 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	for i, e := range series() {
		if expected := map[bool]string{true: mail.ResponseRefused, false: mail.ResponseWaiting}[i == 1]; e.Response != expected {
			t.Errorf("date %d : %q", i, e.Response)
		}
	}
	// Without the checkbox, the whole series, as before.
	if res, body := sendScript(t, h, "/ng/agenda/e/"+l[1].ID+"/reponse", "/ng/agenda", url.Values{"verbe": {"ACCEPT"}, "o": {l[1].Occurrence}}); res.StatusCode >= 400 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	if e := series()[2]; e.Response != mail.ResponseAccepted {
		t.Errorf("série : %q", e.Response)
	}
}

// Started on a Saturday, a working week starts from Monday: otherwise the event seems lost.
func TestSeriesOnItsFirstDay(t *testing.T) {
	s, h := serverAccount(t)
	f := formSeries()
	f.Set("titre", "Du samedi")
	f.Set("frequence", "OUV")
	f.Set("intervalle", "1")
	f.Set("datedebut", "2026-11-07")
	f.Set("datefin", "2026-11-07")
	f.Set("nombre", "2")
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", f); res.StatusCode >= 300 && res.StatusCode != http.StatusNoContent {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	calendars, _ := s.Calendars(t.Context())
	ev, _ := s.Events(t.Context(), calendars, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
	var dates []string
	for _, e := range ev {
		if e.Title == "Du samedi" {
			dates = append(dates, e.Start.Format("01-02 15:04"), e.End.Format("15:04"))
		}
	}
	if !slices.Equal(dates, []string{"11-09 09:00", "10:00", "11-10 09:00", "10:00"}) {
		t.Errorf("%v", dates)
	}
}

func TestCardSaysDatesInLowercase(t *testing.T) {
	loc := time.UTC
	e := mail.Event{WholeDay: true, Start: time.Date(2026, 11, 10, 0, 0, 0, 0, loc), End: time.Date(2026, 11, 13, 0, 0, 0, 0, loc)}
	if q := whenEvent(french, e, loc); !strings.HasPrefix(q, "Du mardi 10") || !strings.Contains(q, "au jeudi 12") {
		t.Errorf("%s", q)
	}
}

// Once replied, the guest sees their state; only the other choices remain, with no prominent
// button.
func TestButtonsAfterResponse(t *testing.T) {
	without := buttonsResponse(mail.ResponseWaiting)
	if len(without) != 3 || !without[2].Primary {
		t.Errorf("%+v", without)
	}
	after := buttonsResponse(mail.ResponseAccepted)
	if len(after) != 2 || after[0].Primary || after[1].Primary || after[1].Verb == "ACCEPT" {
		t.Errorf("%+v", after)
	}
	refused := buttonsResponse(mail.ResponseRefused)
	if len(refused) != 2 || refused[1].Verb != "ACCEPT" || refused[1].Primary {
		t.Errorf("%+v", refused)
	}
}

func TestNotesWithoutSummaryOfServer(t *testing.T) {
	e := mail.Event{Description: "Nouvelle demande de réunion ci-dessous :\n\nObjet: x\n*~*~*~*~*~*~*~*~*~*\n\nMerci de préparer le budget.\n"}
	if n := e.Notes(); n != "Merci de préparer le budget." {
		t.Errorf("%q", n)
	}
	if n := (mail.Event{Description: "Résumé\n*~*~*~*~*~*~*~*~*~*\n"}).Notes(); n != "" {
		t.Errorf("rien après le résumé : %q", n)
	}
	if n := (mail.Event{Description: "Simple note"}).Notes(); n != "Simple note" {
		t.Errorf("%q", n)
	}
}

// The refusals of the calendar form read in English too.
func TestCalendarFormInEnglish(t *testing.T) {
	e := mail.Event{}
	f := EventFormView{Frequence: "semaine"}
	if got := recurrenceOfForm(english, &e, &f, time.UTC); got == "" || strings.Contains(got, "Cochez") {
		t.Errorf("%q", got)
	}
	if got := english.T(announcementResponse["DECLINE"]); got != "Invitation declined." {
		t.Errorf("%q", got)
	}
	if got := french.T(announcementResponse["DECLINE"]); got != "Invitation refusée." {
		t.Errorf("%q", got)
	}
}

// unsentDemo is a source that does not send the invitations of the events it writes (the core, until it does).
type unsentDemo struct{ *demo.Store }

func (unsentDemo) InvitationsUnsent() bool { return true }
func (unsentDemo) NoAway() bool            { return true }

// Before the gesture, the page says that the attendees are not told: in the form, and in the confirmation of a deletion. A source that sends
// them says what it said before.
func TestPagesSayTheAttendeesAreNotTold(t *testing.T) {
	htmx := map[string]string{"HX-Request": "true"}
	for _, c := range []struct {
		name   string
		store  func(*demo.Store) mail.Store
		unsent bool
	}{{"core", func(d *demo.Store) mail.Store { return unsentDemo{d} }, true}, {"zimbra", nil, false}} {
		s, h, _ := tasksAtTime(t, c.store)
		e := eventDemo(t, s, "Point d’équipe")
		link := "/ng/agenda/e/" + e.ID + "?a=10&o=" + e.Occurrence + "&s=" + strconv.FormatInt(e.Start.UnixMilli(), 10) + "&f=" + strconv.FormatInt(e.End.UnixMilli(), 10)
		_, card := get(t, h, link, htmx)
		_, form := get(t, h, "/ng/agenda/nouveau", htmx)
		_, week := get(t, h, "/ng/agenda?vue=semaine&d=2026-11-04", nil)
		mobile := regexp.MustCompile(`class="ev [^"]*ev-mobile[^"]*"[^>]*data-id="ev1"`).MatchString(week)
		away := strings.Contains(form, `<option value="O"`)
		if c.unsent && (mobile || away) || !c.unsent && (!mobile || !away) {
			t.Errorf("%s: an event with attendees dragged: %v, away offered: %v", c.name, mobile, away)
		}
		// The gestures that send an invitation are not offered where none is sent.
		sends := strings.Contains(card, "/renvoyer") || strings.Contains(card, "/transferer") || strings.Contains(card, "/proposer")
		if sends == c.unsent {
			t.Errorf("%s: the gestures that send an invitation: %v", c.name, sends)
		}
		told := strings.Contains(card, `data-prevenir="1"`)
		notTold := strings.Contains(card, `data-sans-prevenir="1"`)
		note := strings.Contains(form, "Les invitations ne partent pas encore d’ici")
		if c.unsent && (told || !notTold || !note) || !c.unsent && (!told || notTold || note) {
			t.Errorf("%s: told %v, not told %v, note in the form %v", c.name, told, notTold, note)
		}
	}
	js, err := os.ReadFile("static/agenda.js")
	if err != nil || !strings.Contains(string(js), "sansPrevenir") {
		t.Errorf("the confirmation does not know it: %v", err)
	}
}

// Where the answers are not sent, the page of an invitation says so instead of offering a word and a silence; a message that carries a calendar
// file says that answering it from here is not offered, and the file stays.
func TestPagesSayTheAnswersAreNotSent(t *testing.T) {
	for _, c := range []struct {
		name   string
		store  func(*demo.Store) mail.Store
		unsent bool
	}{{"core", func(d *demo.Store) mail.Store { return unsentDemo{d} }, true}, {"zimbra", nil, false}} {
		s, h, _ := tasksAtTime(t, c.store)
		htmx := map[string]string{"HX-Request": "true"}
		var invited mail.Event
		calendars, _ := s.Calendars(t.Context())
		l, _ := s.Events(t.Context(), calendars, time.Now().AddDate(0, 0, -60), time.Now().AddDate(0, 0, 60))
		for _, e := range l {
			if e.Invite() {
				invited = e
				break
			}
		}
		if invited.ID == "" {
			t.Skip("the demo has no invitation received")
		}
		link := "/ng/agenda/e/" + invited.ID + "?a=10&o=" + invited.Occurrence + "&s=" + strconv.FormatInt(invited.Start.UnixMilli(), 10) + "&f=" + strconv.FormatInt(invited.End.UnixMilli(), 10)
		_, card := get(t, h, link, htmx)
		said := strings.Contains(card, "Votre réponse est gardée dans votre agenda")
		offered := strings.Contains(card, `name="silence"`)
		if c.unsent && (!said || offered) || !c.unsent && (said || !offered) {
			t.Errorf("%s: said %v, word and silence offered %v", c.name, said, offered)
		}
		// A message that carries a calendar file: the line, and the file.
		_, msg := get(t, h, "/ng/d/2/m/1/msg/1", htmx)
		line := strings.Contains(msg, "Ce message porte un fichier d’agenda")
		if line != c.unsent || !strings.Contains(msg, "permanences-s46.ics") {
			t.Errorf("%s: the line on a calendar file: %v, the file shown: %v", c.name, line, strings.Contains(msg, "permanences-s46.ics"))
		}
	}
}

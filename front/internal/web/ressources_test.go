// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	monet   = `"Salle Monet" <salle-monet@exemple.fr>`
	council = `"Salle du conseil" <salle-conseil@exemple.fr>`
	beamer  = `"Vidéoprojecteur" <videoprojecteur@exemple.fr>`
)

// uidProbe gives each event a UID, and notes the one a conflict check excludes.
type uidProbe struct {
	*demo.Store
	excluded *string
}

func (u uidProbe) Event(ctx context.Context, id, occurrence string) (*mail.Event, error) {
	e, err := u.Store.Event(ctx, id, occurrence)
	if e != nil {
		e.UID = "uid-" + id
	}
	return e, err
}

func (u uidProbe) ResourceConflicts(ctx context.Context, e mail.Event, addresses []string, until time.Time) ([]mail.Conflict, error) {
	*u.excluded = e.UID
	return u.Store.ResourceConflicts(ctx, e, addresses, until)
}

// Edited, an event is checked without itself: the server knows it by its UID.
func TestResourceCheckExcludesTheEvent(t *testing.T) {
	var excluded string
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return uidProbe{s, &excluded} })
	form := formEventSoon("Revue")
	form.Add("salle", monet)
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent || excluded != "" {
		t.Fatalf("création : %d %q", res.StatusCode, excluded)
	}
	e := eventDemo(t, account, "Revue")
	if res, _ := sendScript(t, h, "/ng/agenda/e/"+e.ID, "/ng/agenda", form); res.StatusCode != http.StatusNoContent || excluded != "uid-"+e.ID {
		t.Errorf("modification : %d %q", res.StatusCode, excluded)
	}
}

// busyMorning has every resource busy from 8:00 to 9:00, whatever the slot asked.
type busyMorning struct{ *demo.Store }

func (b busyMorning) Availabilities(ctx context.Context, addresses []string, start, end time.Time, _ string) (map[string][]mail.Slot, error) {
	out := map[string][]mail.Slot{}
	d := midnight(start.In(b.Timezone(ctx)))
	for _, a := range addresses {
		out[a] = []mail.Slot{{Start: d.Add(8 * time.Hour), End: d.Add(9 * time.Hour), State: "b"}}
	}
	return out, nil
}

// noData is a server that knows nothing of Monet's calendar over the afternoon (n), and cannot be
// asked at all once down.
type noData struct {
	*demo.Store
	down bool
}

func (n noData) Availabilities(ctx context.Context, addresses []string, start, end time.Time, _ string) (map[string][]mail.Slot, error) {
	if n.down {
		return nil, errors.New("GetFreeBusy : panne")
	}
	out := map[string][]mail.Slot{}
	d := midnight(start.In(n.Timezone(ctx)))
	for _, a := range addresses {
		out[a] = []mail.Slot{{Start: d.Add(12 * time.Hour), End: d.Add(18 * time.Hour), State: "n"}}
		if strings.Contains(a, "conseil") { // busy goes first
			out[a] = append(out[a], mail.Slot{Start: d.Add(14 * time.Hour), End: d.Add(16 * time.Hour), State: "b"})
		}
	}
	return out, nil
}

// withoutResources is a class of service without the directory: the location stays a text.
type withoutResources struct{ *demo.Store }

func (withoutResources) ResourceSettings(context.Context) (mail.ResourceSettings, error) {
	return mail.ResourceSettings{}, nil
}

func TestResourceSearch(t *testing.T) {
	_, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	_, form := get(t, h, "/ng/agenda/nouveau", htmx)
	for _, want := range []string{`data-ressources="salle"`, `hx-vals='{"type": "Location"}'`, ">Chercher une salle</button>", `data-ressources="equipement"`,
		">Chercher un équipement</button>", `<template data-puce-ressource>`} {
		if !strings.Contains(form, want) {
			t.Errorf("formulaire : absent %s", want)
		}
	}
	// Rooms of ten at least, from 14:30 to 15:30: the council room is taken every afternoon.
	q := formEvent("")
	q.Set("heuredebut", "14:30")
	q.Set("heurefin", "15:30")
	q.Set("type", mail.ResourceRoom)
	q.Set("salle-capacite", "10")
	_, panel := sendScript(t, h, "/ng/agenda/ressources", "/ng/agenda", q)
	for _, want := range []string{"Salle Monet", "12 places · Siège · bâtiment A · étage 2", "Libre", "Salle du conseil", "Occupé de 14:00 à 16:00",
		`data-ajouter-ressource="salle" data-valeur="` + template.HTMLEscapeString(mail.WriteAddress("Salle Monet", "salle-monet@exemple.fr")) + `"`, `data-fait="Ajoutée"`, `name="salle-capacite" type="number" min="1" value="10"`} {
		if !strings.Contains(panel, want) {
			t.Errorf("salles : absent %s\n%.2000s", want, panel)
		}
	}
	if strings.Contains(panel, "Salle Renoir") {
		t.Error("une salle de six places répond à « dix au moins »")
	}
	// Equipment: no capacity; a name.
	q.Set("type", mail.ResourceEquipment)
	q.Set("equipement-nom", "video")
	_, panel = sendScript(t, h, "/ng/agenda/ressources", "/ng/agenda", q)
	if !strings.Contains(panel, "Vidéoprojecteur") || strings.Contains(panel, "Écran mobile") || strings.Contains(panel, "capacite") || !strings.Contains(panel, `data-fait="Ajouté"`) {
		t.Errorf("équipement : %.1500s", panel)
	}
	q.Set("equipement-nom", "rien de tel")
	if _, panel = sendScript(t, h, "/ng/agenda/ressources", "/ng/agenda", q); !strings.Contains(panel, "Aucune ressource ne répond") {
		t.Error("aucun résultat")
	}
	q.Set("type", mail.ResourceRoom)
	q.Set("salle-capacite", "dix")
	if _, panel = sendScript(t, h, "/ng/agenda/ressources", "/ng/agenda", q); !strings.Contains(panel, "capacité en nombre de personnes") {
		t.Error("capacité illisible")
	}
	q.Set("type", "Autre")
	if res, _ := sendScript(t, h, "/ng/agenda/ressources", "/ng/agenda", q); res.StatusCode != http.StatusNotFound {
		t.Errorf("type inconnu : %d", res.StatusCode)
	}
	// Without the directory: neither the buttons nor the search.
	_, hn, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return withoutResources{s} })
	if _, form := get(t, hn, "/ng/agenda/nouveau", htmx); strings.Contains(form, "data-ressources") {
		t.Error("sans annuaire, pas de ressources")
	}
	q.Set("salle-capacite", "")
	for _, kind := range []string{mail.ResourceRoom, mail.ResourceEquipment} {
		q.Set("type", kind)
		if res, _ := sendScript(t, hn, "/ng/agenda/ressources", "/ng/agenda", q); res.StatusCode != http.StatusNotFound {
			t.Errorf("sans annuaire, %s : %d", kind, res.StatusCode)
		}
	}
	// Busy outside the slot is free during it.
	_, hb, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return busyMorning{s} })
	q.Set("type", mail.ResourceRoom)
	q.Set("salle-nom", "Monet")
	if _, panel = sendScript(t, hb, "/ng/agenda/ressources", "/ng/agenda", q); !strings.Contains(panel, "Libre") || strings.Contains(panel, "Occupé") {
		t.Errorf("occupée le matin, libre l'après-midi : %.1500s", panel)
	}
	// A calendar the server says nothing of is not free; nor is one it could not be asked about.
	for _, down := range []bool{false, true} {
		_, hn, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return noData{s, down} })
		q.Set("salle-nom", "")
		_, panel = sendScript(t, hn, "/ng/agenda/ressources", "/ng/agenda", q)
		if strings.Contains(panel, "Libre") || strings.Count(panel, "Disponibilité inconnue") != map[bool]int{false: 2, true: 3}[down] || !strings.Contains(panel, "c-gris") {
			t.Errorf("sans données (panne %v) : %.2000s", down, panel)
		}
		if !down && !strings.Contains(panel, "Occupé de 14:00 à 16:00") {
			t.Errorf("l'occupation passe avant l'inconnu : %.2000s", panel)
		}
	}
	// An invalid slot says nothing of availability.
	q.Set("heurefin", "14:00")
	_, hn, _ = tasksAtTime(t, func(s *demo.Store) mail.Store { return noData{s, true} })
	if _, panel = sendScript(t, hn, "/ng/agenda/ressources", "/ng/agenda", q); strings.Contains(panel, "Disponibilité inconnue") || strings.Contains(panel, "Libre") {
		t.Errorf("créneau invalide : %.1500s", panel)
	}
}

// A free room is held, and accepts; the card says so, apart from the people.
func TestEventWithResources(t *testing.T) {
	account, h := serverAccount(t)
	htmx := map[string]string{"HX-Request": "true"}
	form := formEventSoon("Comité des salles")
	form.Set("lieu", "Bureau 2")
	form.Set("participants", "anne@exemple.fr")
	form.Add("salle", monet)
	form.Add("salle", "salle-monet@exemple.fr") // twice: held once
	form.Add("equipement", beamer)
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("création : %d %.600s", res.StatusCode, body)
	}
	e := eventDemo(t, account, "Comité des salles")
	if len(e.Rooms()) != 1 || e.Rooms()[0].Response != "AC" || len(e.Equipment()) != 1 || len(e.People()) != 1 || e.Location != "Salle Monet; Bureau 2" {
		t.Fatalf("%q %+v", e.Location, e.Participants)
	}
	_, card := get(t, h, "/ng/agenda/e/"+e.ID, htmx)
	if !strings.Contains(card, "<dt>Salle</dt>") || !strings.Contains(card, "<dt>Équipement</dt>") || !strings.Contains(card, "<li>Salle Monet <span class=\"secondaire\">"+mail.LabelResponse(french, "AC")+"</span></li>") {
		t.Errorf("fiche :\n%.3000s", card)
	}
	if strings.Count(card, `class="av av-petit`) != 1 {
		t.Error("les ressources ne sont pas des personnes")
	}
	// The form of the event: its chips, the people alone in the field.
	_, edit := get(t, h, "/ng/agenda/e/"+e.ID+"/modifier", htmx)
	if !strings.Contains(edit, `<input type="hidden" name="salle" value="`+template.HTMLEscapeString(mail.WriteAddress("Salle Monet", "salle-monet@exemple.fr"))+`">`) || !strings.Contains(edit, `name="equipement" value=`) ||
		!strings.Contains(edit, `spellcheck="false" autocomplete="off" aria-controls="ev-sugs" data-participants>anne@exemple.fr</textarea>`) || !strings.Contains(edit, `value="Bureau 2"`) {
		t.Errorf("modification :\n%.3000s", edit)
	}
	// One does not write to a room.
	to, _ := eventRecipients(e, "camille.bernard@exemple.fr", true)
	for _, a := range to {
		if a.Email != "anne@exemple.fr" {
			t.Errorf("écrire à : %v", to)
		}
	}
	// The availabilities name them.
	check := formEventSoon("")
	check.Add("salle", council)
	check.Set("heuredebut", "14:00")
	check.Set("heurefin", "15:00")
	if _, rows := sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", check); !strings.Contains(rows, "Salle du conseil") || !strings.Contains(rows, "Occupé de 14:00 à 16:00") {
		t.Errorf("disponibilités : %s", rows)
	}
}

// A busy room stops the save, with the dates; kept all the same only when the class of service
// allows it, and then it declines.
func TestEventResourceConflicts(t *testing.T) {
	account, h := serverAccount(t)
	form := formEventSoon("Comité du conseil")
	form.Set("heuredebut", "15:00")
	form.Set("heurefin", "16:30")
	form.Add("salle", council)
	res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form)
	if res.StatusCode == http.StatusNoContent || !strings.Contains(body, "ne sont pas libres à toutes les dates") || !strings.Contains(body, ", 15:00 : Salle du conseil</li>") ||
		!strings.Contains(body, `name="conflits" value="1">Enregistrer malgré tout`) || !strings.Contains(body, `name="salle" value=`) {
		t.Fatalf("conflit : %d %.2000s", res.StatusCode, body)
	}
	calendars, _ := account.Calendars(t.Context())
	all, _ := account.Events(t.Context(), calendars, time.Now(), time.Now().AddDate(0, 0, 10))
	for _, e := range all {
		if e.Title == "Comité du conseil" {
			t.Fatal("enregistré malgré le conflit")
		}
	}
	form.Set("conflits", "1")
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("malgré tout : %d", res.StatusCode)
	}
	if e := eventDemo(t, account, "Comité du conseil"); e.Rooms()[0].Response != "DE" {
		t.Errorf("la salle occupée devait refuser : %+v", e.Participants)
	}
	// A series: a weekly one at 10:00 holds Monet; another at 10:30 conflicts at each date.
	weekly := formEventSoon("Point hebdo")
	weekly.Set("frequence", "WEE")
	weekly.Add("salle", monet)
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", weekly); res.StatusCode != http.StatusNoContent {
		t.Fatal("série")
	}
	other := formEventSoon("Point décalé")
	other.Set("heuredebut", "10:30")
	other.Set("heurefin", "11:30")
	other.Set("frequence", "WEE")
	other.Add("salle", monet)
	if _, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", other); strings.Count(body, ": Salle Monet</li>") != 4 {
		t.Errorf("quatre semaines vérifiées, comme Classic : %d\n%.2000s", strings.Count(body, ": Salle Monet</li>"), body)
	}
	// Its own record does not conflict with itself when edited.
	e := eventDemo(t, account, "Point hebdo")
	weekly.Set("titre", "Point hebdo modifié")
	if res, body := sendScript(t, h, "/ng/agenda/e/"+e.ID, "/ng/agenda", weekly); res.StatusCode != http.StatusNoContent {
		t.Errorf("modification de la série : %d %.800s", res.StatusCode, body)
	}
	// A class of service without double booking: no confirmation, and none accepted.
	strict, hs := serverAccount(t)
	strict.RefuseDoubleBooking()
	form.Set("titre", "Comité strict")
	res, body = sendScript(t, hs, "/ng/agenda/evenements", "/ng/agenda", form)
	if res.StatusCode == http.StatusNoContent || strings.Contains(body, "Enregistrer malgré tout") || !strings.Contains(body, "choisissez-en d’autres") {
		t.Errorf("sans double réservation : %d %.800s", res.StatusCode, body)
	}
	// A resource that is not an address.
	form.Set("salle", "pas une adresse")
	if _, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); !strings.Contains(body, "Cette ressource n’est pas valide") {
		t.Error("ressource illisible")
	}
}

// slowConflicts is a server that does not answer the conflict check in time, until fixed.
type slowConflicts struct {
	*demo.Store
	err   *error
	calls *int
}

func (s slowConflicts) ResourceConflicts(ctx context.Context, e mail.Event, addresses []string, until time.Time) ([]mail.Conflict, error) {
	*s.calls++
	if *s.err != nil {
		return nil, *s.err
	}
	return s.Store.ResourceConflicts(ctx, e, addresses, until)
}

func savedEvent(t *testing.T, s *demo.Store, title string) bool {
	t.Helper()
	calendars, _ := s.Calendars(t.Context())
	l, _ := s.Events(t.Context(), calendars, time.Now().AddDate(0, 0, -60), time.Now().AddDate(0, 0, 60))
	return slices.ContainsFunc(l, func(e mail.Event) bool { return e.Title == title })
}

// A check that does not come back is said once: Classic would save without a word, and one would
// learn it from the room's refusal. « Enregistrer quand même » asks again, and saves without the
// check only when it fails again: it never passes over a conflict.
func TestEventResourceCheckFails(t *testing.T) {
	timeout := error(fmt.Errorf("Post CheckRecurConflictsRequest: %w", context.DeadlineExceeded))
	failing, calls := timeout, 0
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return slowConflicts{s, &failing, &calls} })
	form := formEventSoon("Sans vérification")
	form.Add("salle", monet)
	res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form)
	if res.StatusCode == http.StatusNoContent || !strings.Contains(body, "La vérification des salles n’a pas abouti") ||
		!strings.Contains(body, `name="nonverifie" value="1">Enregistrer quand même`) || strings.Contains(body, "Enregistrer malgré tout") || !strings.Contains(body, `name="salle" value=`) {
		t.Fatalf("échec de la vérification : %d %.2000s", res.StatusCode, body)
	}
	if savedEvent(t, account, "Sans vérification") {
		t.Fatal("enregistré sans le dire")
	}
	form.Set("nonverifie", "1")
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != http.StatusNoContent {
		t.Fatalf("quand même : %d %.800s", res.StatusCode, body)
	}
	if !savedEvent(t, account, "Sans vérification") || calls != 2 {
		t.Errorf("enregistré : %v ; vérifications : %d", savedEvent(t, account, "Sans vérification"), calls)
	}
	// The check back, and a conflict: « quand même » does not pass over it, where the class of
	// service keeps a busy room from an event.
	failing = nil
	account.RefuseDoubleBooking()
	busy := formEventSoon("Conseil quand même")
	busy.Set("heuredebut", "15:00")
	busy.Set("heurefin", "16:30")
	busy.Add("salle", council)
	busy.Set("nonverifie", "1")
	if res, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", busy); res.StatusCode == http.StatusNoContent || !strings.Contains(body, "choisissez-en d’autres") ||
		strings.Contains(body, "Enregistrer quand même") {
		t.Errorf("conflit connu : %d %.800s", res.StatusCode, body)
	}
	if savedEvent(t, account, "Conseil quand même") {
		t.Error("conflit connu enregistré")
	}
	// Equipment alone is named so; a lost session is not offered « quand même ».
	failing = timeout
	gear := formEventSoon("Projection")
	gear.Add("equipement", beamer)
	if _, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", gear); !strings.Contains(body, "La vérification de l’équipement n’a pas abouti") {
		t.Errorf("équipement : %.800s", body)
	}
	failing = mail.ErrSession
	if _, body := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", gear); strings.Contains(body, "Enregistrer quand même") {
		t.Errorf("session perdue : %.800s", body)
	}
}

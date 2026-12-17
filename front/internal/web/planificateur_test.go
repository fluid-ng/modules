// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// plannerDays is a server whose free/busy is known, day after day: the account away from 8:00 to
// 9:00 on Thursday 5 November 2026, Claire busy from 10:00 to 11:00, Julien tentative from 14:00
// to 15:00, the council room busy from 12:00 to 13:00, Anne unknown. It notes the event left out.
type plannerDays struct {
	*demo.Store
	excluded *string
}

func (p plannerDays) Availabilities(ctx context.Context, addresses []string, start, end time.Time, excludeUID string) (map[string][]mail.Slot, error) {
	*p.excluded = excludeUID
	loc := p.Timezone(ctx)
	out := map[string][]mail.Slot{}
	at := func(d time.Time, h, m int) time.Time { return time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, loc) }
	for d := midnight(start.In(loc)); d.Before(end); d = d.AddDate(0, 0, 1) {
		for _, a := range addresses {
			switch {
			case strings.HasPrefix(a, "claire"):
				out[a] = append(out[a], mail.Slot{Start: at(d, 10, 0), End: at(d, 11, 0), State: "b"})
			case strings.HasPrefix(a, "julien"):
				out[a] = append(out[a], mail.Slot{Start: at(d, 14, 0), End: at(d, 15, 0), State: "t"})
			case strings.HasPrefix(a, "salle-conseil"):
				out[a] = append(out[a], mail.Slot{Start: at(d, 12, 0), End: at(d, 13, 0), State: "b"})
			case strings.HasPrefix(a, "anne"):
				out[a] = append(out[a], mail.Slot{Start: at(d, 0, 0), End: at(d, 24, 0), State: "n"})
			case strings.HasPrefix(a, "camille") && d.Day() == 5:
				out[a] = append(out[a], mail.Slot{Start: at(d, 8, 0), End: at(d, 9, 0), State: "u"})
			}
		}
	}
	return out, nil
}

func (p plannerDays) Event(ctx context.Context, id, occurrence string) (*mail.Event, error) {
	e, err := p.Store.Event(ctx, id, occurrence)
	if e != nil {
		e.UID = "uid-" + id
	}
	return e, err
}

var (
	plannerRow    = regexp.MustCompile(`<span class="acces-nom">([^<]*)</span>(?:<span class="secondaire">([^<]*)</span>)?`)
	plannerAll    = regexp.MustCompile(`<td class="pc pc-([a-z]+)( pc-choisi)?"><button type="button" data-placer-debut="([^"]+)" data-placer-fin="([^"]+)"`)
	plannerChoice = regexp.MustCompile(`<button class="chip chip-bouton" type="button" data-placer-debut="([^"]+)" data-placer-fin="([^"]+)">([^<]*)</button>`)
)

func plannerForm(participants, optional string) url.Values {
	f := formEvent("")
	f.Set("datedebut", "2026-11-05")
	f.Set("datefin", "2026-11-05")
	f.Set("heuredebut", "10:30")
	f.Set("heurefin", "11:30")
	f.Set("participants", participants)
	f.Set("facultatifs", optional)
	return f
}

// The day, half-hour by half-hour, for the account and each one; « Tous » counts the required ones,
// the rooms and the account, its half-hours moving the event there with its length; the free slots
// for all come within the working hours.
func TestPlannerDay(t *testing.T) {
	var excluded string
	_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return plannerDays{s, &excluded} })
	f := plannerForm("claire.martin@exemple.fr", "julien.roux@exemple.fr")
	f.Add("salle", council)
	_, body := sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", f)
	var rows []string
	for _, m := range plannerRow.FindAllStringSubmatch(body, -1) {
		rows = append(rows, strings.TrimSpace(m[1]+" "+m[2]))
	}
	if !slices.Equal(rows, []string{"Vous", "claire.martin@exemple.fr", "julien.roux@exemple.fr facultatif", "Salle du conseil salle"}) {
		t.Errorf("lignes : %q", rows)
	}
	if !strings.Contains(body, "Jeudi 5 novembre 2026") || strings.Count(body, `colspan="2"`) != 9 || !strings.Contains(body, ">8 h<") || !strings.Contains(body, ">16 h<") {
		t.Errorf("jour : %.600q", body)
	}
	all := plannerAll.FindAllStringSubmatch(body, -1)
	if len(all) != 18 {
		t.Fatalf("Tous : %d demi-heures", len(all))
	}
	var states, chosen []string
	for _, m := range all {
		states = append(states, m[1])
		if m[2] != "" {
			chosen = append(chosen, m[3])
		}
	}
	// 8:00 away, 10:00 Claire, 12:00 the room; Julien's tentative 14:00 is not counted.
	want := []string{"occupe", "occupe", "libre", "libre", "occupe", "occupe", "libre", "libre", "occupe", "occupe", "libre", "libre", "libre", "libre", "libre", "libre", "libre", "libre"}
	if !slices.Equal(states, want) || !slices.Equal(chosen, []string{"2026-11-05T10:30", "2026-11-05T11:00"}) {
		t.Errorf("Tous : %v, choisies %v", states, chosen)
	}
	if all[2][3] != "2026-11-05T09:00" || all[2][4] != "2026-11-05T10:00" {
		t.Errorf("placer : %v", all[2][3:])
	}
	var choices []string
	for _, m := range plannerChoice.FindAllStringSubmatch(body, -1) {
		choices = append(choices, m[3]+"="+m[1]+"/"+m[2])
	}
	if !slices.Equal(choices, []string{"Jeudi 5 novembre, 09:00 – 10:00=2026-11-05T09:00/2026-11-05T10:00", "Jeudi 5 novembre, 11:00 – 12:00=2026-11-05T11:00/2026-11-05T12:00",
		"Jeudi 5 novembre, 13:00 – 14:00=2026-11-05T13:00/2026-11-05T14:00", "Jeudi 5 novembre, 14:00 – 15:00=2026-11-05T14:00/2026-11-05T15:00",
		"Jeudi 5 novembre, 15:00 – 16:00=2026-11-05T15:00/2026-11-05T16:00"}) {
		t.Errorf("créneaux : %q", choices)
	}
	if excluded != "" || strings.Contains(body, "Sans compter") {
		t.Errorf("exclu %q ; %.200q", excluded, body)
	}
}

// Another day is asked by the arrows; an optional busy one does not stop a slot, an unknown one is
// named; a changed event is left out of the free/busy by its UID.
func TestPlannerOtherDay(t *testing.T) {
	var excluded string
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return plannerDays{s, &excluded} })
	f := plannerForm("anne@exemple.fr", "claire.martin@exemple.fr")
	f.Set("jour", "2026-11-06")
	_, body := sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", f)
	if !strings.Contains(body, "Vendredi 6 novembre 2026") || !strings.Contains(body, `"jour":"2026-11-05"`) || !strings.Contains(body, `"jour":"2026-11-07"`) {
		t.Errorf("jour demandé : %.500q", body)
	}
	if m := plannerAll.FindAllStringSubmatch(body, -1); len(m) != 18 || m[4][1] != "libre" || m[0][1] != "libre" || strings.Contains(body, "pc-choisi") {
		t.Errorf("vendredi : %d %v", len(m), m)
	}
	if !strings.Contains(body, "Sans compter anne@exemple.fr : agenda illisible.") || !strings.Contains(body, "Vendredi 6 novembre, 08:00 – 09:00") {
		t.Errorf("inconnue : %.900q", body)
	}
	// Optional, an unknown one is not named; an hour and a half is placed as such.
	g := plannerForm("claire.martin@exemple.fr", "anne@exemple.fr")
	g.Set("jour", "2026-11-06")
	g.Set("heurefin", "12:00")
	_, body = sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", g)
	if m := plannerAll.FindStringSubmatch(body); strings.Contains(body, "Sans compter") || m == nil || m[3] != "2026-11-06T08:00" || m[4] != "2026-11-06T09:30" {
		t.Errorf("facultative inconnue, une heure et demie : %v %.300q", m, body)
	}
	// A weekend has no working hours: the next slots come on Monday.
	f.Set("jour", "2026-11-07")
	_, body = sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", f)
	if m := plannerChoice.FindStringSubmatch(body); m == nil || m[1] != "2026-11-09T08:00" || strings.Count(body, `colspan="2"`) != 10 {
		t.Errorf("samedi : %v", m)
	}
	// Changed, the event leaves its own place.
	form := formEventSoon("Revue")
	if res, _ := sendScript(t, h, "/ng/agenda/evenements", "/ng/agenda", form); res.StatusCode != 204 {
		t.Fatal(res.StatusCode)
	}
	e := eventDemo(t, account, "Revue")
	if _, body = get(t, h, "/ng/agenda/e/"+e.ID+"/modifier", map[string]string{"HX-Request": "true"}); !strings.Contains(body, `name="evenement" value="`+e.ID+`"`) {
		t.Errorf("formulaire de modification : %.300q", body)
	}
	refused := formEventSoon("")
	refused.Set("evenement", e.ID)
	if _, body = sendScript(t, h, "/ng/agenda/e/"+e.ID, "/ng/agenda", refused); !strings.Contains(body, `name="evenement" value="`+e.ID+`"`) {
		t.Errorf("formulaire refusé : %.300q", body)
	}
	if _, body = get(t, h, "/ng/agenda/nouveau", map[string]string{"HX-Request": "true"}); !strings.Contains(body, `name="evenement" value=""`) {
		t.Errorf("nouveau : %.300q", body)
	}
	f.Set("evenement", e.ID)
	sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", f)
	if excluded != "uid-"+e.ID {
		t.Errorf("exclu : %q", excluded)
	}
	// A whole day has no suggestion.
	f.Set("jourentier", "1")
	if _, body = sendScript(t, h, "/ng/agenda/dispos", "/ng/agenda", f); strings.Contains(body, "Libres pour tous") || strings.Contains(body, "Aucun créneau") {
		t.Errorf("toute la journée : %.300q", body)
	}
}

// The hours shown: the working day, or 8 to 18 on a day off, widened to the event, whole hours.
func TestGridHours(t *testing.T) {
	loc := time.UTC
	day := time.Date(2026, 11, 5, 0, 0, 0, 0, loc)
	at := func(h, m int) time.Time { return time.Date(2026, 11, 5, h, m, 0, 0, loc) }
	work := mail.WorkDay{On: true, Start: 9 * 60, End: 17*60 + 30}
	for _, c := range []struct {
		work     mail.WorkDay
		e        mail.Event
		from, to int
	}{
		{work, mail.Event{Start: at(10, 0), End: at(11, 0)}, 9 * 60, 18 * 60},
		{work, mail.Event{Start: at(7, 30), End: at(8, 0)}, 7 * 60, 18 * 60},
		{work, mail.Event{Start: at(18, 15), End: at(19, 10)}, 9 * 60, 20 * 60},
		{work, mail.Event{Start: at(23, 0), End: at(23, 0).Add(3 * time.Hour)}, 9 * 60, 24 * 60},
		{mail.WorkDay{}, mail.Event{Start: at(10, 0), End: at(11, 0)}, 8 * 60, 18 * 60},
		{work, mail.Event{Start: at(6, 0), End: at(7, 0), WholeDay: true}, 9 * 60, 18 * 60},
		{work, mail.Event{Start: day.AddDate(0, 0, 1).Add(6 * time.Hour), End: day.AddDate(0, 0, 1).Add(7 * time.Hour)}, 9 * 60, 18 * 60},
	} {
		if from, to := gridHours(c.work, c.e, day, loc); from != c.from || to != c.to {
			t.Errorf("%v %v–%v : %d–%d", c.work, c.e.Start.Format("15:04"), c.e.End.Format("15:04"), from, to)
		}
	}
}

// Away, then busy, then tentative, then unknown, then free; a slot touching the span does not count.
func TestStateOver(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 11, 5, h, 0, 0, 0, time.UTC) }
	slots := []mail.Slot{{Start: at(9), End: at(10), State: "n"}, {Start: at(9), End: at(11), State: "t"}, {Start: at(10), End: at(11), State: "b"}, {Start: at(10), End: at(12), State: "u"}}
	for _, c := range []struct {
		a, b int
		want string
	}{{8, 9, "libre"}, {9, 10, "provisoire"}, {10, 11, "absent"}, {12, 13, "libre"}} {
		if got := stateOver(slots, at(c.a), at(c.b)); got != c.want {
			t.Errorf("%d–%d : %s", c.a, c.b, got)
		}
	}
	if got := stateOver(slots[:1], at(9), at(10)); got != "inconnu" {
		t.Errorf("inconnu : %s", got)
	}
	if got := stateOver(slots[1:3], at(10), at(11)); got != "occupe" {
		t.Errorf("occupé : %s", got)
	}
}

// Never before now, never over the slot before, five at most, a day's working hours only.
func TestSuggest(t *testing.T) {
	loc := time.UTC
	prefs := mail.DefaultCalendarPrefs()
	day := time.Date(2026, 11, 5, 0, 0, 0, 0, loc) // a Thursday
	people := []plannedPerson{{"a", "A", "", true}, {"b", "B", "facultatif", false}}
	busy := map[string][]mail.Slot{"a": {{Start: day.Add(13 * time.Hour), End: day.Add(15 * time.Hour), State: "b"},
		{Start: day.Add(32 * time.Hour), End: day.Add(33 * time.Hour), State: "t"}},
		"b": {{Start: day.Add(15 * time.Hour), End: day.Add(17 * time.Hour), State: "b"}}}
	now := day.Add(12*time.Hour + 10*time.Minute)
	got := suggest(french, people, busy, prefs, day, now, 90*time.Minute, loc)
	var starts []string
	for _, s := range got {
		starts = append(starts, s.Start+"/"+s.End)
	}
	// Friday, a is tentative from 8:00 to 9:00: that is taken too.
	if !slices.Equal(starts, []string{"2026-11-05T15:00/2026-11-05T16:30", "2026-11-06T09:00/2026-11-06T10:30", "2026-11-06T10:30/2026-11-06T12:00",
		"2026-11-06T12:00/2026-11-06T13:30", "2026-11-06T13:30/2026-11-06T15:00"}) {
		t.Errorf("%q", starts)
	}
	if got := suggest(french, people, busy, prefs, day, now, 0, loc); got != nil {
		t.Errorf("sans durée : %v", got)
	}
	if got := suggest(french, people, busy, prefs, day, now, 10*time.Hour, loc); got != nil {
		t.Errorf("plus long que la journée : %v", got)
	}
}

// A whole day says so; whole days, by their dates; hours, by their hours.
func TestBusyText(t *testing.T) {
	loc := time.UTC
	day := time.Date(2026, 11, 12, 0, 0, 0, 0, loc)
	for _, c := range []struct {
		slot mail.Slot
		want string
	}{
		{mail.Slot{Start: day, End: day.AddDate(0, 0, 1), State: "u"}, "Absent toute la journée"},
		{mail.Slot{Start: day, End: day.AddDate(0, 0, 3), State: "b"}, "Occupé du 12 novembre au 14 novembre"},
		{mail.Slot{Start: day.Add(10 * time.Hour), End: day.Add(11 * time.Hour), State: "t"}, "Peut-être occupé de 10:00 à 11:00"},
		{mail.Slot{Start: day, End: day.Add(11 * time.Hour), State: "b"}, "Occupé de 00:00 à 11:00"},
	} {
		if got := busyText(french, c.slot, loc); got != c.want {
			t.Errorf("%s", got)
		}
	}
}

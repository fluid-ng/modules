// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"testing"
	"time"
)

// The location as Classic writes and reads it: rooms as addresses, then the text, « ; » between.
func TestPlaceOf(t *testing.T) {
	rooms := []Participant{{Name: "Salle Monet", Email: "salle-monet@exemple.fr"}, {Email: "salle-renoir@exemple.fr"}}
	place := PlaceOf(rooms, " Bureau 2 ")
	if place != `"Salle Monet" <salle-monet@exemple.fr>; <salle-renoir@exemple.fr>; Bureau 2` {
		t.Errorf("%q", place)
	}
	if got := TypedPlace(place, rooms); got != "Bureau 2" {
		t.Errorf("texte : %q", got)
	}
	if got := TypedPlace("Salle Monet; Bureau 2; salle-renoir@exemple.fr", rooms); got != "Bureau 2" {
		t.Errorf("noms et adresses nus : %q", got)
	}
	if PlaceOf(nil, "Bureau 2") != "Bureau 2" || PlaceOf(rooms[:1], "") != `"Salle Monet" <salle-monet@exemple.fr>` {
		t.Error("un seul côté")
	}
	if got := PlaceLabel(place); got != "Salle Monet; salle-renoir@exemple.fr; Bureau 2" {
		t.Errorf("affiché : %q", got)
	}
	if PlaceLabel("Bureau 2; Paris") != "Bureau 2; Paris" || PlaceLabel("") != "" {
		t.Error("un lieu tapé reste tel quel")
	}
	if !IsRoom(place, Participant{Email: "SALLE-MONET@exemple.fr"}) || !IsRoom("Salle Monet", Participant{Name: "Salle Monet", Email: "x@exemple.fr"}) ||
		IsRoom(place, Participant{Name: "Vidéoprojecteur", Email: "videoprojecteur@exemple.fr"}) {
		t.Error("salle ou équipement")
	}
}

// Four periods of a series, as Classic checks, never past its last day; a single event, its end.
func TestConflictHorizon(t *testing.T) {
	start := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	e := Event{Start: start, End: start.Add(time.Hour)}
	for f, want := range map[string]time.Time{"": start.Add(time.Hour), "DAI": start.AddDate(0, 0, 8), "WEE": start.AddDate(0, 0, 56), "MON": start.AddDate(0, 8, 0), "YEA": start.AddDate(8, 0, 0)} {
		e.Frequence, e.Interval = f, 2
		if got := ConflictHorizon(e); !got.Equal(want) {
			t.Errorf("%q : %v", f, got)
		}
	}
	e.Frequence, e.EndSeries = "WEE", start.AddDate(0, 0, 10)
	if got := ConflictHorizon(e); !got.Equal(start.AddDate(0, 0, 11)) {
		t.Errorf("dernier jour : %v", got)
	}
}

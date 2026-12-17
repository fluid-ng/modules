// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"reflect"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A subscribed calendar as Classic creates it, read back with its address, synchronized; what the
// server cannot read is said so, the name's refusals stay the name's.
func TestCalendarFeed(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"CreateFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "300"}}}),
		"FolderAction": fixed(map[string]any{"action": map[string]any{"id": "300", "op": "sync"}}),
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
			map[string]any{"id": "10", "name": "Calendar", "view": "appointment", "f": "#"},
			map[string]any{"id": "300", "name": "Jours fériés", "view": "appointment", "f": "b#", "url": "webcal://calendrier.exemple.fr/feries.ics"},
		}}}}),
	})
	if err := s.SubscribeCalendar(ctxSession, "Jours fériés", "orange", "webcal://calendrier.exemple.fr/feries.ics", true); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"name": "Jours fériés", "l": "1", "view": "appointment", "f": "b#", "color": float64(9), "url": "webcal://calendrier.exemple.fr/feries.ics"}
	if got := f.last("CreateFolder").Body["folder"]; !reflect.DeepEqual(got, want) {
		t.Errorf("création : %v", got)
	}
	_ = s.SubscribeCalendar(ctxSession, "Autre", "bleu", "https://exemple.fr/a.ics", false)
	if got := f.last("CreateFolder").Body["folder"].(map[string]any); got["f"] != "#" || got["color"] != float64(1) {
		t.Errorf("dans les disponibilités : %v", got)
	}
	l, err := s.Calendars(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	feeds := map[string]string{}
	for _, c := range l {
		feeds[c.ID] = c.Feed
	}
	if feeds["300"] != "webcal://calendrier.exemple.fr/feries.ics" || feeds["10"] != "" {
		t.Errorf("adresses : %v", feeds)
	}
	if err := s.SyncCalendar(ctxSession, "300"); err != nil {
		t.Fatal(err)
	}
	if got := f.last("FolderAction").Body["action"]; !reflect.DeepEqual(got, map[string]any{"id": "300", "op": "sync"}) {
		t.Errorf("synchronisation : %v", got)
	}
	f.responses["CreateFolder"] = fixed(namedFault{"service.RESOURCE_UNREACHABLE", "unreachable"})
	if err := s.SubscribeCalendar(ctxSession, "X", "bleu", "https://ailleurs.invalid/x.ics", false); !errors.Is(err, mail.ErrUnreadable) {
		t.Errorf("adresse illisible : %v", err)
	}
	f.responses["CreateFolder"] = fixed(newFault("mail.ALREADY_EXISTS"))
	if err := s.SubscribeCalendar(ctxSession, "X", "bleu", "https://ailleurs.invalid/x.ics", false); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("nom pris : %v", err)
	}
	f.responses["FolderAction"] = fixed(newFault("service.FAILURE"))
	if err := s.SyncCalendar(ctxSession, "300"); !errors.Is(err, mail.ErrUnreadable) {
		t.Errorf("relecture : %v", err)
	}
}

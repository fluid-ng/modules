// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func settingsPost(t *testing.T, h http.Handler, section string, form url.Values) (*http.Response, string) {
	t.Helper()
	form.Set("csrf", tokenCSRFTest)
	return submit(t, h, http.MethodPost, "/ng/reglages/"+section, map[string]string{cookieCSRF: tokenCSRFTest}, form, nil)
}

// Réglages › Général: the account's zone, chosen among those the server knows, as Classic.
func TestTimezoneSetting(t *testing.T) {
	s, h, _ := tasksAtTime(t, nil)
	_, page := get(t, h, "/ng/reglages/general", nil)
	for _, want := range []string{`<form class="carte" id="fuseau" method="post" action="/ng/reglages/fuseau">`, `<option value="UTC" selected>UTC&#43;00:00 · Temps universel coordonné</option>`,
		`<option value="Europe/Paris">UTC&#43;01:00 · Paris</option>`, "Il est 12:00 dans ce fuseau.", "data-fuseau-appareil"} {
		if !strings.Contains(page, want) {
			t.Errorf("manque %s", want)
		}
	}
	if res, _ := settingsPost(t, h, "fuseau", url.Values{"fuseau": {"Europe/Paris"}}); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/general?ok=fuseau" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if loc := s.Timezone(t.Context()); loc.String() != "Europe/Paris" {
		t.Errorf("fuseau : %v", loc)
	}
	if _, page = get(t, h, "/ng/reglages/general?ok=fuseau", nil); !strings.Contains(page, "Fuseau horaire enregistré.") || !strings.Contains(page, "Il est 13:00 dans ce fuseau.") ||
		!strings.Contains(page, `<option value="Europe/Paris" selected>`) {
		t.Error("après l'enregistrement")
	}
	// Not one the server knows: refused, nothing changes.
	res, body := settingsPost(t, h, "fuseau", url.Values{"fuseau": {"Asia/Calcutta"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Ce fuseau horaire n’est pas proposé.") || s.Timezone(t.Context()).String() != "Europe/Paris" {
		t.Errorf("refus : %d", res.StatusCode)
	}
	// Set elsewhere, a zone the list lacks is shown as it is, and saved untouched.
	if err := s.WriteTimezone(t.Context(), "Asia/Calcutta"); err != nil {
		t.Fatal(err)
	}
	if _, page = get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `<option value="Asia/Calcutta" selected>UTC&#43;05:30 · Asia/Calcutta</option>`) {
		t.Error("le fuseau du compte n'est pas montré")
	}
	if res, _ = settingsPost(t, h, "fuseau", url.Values{"fuseau": {"Asia/Calcutta"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("inchangé : %d", res.StatusCode)
	}
}

// The list goes from west to east, by the offset outside summer time, as Classic's.
func TestTimezoneChoices(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	l := timezoneChoices(french, "Europe/Brussels", now)
	if len(l) != len(timezonesOffered) || l[0].ID != "Etc/GMT+12" || l[0].Label != "UTC−12:00 · Ligne de changement de date, ouest" || l[len(l)-1].ID != "Pacific/Kiritimati" {
		t.Fatalf("%d : %+v … %+v", len(l), l[0], l[len(l)-1])
	}
	selected := 0
	for i, c := range l {
		if i > 0 && c.offset < l[i-1].offset {
			t.Errorf("%s avant %s", l[i-1].ID, c.ID)
		}
		if c.Selected {
			selected++
		}
		if c.offset == 0 && c.ID != "UTC" && !strings.HasPrefix(c.Label, "UTC+00:00 · ") {
			t.Errorf("%s sans décalage : la zone ne se charge pas", c.ID)
		}
	}
	if selected != 1 {
		t.Errorf("%d choisis", selected)
	}
	for id, want := range map[string]string{"Australia/Sydney": "UTC+10:00", "America/St_Johns": "UTC−03:30", "Asia/Kathmandu": "UTC+05:45", "Europe/London": "UTC+00:00"} {
		if off, ok := standardOffset(id, 2026); !ok || offsetLabel(off) != want {
			t.Errorf("%s : %s", id, offsetLabel(off))
		}
	}
	if _, ok := standardOffset("Nulle/Part", 2026); ok {
		t.Error("une zone inconnue a un décalage")
	}
	if l = timezoneChoices(french, "", now); len(l) != len(timezonesOffered) {
		t.Errorf("sans fuseau : %d", len(l))
	}
}

// failingTimezone is a server whose time zone pref cannot be read.
type failingTimezone struct {
	*demo.Store
	err error
}

func (f failingTimezone) TimezoneID(context.Context) (string, error) { return "", f.err }

// Unreadable, the card is not offered, the rest of the section opens; a session gone, nothing.
func TestTimezoneSettingFailing(t *testing.T) {
	_, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return failingTimezone{s, errors.New("panne")} })
	if res, page := get(t, h, "/ng/reglages/general", nil); res.StatusCode != http.StatusOK || strings.Contains(page, `id="fuseau"`) || !strings.Contains(page, `id="liste"`) {
		t.Errorf("%d", res.StatusCode)
	}
	if res, _ := settingsPost(t, h, "fuseau", url.Values{"fuseau": {"Europe/Paris"}}); res.StatusCode < 400 {
		t.Errorf("écriture sans lecture : %d", res.StatusCode)
	}
}

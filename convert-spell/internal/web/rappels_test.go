// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// serverAtTime is the demo with a clock the test moves. The demo starts at 12:00: the reminder of
// « Appel avec le fournisseur » (12:15, 15 min before) is due.
func serverAtTime(t *testing.T) (http.Handler, *time.Time) {
	t.Helper()
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	s, err := New(demo.New(now), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	clock := now
	s.now = func() time.Time { return clock }
	return s.Handler(), &clock
}

func reminderPost(t *testing.T, h http.Handler, target string, form url.Values) (*http.Response, string) {
	t.Helper()
	form.Set("csrf", tokenCSRFTest)
	return submit(t, h, http.MethodPost, target, map[string]string{cookieCSRF: tokenCSRFTest}, form, map[string]string{"HX-Request": "true"})
}

const reminderSupplier = "Appel avec le fournisseur"

func TestRemindersOnEveryPage(t *testing.T) {
	_, h := serverAccount(t)
	for _, page := range []string{"/ng/", "/ng/agenda", "/ng/contacts/c/7", "/ng/taches/l/15"} {
		if _, body := get(t, h, page, nil); !strings.Contains(body, `<section id="rappels" class="rappels" hidden hx-get="/ng/rappels" hx-trigger="load, rappels from:body" hx-swap="outerHTML">`) {
			t.Errorf("%s : pas de rappels", page)
		}
	}
}

func TestReminderDueThenSnoozed(t *testing.T) {
	h, clock := serverAtTime(t)
	_, body := get(t, h, "/ng/rappels", nil)
	for _, want := range []string{reminderSupplier, "12:15, dans 15 min · Téléphone", `hx-post="/ng/rappels/ev-rappel/plus-tard"`,
		`hx-post="/ng/rappels/ev-rappel/ignorer"`, `href="/ng/agenda?d=2026-11-04"`, `hx-trigger="load delay:900s, rappels from:body"`, `<option value="10">10 min</option>`} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %s", want)
		}
	}
	if strings.Contains(body, " hidden") {
		t.Error("un rappel dû reste caché")
	}
	// Put off ten minutes: it goes, and the block asks again when it falls due.
	res, body := reminderPost(t, h, "/ng/rappels/ev-rappel/plus-tard", url.Values{"minutes": {"10"}})
	if res.StatusCode != http.StatusOK || strings.Contains(body, reminderSupplier) || !strings.Contains(body, `load delay:600s`) || !strings.Contains(body, " hidden") {
		t.Fatalf("plus tard : %d %s", res.StatusCode, body)
	}
	*clock = clock.Add(10 * time.Minute)
	if _, body = get(t, h, "/ng/rappels", nil); !strings.Contains(body, reminderSupplier) || !strings.Contains(body, "12:15, dans 5 min") {
		t.Errorf("le rappel ne revient pas : %s", body)
	}
	// Closed: it does not come back.
	if _, body = reminderPost(t, h, "/ng/rappels/ev-rappel/ignorer", url.Values{}); strings.Contains(body, reminderSupplier) {
		t.Error("ignoré, il reste")
	}
	*clock = clock.Add(time.Hour)
	if _, body = get(t, h, "/ng/rappels", nil); strings.Contains(body, reminderSupplier) {
		t.Error("ignoré, il revient")
	}
}

// Only what is due is touched, and only as offered.
func TestReminderActionsChecked(t *testing.T) {
	h, _ := serverAtTime(t)
	if res, _ := reminderPost(t, h, "/ng/rappels/ev-rappel/plus-tard", url.Values{"minutes": {"7"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("délai libre : %d", res.StatusCode)
	}
	if res, _ := reminderPost(t, h, "/ng/rappels/ev-rappel/effacer", url.Values{}); res.StatusCode != http.StatusNotFound {
		t.Errorf("geste inconnu : %d", res.StatusCode)
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/rappels/ev-rappel/ignorer", nil, url.Values{}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
	// ev1 has a reminder, but not due: closing it from a forged form does nothing.
	reminderPost(t, h, "/ng/rappels/ignorer", url.Values{"id": {"ev1"}})
	if _, body := get(t, h, "/ng/rappels", nil); !strings.Contains(body, reminderSupplier) {
		t.Error("« Tout ignorer » sans l'identifiant a touché au rappel dû")
	}
	if _, body := reminderPost(t, h, "/ng/rappels/ignorer", url.Values{"id": {"ev-rappel"}}); strings.Contains(body, reminderSupplier) {
		t.Error("« Tout ignorer »")
	}
}

func TestReminderWhen(t *testing.T) {
	loc := time.FixedZone("Paris", 3600)
	now := time.Date(2026, 11, 4, 9, 50, 0, 0, loc)
	at := func(d, h, m int) time.Time { return time.Date(2026, 11, d, h, m, 0, 0, loc) }
	for _, c := range []struct {
		r    mail.Reminder
		want string
	}{
		{mail.Reminder{Start: at(4, 10, 0)}, "10:00, dans 10 min"},
		{mail.Reminder{Start: at(4, 14, 0)}, "Aujourd’hui, 14:00"},
		{mail.Reminder{Start: at(5, 9, 0)}, "Demain, 09:00"},
		{mail.Reminder{Start: at(9, 9, 0)}, "Lundi 9 novembre, 09:00"},
		{mail.Reminder{Start: at(4, 9, 30)}, "A commencé à 09:30"},
		{mail.Reminder{Start: at(3, 9, 30)}, "Hier, 09:30"},
		{mail.Reminder{Start: time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC), WholeDay: true}, "Demain, toute la journée"},
		{mail.Reminder{}, ""},
	} {
		if got := reminderWhen(french, c.r, now, loc); got != c.want {
			t.Errorf("%v : %q, attendu %q", c.r.Start, got, c.want)
		}
	}
}

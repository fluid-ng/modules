// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// countedTicks is an account with a calendar in the trash, which tells which calendars were ticked
// or unticked.
type countedTicks struct {
	*demo.Store
	ticked *[]string
}

func (s countedTicks) Calendars(ctx context.Context) ([]mail.Folder, error) {
	l, err := s.Store.Calendars(ctx)
	return append(l, mail.Folder{ID: "900", Name: "Ancien", View: "appointment", Trash: true}), err
}

func (s countedTicks) TickCalendar(ctx context.Context, id string, ticked bool) error {
	*s.ticked = append(*s.ticked, id)
	return s.Store.TickCalendar(ctx, id, ticked)
}

// ticks gives the calendars shown, in the column's order.
func ticks(t *testing.T, s mail.Store) []string {
	t.Helper()
	l, err := s.Calendars(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range l {
		if a.Ticked && !a.Trash {
			out = append(out, a.ID)
		}
	}
	return out
}

// « Tout cocher » and « Tout décocher », as Classic's calendars header: every calendar of the column,
// own and shared, only those that change, never the trash's; the header offers what is left to do.
func TestTickAllCalendars(t *testing.T) {
	var called []string
	store := countedTicks{serverStore(t), &called}
	h := serverWith(t, store)
	if _, page := get(t, h, "/ng/agenda", nil); !strings.Contains(page, `hx-vals='{"coche":""}' hx-swap="none" aria-label="Tout décocher"`) || strings.Contains(page, `aria-label="Tout cocher"`) {
		t.Error("tous cochés : « Tout décocher »")
	}
	if err := store.TickCalendar(t.Context(), "258", false); err != nil {
		t.Fatal(err)
	}
	called = nil
	if _, page := get(t, h, "/ng/agenda", nil); !strings.Contains(page, `hx-post="/ng/agenda/cocher" hx-vals='{"coche":"1"}' hx-swap="none" aria-label="Tout cocher"`) {
		t.Error("un décoché : « Tout cocher »")
	}
	res, _ := sendScript(t, h, "/ng/agenda/cocher", "/ng/agenda?vue=semaine", url.Values{"coche": {"1"}})
	if res.StatusCode != http.StatusNoContent || res.Header.Get("HX-Redirect") != "/ng/agenda?vue=semaine" || !slices.Equal(called, []string{"258"}) ||
		!slices.Equal(ticks(t, store), []string{mail.PrimaryCalendar, "258"}) {
		t.Errorf("tout cocher : %d %v ; appelés %v ; cochés %v", res.StatusCode, res.Header, called, ticks(t, store))
	}
	called = nil
	if res, _ := sendScript(t, h, "/ng/agenda/cocher", "/ng/agenda", url.Values{"coche": {""}}); res.StatusCode != http.StatusNoContent || len(ticks(t, store)) != 0 ||
		!slices.Equal(called, []string{mail.PrimaryCalendar, "258"}) {
		t.Errorf("tout décocher : %d ; appelés %v ; cochés %v", res.StatusCode, called, ticks(t, store))
	}
	if _, page := get(t, h, "/ng/agenda", nil); !strings.Contains(page, `aria-label="Tout cocher"`) || strings.Contains(page, `aria-label="Tout décocher"`) {
		t.Error("aucun coché : « Tout cocher »")
	}
	// Without the token, nothing.
	called = nil
	r := httptest.NewRequest(http.MethodPost, "/ng/agenda/cocher", strings.NewReader("coche=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || len(called) != 0 {
		t.Errorf("sans jeton : %d, appelés %v", w.Code, called)
	}
}

// noCalendar is an account whose column has no calendar but in the trash.
type noCalendar struct{ *demo.Store }

func (s noCalendar) Calendars(context.Context) ([]mail.Folder, error) {
	return []mail.Folder{{ID: "900", Name: "Ancien", View: "appointment", Trash: true}}, nil
}

// An empty column offers neither.
func TestTickAllEmpty(t *testing.T) {
	if _, page := get(t, serverWith(t, noCalendar{serverStore(t)}), "/ng/agenda", nil); strings.Contains(page, "/agenda/cocher") {
		t.Error("aucun agenda : ni cocher ni décocher")
	}
}

// The palette of the calendar offers both, as the header's menu in Classic.
func TestTickAllPalette(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?module=agenda", nil)
	for _, want := range []string{`hx-post="/ng/agenda/cocher" hx-vals="{&#34;coche&#34;:&#34;1&#34;}" hx-swap="none"`, "Cocher tous les agendas",
		`hx-post="/ng/agenda/cocher" hx-vals="{&#34;coche&#34;:&#34;&#34;}" hx-swap="none"`, "Décocher tous les agendas"} {
		if !strings.Contains(body, want) {
			t.Errorf("palette : manque %s", want)
		}
	}
	if _, body := get(t, h, "/ng/palette?module=contacts", nil); strings.Contains(body, "tous les agendas") {
		t.Error("hors de l'agenda : rien")
	}
}

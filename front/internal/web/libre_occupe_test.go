// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

// Classic's « Exclure du libre/occupé », a box per own calendar: unticked, it counts no more;
// ticked again, it counts. A calendar shared with the account is not offered.
func TestBusyCalendars(t *testing.T) {
	account, h := serverAccount(t)
	received, _ := account.SharesReceived(t.Context())
	for _, p := range received {
		if p.View == "appointment" {
			if err := account.Mount(t.Context(), p); err != nil {
				t.Fatal(err)
			}
		}
	}
	var shared string
	l, _ := account.Calendars(t.Context())
	for _, f := range l {
		if f.Link {
			shared = f.ID
		}
	}
	if shared == "" {
		t.Fatal("aucun agenda partagé monté")
	}
	_, page := get(t, h, "/ng/reglages/agenda", nil)
	if strings.Contains(page, `name="compte" value="`+shared+`"`) {
		t.Error("un agenda partagé n'est pas à l'agenda du compte")
	}
	for _, want := range []string{`id="libre-occupe"`, `name="compte" value="10" checked> Agenda`, `name="compte" value="258" checked> Équipe`,
		"ni pour « Qui peut voir mes heures occupées et libres », ni par un agenda partagé avec l’accès au libre/occupé"} {
		if !strings.Contains(page, want) {
			t.Fatalf("carte sans %q", want)
		}
	}
	counts := func() map[string]bool {
		l, _ := account.Calendars(t.Context())
		out := map[string]bool{}
		for _, f := range l {
			out[f.ID] = !f.NoFreeBusy
		}
		return out
	}
	res, _ := settingsPost(t, h, "libre-occupe", url.Values{"compte": {"10", "inconnu"}}) // the share unticked: left as it is
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/agenda?ok=libre-occupe#libre-occupe" {
		t.Fatalf("%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if c := counts(); !c["10"] || c["258"] || !c[shared] {
		t.Errorf("décoché : %v", c)
	}
	if _, page = get(t, h, "/ng/reglages/agenda?ok=libre-occupe", nil); !strings.Contains(page, `name="compte" value="258"> Équipe`) || !strings.Contains(page, "Heures occupées enregistrées.") {
		t.Errorf("relu :\n%s", page)
	}
	if res, _ = settingsPost(t, h, "libre-occupe", url.Values{"compte": {"10", "258"}}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if c := counts(); !c["10"] || !c["258"] {
		t.Errorf("recoché : %v", c)
	}
	if res, _ := submit(t, h, http.MethodPost, "/ng/reglages/libre-occupe", nil, url.Values{}, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sans jeton : %d", res.StatusCode)
	}
}

// Only what changed is written: the same boxes again ask the server nothing.
func TestBusyCalendarsUnchanged(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	written := 0
	s, err := New(excluding{account, &written}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	for _, boxes := range [][]string{{"10", "258"}, {"10"}, {"10"}} {
		if res, _ := settingsPost(t, h, "libre-occupe", url.Values{"compte": boxes}); res.StatusCode != http.StatusSeeOther {
			t.Fatal(res.StatusCode)
		}
	}
	if written != 1 {
		t.Errorf("%d écritures, attendu 1", written)
	}
}

// excluding is the demo that counts what is written.
type excluding struct {
	*demo.Store
	n *int
}

func (e excluding) ExcludeFreeBusy(ctx context.Context, id string, excluded bool) error {
	*e.n++
	return e.Store.ExcludeFreeBusy(ctx, id, excluded)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// feedStore notes the free/busy choice, and can find every address unreadable.
type feedStore struct {
	*demo.Store
	excluded   *bool
	unreadable bool
}

func (f feedStore) SubscribeCalendar(ctx context.Context, name, color, address string, exclude bool) error {
	*f.excluded = exclude
	if f.unreadable {
		return mail.ErrUnreadable
	}
	return f.Store.SubscribeCalendar(ctx, name, color, address, exclude)
}

func (f feedStore) SyncCalendar(ctx context.Context, id string) error {
	if f.unreadable {
		return mail.ErrUnreadable
	}
	return f.Store.SyncCalendar(ctx, id)
}

// The form of Classic's « Ajouter un agenda externe » for an iCalendar address: the calendar made
// with its address, read again on demand; what is refused comes back in the form, as typed.
func TestSubscribeCalendar(t *testing.T) {
	var excluded bool
	account, h, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return feedStore{Store: s, excluded: &excluded} })
	if _, page := get(t, h, "/ng/agenda", nil); !strings.Contains(page, `href="/ng/agenda/abonnement" aria-label="S’abonner à un agenda externe"`) {
		t.Error("pas de lien dans la colonne")
	}
	if res, page := get(t, h, "/ng/agenda/abonnement", nil); res.StatusCode != 200 || !strings.Contains(page, `name="adresse" type="url"`) || !strings.Contains(page, `name="dispo"`) {
		t.Fatalf("formulaire : %d", res.StatusCode)
	}
	res, _ := sendForm(t, h, "/ng/agenda/abonnement", url.Values{"nom": {" Jours fériés "}, "adresse": {" webcal://calendrier.exemple.fr/feries.ics "}, "dispo": {"1"}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/agenda?ok=abonnement" || !excluded {
		t.Fatalf("abonnement : %d %q %v", res.StatusCode, res.Header.Get("Location"), excluded)
	}
	calendars, _ := account.Calendars(t.Context())
	var feed mail.Folder
	for _, c := range calendars {
		if c.Name == "Jours fériés" {
			feed = c
		}
	}
	if feed.Feed != "webcal://calendrier.exemple.fr/feries.ics" || !feed.Ticked {
		t.Fatalf("agenda : %+v", feed)
	}
	if _, page := get(t, h, "/ng/agenda?ok=abonnement", nil); !strings.Contains(page, "Agenda ajouté : le serveur le relira de lui-même.") {
		t.Error("confirmation")
	}
	// Its actions offer to read it again; an ordinary calendar's do not.
	if _, pal := get(t, h, "/ng/palette?mode=dossier&dossier="+feed.ID, nil); !strings.Contains(pal, "Relire depuis son adresse") || !strings.Contains(pal, "webcal://calendrier.exemple.fr/feries.ics") ||
		!strings.Contains(pal, `hx-post="/ng/agenda/a/`+feed.ID+`/actualiser"`) {
		t.Errorf("palette : %.1500s", pal)
	}
	if _, pal := get(t, h, "/ng/palette?mode=dossier&dossier=10", nil); strings.Contains(pal, "Relire") {
		t.Error("un agenda ordinaire ne se relit pas")
	}
	if res, _ = sendForm(t, h, "/ng/agenda/a/"+feed.ID+"/actualiser", nil); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/agenda?ok=actualise" {
		t.Errorf("relecture : %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ = sendForm(t, h, "/ng/agenda/a/10/actualiser", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("agenda ordinaire : %d", res.StatusCode)
	}
	// Refused: the address, the name, a name taken; the form keeps what was typed.
	for _, c := range []struct {
		form url.Values
		says string
	}{
		{url.Values{"nom": {"Sport"}, "adresse": {"ftp://exemple.fr/a.ics"}}, "commence par https://"},
		{url.Values{"nom": {"Sport"}, "adresse": {"calendrier.exemple.fr/a.ics"}}, "commence par https://"},
		{url.Values{"nom": {""}, "adresse": {"https://exemple.fr/a.ics"}}, ""},
		{url.Values{"nom": {"Jours fériés"}, "adresse": {"https://exemple.fr/a.ics"}}, french.T(alreadyTaken)},
	} {
		res, body := sendForm(t, h, "/ng/agenda/abonnement", c.form)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `class="erreur" role="alert"`) || !strings.Contains(body, c.says) ||
			!strings.Contains(body, `value="`+c.form.Get("adresse")+`"`) {
			t.Errorf("%v : %d %.300s", c.form, res.StatusCode, body)
		}
	}
	// An address the server cannot read.
	accountU, hu, _ := tasksAtTime(t, func(s *demo.Store) mail.Store { return feedStore{Store: s, excluded: &excluded, unreadable: true} })
	if res, body := sendForm(t, hu, "/ng/agenda/abonnement", url.Values{"nom": {"Sport"}, "adresse": {"https://exemple.fr/a.ics"}}); res.StatusCode != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "Le serveur n’a pas pu lire cet agenda") || excluded {
		t.Errorf("illisible : %d", res.StatusCode)
	}
	// The front's own checks, before the server: a name displayed already (the main calendar is
	// « Calendar » on the server), a calendar without an address.
	if res, body := sendForm(t, hu, "/ng/agenda/abonnement", url.Values{"nom": {"Agenda"}, "adresse": {"https://exemple.fr/a.ics"}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(alreadyTaken)) {
		t.Errorf("nom affiché déjà pris : %d", res.StatusCode)
	}
	if res, _ := sendForm(t, hu, "/ng/agenda/a/10/actualiser", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("agenda sans adresse : %d", res.StatusCode)
	}
	// Read again from the palette (htmx): the page follows; an address that no longer answers is said so.
	if res, _ = sendScript(t, h, "/ng/agenda/a/"+feed.ID+"/actualiser", "/ng/agenda", nil); res.Header.Get("HX-Redirect") != "/ng/agenda?ok=actualise" {
		t.Errorf("relecture par la palette : %d %v", res.StatusCode, res.Header)
	}
	_ = accountU.SubscribeCalendar(t.Context(), "Ailleurs", "bleu", "https://ailleurs.invalid/x.ics", false)
	calendars, _ = accountU.Calendars(t.Context())
	for _, c := range calendars {
		if c.Feed != "" {
			if res, body := sendForm(t, hu, "/ng/agenda/a/"+c.ID+"/actualiser", nil); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ne répond plus") {
				t.Errorf("relecture impossible : %d", res.StatusCode)
			}
		}
	}
}

func TestAddressFeed(t *testing.T) {
	for v, ok := range map[string]bool{"https://a.exemple.fr/x.ics": true, "HTTP://a.exemple.fr/x": true, "webcal://a.exemple.fr/x": true,
		"file:///chemin/agenda.ics": false, "file://serveur/x.ics": false, "ftp://exemple.fr/x.ics": false, "javascript:alert(1)": false, "a.exemple.fr/x.ics": false, "https://": false, "": false} {
		if _, got := addressFeed(v); got != ok {
			t.Errorf("%q : %v", v, got)
		}
	}
}

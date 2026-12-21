// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// frontStore counts the reads of the front's settings, and can fail them.
type frontStore struct {
	*demo.Store
	reads *int
	fail  bool
}

func (s frontStore) FrontPrefs(ctx context.Context) (mail.FrontPrefs, error) {
	*s.reads++
	if s.fail {
		return mail.FrontPrefs{}, errors.New("panne")
	}
	return s.Store.FrontPrefs(ctx)
}

func serverFront(t *testing.T, fail bool) (*demo.Store, *int, http.Handler) {
	t.Helper()
	account, reads := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), new(int)
	s, err := New(frontStore{Store: account, reads: reads, fail: fail}, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return account, reads, s.Handler()
}

// quickWhere says where an open conversation's quick reply is: « dessus » or « dessous » its
// messages, or « absente »; and the session's copy of the settings the page leaves, if any.
func quickWhere(t *testing.T, h http.Handler, cookie string) (string, *http.Cookie) {
	t.Helper()
	headers := map[string]string{}
	if cookie != "" {
		headers["Cookie"] = cookie
	}
	res, body := get(t, h, "/ng/d/2/m/3", headers)
	var kept *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == cookieFront {
			kept = c
		}
	}
	form, msgs := strings.Index(body, `<form class="rapide"`), strings.Index(body, `<div class="msgs">`)
	switch {
	case msgs < 0:
		t.Fatalf("pas de conversation ouverte :\n%.300s", body)
	case form < 0:
		if strings.Contains(body, "rapide-texte") || strings.Contains(body, `data-envoi="rapide"`) {
			t.Errorf("réponse rapide en partie là")
		}
		return "absente", kept
	case form < msgs:
		return "dessus", kept
	}
	return "dessous", kept
}

// The quick reply follows the conversation's order by default, as before the setting; chosen, it
// keeps its place whatever the order; turned off, nothing of it is sent. The account holds the
// choice: a page without the session's copy reads it, once, and leaves the copy.
func TestQuickReplyPlace(t *testing.T) {
	for _, c := range []struct {
		off          bool
		place, order string
		want         string
	}{
		{false, "", "", "dessus"}, {false, "", "ancien", "dessous"},
		{false, "dessous", "", "dessous"}, {false, "dessus", "ancien", "dessus"},
		{true, "", "", "absente"}, {true, "dessus", "", "absente"}, {true, "dessous", "", "absente"}, {true, "", "ancien", "absente"},
	} {
		account, reads, h := serverFront(t, false)
		if err := account.WriteQuickReply(context.Background(), c.off, c.place); err != nil {
			t.Fatal(err)
		}
		cookie := ""
		if c.order != "" {
			cookie = "front_ordre=" + c.order
		}
		got, kept := quickWhere(t, h, cookie)
		want := map[bool]string{true: "0", false: "1"}[c.off] + "-" + c.place + "-e--0--1-"
		if got != c.want || *reads != 1 || kept == nil || kept.Value != want || kept.MaxAge != 0 || !kept.HttpOnly {
			t.Errorf("%+v : %s, %d lectures, copie %+v", c, got, *reads, kept)
		}
	}
}

// Once read, the session's copy serves: no call more to open a mail, even if the account changed
// elsewhere since; an unreadable copy is read again. The account unreadable, the default.
func TestQuickReplyReadOncePerSession(t *testing.T) {
	account, reads, h := serverFront(t, false)
	if err := account.WriteQuickReply(context.Background(), true, ""); err != nil {
		t.Fatal(err)
	}
	if got, kept := quickWhere(t, h, "front_reglages=1-dessous-e--0--1-"); got != "dessous" || *reads != 0 || kept != nil {
		t.Errorf("copie de la session : %s, %d lectures", got, *reads)
	}
	if got, _ := quickWhere(t, h, "front_reglages=1-dessous"); got != "absente" || *reads != 1 {
		t.Errorf("copie illisible : %s, %d lectures", got, *reads)
	}
	// A copy of an earlier form, without the shortcuts' part, is read again from the account.
	if got, _ := quickWhere(t, h, "front_reglages=1-dessous-e--0--"); got != "absente" || *reads != 2 {
		t.Errorf("copie de l'ancienne forme : %s, %d lectures", got, *reads)
	}
	_, reads, h = serverFront(t, true)
	if got, kept := quickWhere(t, h, ""); got != "dessus" || *reads != 1 || kept != nil {
		t.Errorf("compte illisible : %s, %d lectures, copie %+v", got, *reads, kept)
	}
}

// Réglages › Général › Réponse rapide: written to the account, the session's copy dropped so that
// the next page reads it; an unknown choice is refused, nothing written. The card says the
// account's choice; unreadable, no card.
func TestQuickReplySetting(t *testing.T) {
	account, _, h := serverFront(t, false)
	save := func(on, place string) *http.Response {
		res, _ := submit(t, h, http.MethodPost, "/ng/reglages/rapide", map[string]string{cookieCSRF: tokenTest, cookieFront: "1--e-"},
			url.Values{"csrf": {tokenTest}, "rapide": {on}, "place": {place}}, nil)
		return res
	}
	dropped := func(res *http.Response) bool {
		for _, c := range res.Cookies() {
			if c.Name == cookieFront {
				return c.MaxAge < 0
			}
		}
		return false
	}
	for _, c := range []struct {
		on, place string
		want      mail.FrontPrefs
	}{{"non", "", mail.FrontPrefs{QuickOff: true}}, {"oui", "dessous", mail.FrontPrefs{QuickPlace: "dessous"}}, {"non", "dessus", mail.FrontPrefs{QuickOff: true, QuickPlace: "dessus"}}} {
		res := save(c.on, c.place)
		got, _ := account.FrontPrefs(context.Background())
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/general?ok=rapide" || !reflect.DeepEqual(got, c.want) || !dropped(res) {
			t.Errorf("%s %s : %d %q %+v", c.on, c.place, res.StatusCode, res.Header.Get("Location"), got)
		}
	}
	for _, c := range [][2]string{{"", ""}, {"peut-être", ""}, {"oui", "ailleurs"}, {"non", "Dessus"}} {
		if res := save(c[0], c[1]); res.StatusCode != http.StatusBadRequest || dropped(res) {
			t.Errorf("%q : %d", c, res.StatusCode)
		}
	}
	if got, _ := account.FrontPrefs(context.Background()); !reflect.DeepEqual(got, mail.FrontPrefs{QuickOff: true, QuickPlace: "dessus"}) {
		t.Errorf("un choix refusé a écrit : %+v", got)
	}
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `name="rapide" value="non" checked`) || !strings.Contains(page, `name="place" value="dessus" checked`) ||
		strings.Contains(page, `name="rapide" value="oui" checked`) || !strings.Contains(page, "Vaut pour le compte") {
		t.Errorf("la carte ne dit pas le choix du compte")
	}
	_, _, h = serverFront(t, true)
	if _, page = get(t, h, "/ng/reglages/general", nil); strings.Contains(page, `id="rapide"`) {
		t.Errorf("carte offerte sans le choix du compte")
	}
}

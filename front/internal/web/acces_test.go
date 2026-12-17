// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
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

// Réglages › Général › Autres clients de messagerie: Classic's choices for POP and IMAP, written
// for Classic too; « from now » is the moment of saving, kept until changed; unknown refused.
func TestExternalAccessSetting(t *testing.T) {
	account, h, _ := tasksAtTime(t, nil)
	_, page := get(t, h, "/ng/reglages/general", nil)
	for _, want := range []string{`name="pop" value="1" checked`, `name="depuis" value="tout" checked`, `name="suppression" value="delete" checked`,
		`name="indesirables" value="1">`, `name="imap" value="1" checked`} {
		if !strings.Contains(page, want) {
			t.Errorf("par défaut : absent %q", want)
		}
	}
	if strings.Contains(page, `value="garder"`) {
		t.Error("par défaut : une date gardée sans date")
	}
	form := url.Values{"depuis": {"maintenant"}, "suppression": {"read"}, "indesirables": {"1"}, "imap": {"1"}}
	res, _ := settingsPost(t, h, "acces", form)
	a, _ := account.ExternalAccess(t.Context())
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=acces") || a.Pop || !a.Imap ||
		!a.PopSince.Equal(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)) || a.PopDelete != mail.PopDeleteRead || !a.PopSpam {
		t.Fatalf("enregistrement : %d %+v", res.StatusCode, a)
	}
	_, page = get(t, h, "/ng/reglages/general?ok=acces", nil)
	for _, want := range []string{`name="pop" value="1">`, `name="depuis" value="garder" checked> Les mails reçus depuis le 4 novembre 2026 à 12:00`,
		`name="suppression" value="read" checked`, `name="indesirables" value="1" checked`, "Accès des autres clients enregistré."} {
		if !strings.Contains(page, want) {
			t.Errorf("relu : absent %q", want)
		}
	}
	// Kept, then back to everything; IMAP off.
	form = url.Values{"pop": {"1"}, "depuis": {"garder"}, "suppression": {"keep"}}
	if res, _ = settingsPost(t, h, "acces", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("garder : %d", res.StatusCode)
	}
	if a, _ = account.ExternalAccess(t.Context()); !a.Pop || a.Imap || a.PopSince.IsZero() || a.PopDelete != mail.PopDeleteKeep || a.PopSpam {
		t.Errorf("garder : %+v", a)
	}
	form.Set("depuis", "tout")
	if res, _ = settingsPost(t, h, "acces", form); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("tout : %d", res.StatusCode)
	}
	if a, _ = account.ExternalAccess(t.Context()); !a.PopSince.IsZero() {
		t.Errorf("tout : %+v", a)
	}
	for name, bad := range map[string]url.Values{
		"depuis inconnu":       {"depuis": {"hier"}, "suppression": {"keep"}},
		"depuis absent":        {"suppression": {"keep"}},
		"garder sans date":     {"depuis": {"garder"}, "suppression": {"keep"}},
		"suppression inconnue": {"depuis": {"tout"}, "suppression": {"burn"}},
		"suppression absente":  {"depuis": {"tout"}},
	} {
		if res, _ := settingsPost(t, h, "acces", bad); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%s : %d", name, res.StatusCode)
		}
	}
	if after, _ := account.ExternalAccess(t.Context()); after != a {
		t.Errorf("un refus a écrit : %+v", after)
	}
}

// noImap has no IMAP preference to offer.
type noImap struct{ *demo.Store }

func (n noImap) ExternalAccess(ctx context.Context) (mail.ExternalAccess, error) {
	a, err := n.Store.ExternalAccess(ctx)
	a.ImapOffered = false
	return a, err
}

// unreadableAccess cannot read them.
type unreadableAccess struct{ *demo.Store }

func (unreadableAccess) ExternalAccess(context.Context) (mail.ExternalAccess, error) {
	return mail.ExternalAccess{}, errors.New("GetInfo")
}

// What is not offered is neither shown nor accepted: POP without its feature, IMAP without its
// preference; neither, no card; unreadable, no card and nothing written.
func TestExternalAccessNotOffered(t *testing.T) {
	account, h := serverAccount(t)
	account.OfferPop(false)
	_, page := get(t, h, "/ng/reglages/general", nil)
	if !strings.Contains(page, `name="imap"`) || strings.Contains(page, `name="pop"`) || strings.Contains(page, `name="depuis"`) {
		t.Fatal("POP non offert : carte avec POP, ou sans IMAP")
	}
	for _, form := range []url.Values{{"pop": {"1"}, "imap": {"1"}}, {"depuis": {"tout"}}, {"suppression": {"keep"}}, {"indesirables": {"1"}}} {
		if res, _ := settingsPost(t, h, "acces", form); res.StatusCode != http.StatusForbidden {
			t.Errorf("%v : %d", form, res.StatusCode)
		}
	}
	if a, _ := account.ExternalAccess(t.Context()); !a.Pop || !a.Imap {
		t.Errorf("un refus a écrit : %+v", a)
	}
	if res, _ := settingsPost(t, h, "acces", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("IMAP seul : %d", res.StatusCode)
	}
	if a, _ := account.ExternalAccess(t.Context()); !a.Pop || a.Imap {
		t.Errorf("IMAP seul : %+v", a)
	}

	if res, _ := settingsPost(t, serverWith(t, noImap{account}), "acces", url.Values{}); res.StatusCode != http.StatusForbidden {
		t.Errorf("rien d'offert, formulaire vide : %d", res.StatusCode)
	}
	for name, st := range map[string]mail.Store{"rien d'offert": noImap{account}, "illisible": unreadableAccess{account}} {
		s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		if _, page := get(t, s.Handler(), "/ng/reglages/general", nil); strings.Contains(page, `id="acces"`) {
			t.Errorf("%s : carte offerte", name)
		}
		if res, _ := settingsPost(t, s.Handler(), "acces", url.Values{"imap": {"1"}}); res.StatusCode == http.StatusSeeOther {
			t.Errorf("%s : écriture acceptée", name)
		}
	}
	if a, _ := account.ExternalAccess(t.Context()); a.Imap {
		t.Errorf("écrit sans offre : %+v", a)
	}
}

func serverWith(t *testing.T, st mail.Store) http.Handler {
	t.Helper()
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s.Handler()
}

// POP alone: no IMAP box, and an IMAP field refused.
func TestExternalAccessPopOnly(t *testing.T) {
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	h := serverWith(t, noImap{account})
	if _, page := get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `name="pop"`) || strings.Contains(page, `name="imap"`) {
		t.Fatal("POP seul : case IMAP offerte, ou POP absent")
	}
	if res, _ := settingsPost(t, h, "acces", url.Values{"depuis": {"tout"}, "suppression": {"keep"}, "imap": {"1"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("IMAP non offert : %d", res.StatusCode)
	}
	if a, _ := account.ExternalAccess(t.Context()); !a.Pop || a.PopDelete != mail.PopDeleteHard {
		t.Errorf("un refus a écrit : %+v", a)
	}
}

// The date POP gives from shows in the account's zone.
func TestExternalAccessSinceInZone(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip(err)
	}
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, paris))
	if err := account.WriteExternalAccess(t.Context(), mail.ExternalAccess{PopOffered: true, Pop: true, PopSince: time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	if _, page := get(t, serverWith(t, account), "/ng/reglages/general", nil); !strings.Contains(page, "depuis le 4 novembre 2026 à 13:00") {
		t.Error("date hors du fuseau du compte")
	}
}

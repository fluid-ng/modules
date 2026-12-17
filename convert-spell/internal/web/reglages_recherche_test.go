// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// Réglages › Général, Classic's « Rechercher » › « Dossiers à explorer »: Indésirables, the trash,
// the shared items, each offered as in Classic, read from the server each time; a search of the
// account follows them.
func TestSearchSettings(t *testing.T) {
	account, h := serverAccount(t)
	ctx := t.Context()
	_, body := get(t, h, "/ng/reglages/general", nil)
	at := func(s string) int { return strings.Index(body, s) }
	order := []int{at(`id="fuseau"`), at(`<form class="carte" id="recherche" method="post" action="/ng/reglages/recherche"><h2>Rechercher</h2>`),
		at(`<legend>Dossiers à explorer</legend>`),
		at(`<label class="case"><input type="checkbox" name="dans-indesirables" value="1"> Inclure le dossier Indésirables dans les recherches</label>`),
		at(`<label class="case"><input type="checkbox" name="dans-corbeille" value="1"> Inclure le dossier Corbeille dans les recherches</label>`),
		at(`<label class="case"><input type="checkbox" name="dans-partages" value="1"> Inclure les éléments partagés dans les recherches</label>`),
		at(`id="liste"`)}
	for i := range order {
		if order[i] < 0 || i > 0 && order[i] < order[i-1] {
			t.Fatalf("après le fuseau, dans l'ordre de Classic, décochées : %v", order)
		}
	}
	if err := account.Act(ctx, "2", mail.Trash, ""); err != nil {
		t.Fatal(err)
	}
	if err := account.Act(ctx, "7", mail.Spam, ""); err != nil {
		t.Fatal(err)
	}
	received, err := account.SharesReceived(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mounted := false
	for _, p := range received {
		if p.View == "message" && !mounted {
			mounted = account.Mount(ctx, p) == nil
		}
	}
	if !mounted {
		t.Fatal("aucun partage de courrier à monter dans la démo")
	}
	found := func(q, subject string) bool {
		t.Helper()
		_, b := get(t, h, "/ng/recherche?q="+url.QueryEscape(q), nil)
		return strings.Contains(b, subject)
	}
	trash, junk, shared := func() bool { return found("facture", "Facture d’octobre") }, func() bool { return found("lettre", "Lettre d’information") },
		func() bool { return found("absence", "Remplacement de") }
	if trash() || junk() || shared() || !found("planning", "Planning des remplacements") {
		t.Fatalf("par défaut, ni corbeille, ni indésirables, ni partagés : %v %v %v", trash(), junk(), shared())
	}
	res, _ := settingsPost(t, h, "recherche", url.Values{"dans-indesirables": {"1"}, "dans-corbeille": {"1"}, "dans-partages": {"1"}})
	if res.StatusCode != http.StatusSeeOther || !strings.HasSuffix(res.Header.Get("Location"), "/reglages/general?ok=recherche") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if p, _ := account.SearchPrefs(ctx); !p.Junk || !p.Trash || !p.Shared {
		t.Errorf("écrit chez le serveur : %+v", p)
	}
	if !trash() || !junk() || !shared() {
		t.Errorf("cochées : %v %v %v", trash(), junk(), shared())
	}
	if _, body = get(t, h, "/ng/reglages/general?ok=recherche", nil); !strings.Contains(body, `name="dans-corbeille" value="1" checked>`) ||
		!strings.Contains(body, "Dossiers à explorer enregistrés.") {
		t.Error("relues cochées")
	}
	// Not offered: not shown, and what the server holds stays.
	account.OfferAntispam(false)
	account.OfferCompletion(true, false)
	if _, body = get(t, h, "/ng/reglages/general", nil); strings.Contains(body, `name="dans-indesirables"`) || strings.Contains(body, `name="dans-partages"`) ||
		!strings.Contains(body, `name="dans-corbeille"`) {
		t.Error("ni antispam ni partage : la corbeille seule")
	}
	if res, _ := settingsPost(t, h, "recherche", url.Values{}); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	if p, _ := account.SearchPrefs(ctx); !p.Junk || p.Trash || !p.Shared {
		t.Errorf("non offertes, gardées : %+v", p)
	}
	if trash() || shared() {
		t.Errorf("partage retiré : plus de partagés ; corbeille décochée : %v %v", trash(), shared())
	}
	// Unreadable: no card, nothing written.
	account.OfferAntispam(true)
	account.OfferCompletion(true, true)
	unreadable := serverWith(t, unreadableSearch{account})
	if _, body = get(t, unreadable, "/ng/reglages/general", nil); strings.Contains(body, `id="recherche"`) || !strings.Contains(body, `id="fuseau"`) {
		t.Error("illisible : pas de carte, le reste de la section")
	}
	if res, _ := settingsPost(t, unreadable, "recherche", url.Values{"dans-corbeille": {"1"}}); res.StatusCode == http.StatusSeeOther {
		t.Error("illisible : écriture acceptée")
	}
	if p, _ := account.SearchPrefs(ctx); p.Trash {
		t.Errorf("illisible : %+v", p)
	}
}

// unreadableSearch cannot read the folders a search looks into.
type unreadableSearch struct{ *demo.Store }

func (unreadableSearch) SearchPrefs(context.Context) (mail.SearchPrefs, error) {
	return mail.SearchPrefs{}, errors.New("GetPrefs")
}

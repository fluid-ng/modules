// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestPageSettings(t *testing.T) {
	h := server(t)
	for path, expectedItems := range map[string][]string{
		"/ng/reglages":            {"Apparence", `data-reglage="theme"`, `data-reglage="densite"`},
		"/ng/reglages/general":    {"Apparence", "Clavier", "Nouveaux messages", `value="900" data-reglage="rafraichissement"`},
		"/ng/reglages/personas":   {"Principal", "Remplacement", "Nouveau persona"},
		"/ng/reglages/signatures": {"Principale", "Utilisée par Principal", "Nouvelle signature"},
		"/ng/reglages/filtres":    {"Filtres", "Nouveau filtre", "Factures"},
		"/ng/reglages/absence":    {"Répondre automatiquement"},
		"/ng/reglages/partages":   {"Partages reçus", "Partagés par moi"},
		"/ng/reglages/confiance":  {"Expéditeurs de confiance"},
		"/ng/reglages/aide":       {"Critères de recherche", "Raccourcis clavier", "<code>de:qonto</code>"},
	} {
		_, body := get(t, h, path, nil)
		for _, expected := range expectedItems {
			if !strings.Contains(body, expected) {
				t.Errorf("%s : absent : %q", path, expected)
			}
		}
		if !strings.Contains(body, `class="reglages-nav"`) || strings.Count(body, `aria-current="page"`) != 1 {
			t.Errorf("%s : la colonne des sections doit marquer la section ouverte", path)
		}
	}
	if res, _ := get(t, h, "/ng/reglages/inconnue", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("section inconnue : %d", res.StatusCode)
	}
}

// One section must open without reading the others: an unreadable article must not cost the rest.
func TestSectionsAreIndependent(t *testing.T) {
	st := &failingRules{Store: demo.New(time.Now())}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	if _, body := get(t, h, "/ng/reglages/absence", nil); !strings.Contains(body, "Répondre automatiquement") {
		t.Error("the page must open")
	}
	if st.asked {
		t.Error("the rules were read for the out-of-office page")
	}
}

type failingRules struct {
	*demo.Store
	asked bool
}

func (f *failingRules) Rules(context.Context, mail.FilterSet) ([]mail.Rule, error) {
	f.asked = true
	return nil, errors.New("no")
}

func TestWriteAbsence(t *testing.T) {
	account, h := serverAccount(t)
	sendForm(t, h, "/ng/reglages/absence", url.Values{"active": {"on"}, "message": {"Je reviens lundi."}, "du": {"2026-12-22"}, "au": {"2026-12-29"}})
	a, _ := account.Absence(t.Context())
	if !a.Active || a.Message != "Je reviens lundi." || a.From.Format("2006-01-02") != "2026-12-22" {
		t.Errorf("%+v", a)
	}
	_, body := get(t, h, "/ng/reglages/absence", nil)
	if !strings.Contains(body, `value="2026-12-22"`) || !strings.Contains(body, "checked") {
		t.Error("le formulaire doit retrouver ses valeurs")
	}
	sendForm(t, h, "/ng/reglages/absence", url.Values{"message": {""}})
	if a, _ = account.Absence(t.Context()); a.Active || !a.From.IsZero() {
		t.Errorf("désactivée : %+v", a)
	}
	if res, _ := sendForm(t, h, "/ng/reglages/inconnu", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("section inconnue : %d", res.StatusCode)
	}
}

func TestDeleteRule(t *testing.T) {
	account, h := serverAccount(t)
	sendForm(t, h, "/ng/regle", url.Values{"email": {"a@x.fr"}, "tag": {"Finance"}})
	sendForm(t, h, "/ng/regle", url.Values{"email": {"b@x.fr"}, "tag": {"RH"}})
	if _, body := get(t, h, "/ng/reglages/filtres", nil); !strings.Contains(body, "Étiqueter RH : b@x.fr") {
		t.Error("la règle doit apparaître")
	}
	before, _ := account.Rules(t.Context(), mail.Incoming)
	sendForm(t, h, "/ng/reglages/regles/action", url.Values{"op": {"supprimer"}, "nom": {"Étiqueter Finance : a@x.fr"}})
	r, _ := account.Rules(t.Context(), mail.Incoming)
	if len(r) != len(before)-1 || slices.ContainsFunc(r, func(e mail.Rule) bool { return strings.Contains(e.Name, "Finance") }) {
		t.Errorf("%v", r)
	}
}

func TestFlaggedOfList(t *testing.T) {
	account, h := serverAccount(t)
	_, page := get(t, h, "/ng/d/2", nil)
	start := strings.Index(page, `id="empreinte" data-empreinte="`)
	if start < 0 {
		t.Fatal("empreinte absente")
	}
	rest := page[start+len(`id="empreinte" data-empreinte="`):]
	v := rest[:strings.IndexByte(rest, '"')]
	res, _ := get(t, h, "/ng/d/2/etat?v="+v, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("rien de changé : code %d", res.StatusCode)
	}
	if err := account.Act(t.Context(), "5", mail.Unread, ""); err != nil {
		t.Fatal(err)
	}
	res, body := get(t, h, "/ng/d/2/etat?v="+v+"&sel=3", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `hx-swap-oob="true"`) || !strings.Contains(body, `id="lignes"`) {
		t.Fatalf("code %d : %s", res.StatusCode, body)
	}
	if strings.Contains(body, `id="lecture"`) || strings.Contains(body, `class="fil"`) {
		t.Error("la lecture en cours ne doit jamais être touchée")
	}
}

func TestAllReadAndFolder(t *testing.T) {
	account, h := serverAccount(t)
	if res, _ := sendForm(t, h, "/ng/d/2/lu", nil); res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	if l, _ := account.List(t.Context(), "2", mail.UnreadOnly, 0, 10); len(l) != 0 {
		t.Errorf("%d non lus", len(l))
	}
	res, _ := sendForm(t, h, "/ng/dossiers", url.Values{"nom": {"Clients"}})
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("code %d", res.StatusCode)
	}
	if _, page := get(t, h, "/ng/", nil); !strings.Contains(page, ">Clients<") {
		t.Error("le dossier doit apparaître")
	}
	if res, _ = sendForm(t, h, "/ng/dossiers", url.Values{"nom": {"  "}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("nom vide : %d", res.StatusCode)
	}
}

func TestOriginalNeverInterpreted(t *testing.T) {
	res, body := get(t, server(t), "/ng/d/2/m/1/msg/1/original", nil)
	if res.Header.Get("Content-Type") != "text/plain; charset=utf-8" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%v", res.Header)
	}
	if !strings.Contains(body, "Subject: Planning") {
		t.Error(body)
	}
}

func TestDensityAndPaletteOfSettings(t *testing.T) {
	_, body := get(t, server(t), "/ng/palette?q=&dossier=2", nil)
	for _, expected := range []string{"Réglages", "Créer un dossier", "Tout marquer comme lu"} {
		if !strings.Contains(body, expected) {
			t.Errorf("absent : %q", expected)
		}
	}
}

func TestDeleteKeyConfigurable(t *testing.T) {
	_, h := serverAccount(t)
	if _, body := get(t, h, "/ng/d/2", nil); !strings.Contains(body, `id="confirmer-suppr"`) || !strings.Contains(body, "Ne plus demander") {
		t.Error("la confirmation doit être dans la page du courrier")
	}
	if _, body := get(t, h, "/ng/reglages", nil); strings.Count(body, `data-reglage="suppr"`) != 2 {
		t.Error("le choix doit pouvoir se défaire dans les réglages")
	}
}

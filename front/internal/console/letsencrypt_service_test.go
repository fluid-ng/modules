// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// certReads counts the readings of the certificates that reached the directory.
func (h *harness) certReads() int {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	return h.spy.certCalls
}

// getFollow reads path as the follow of the page does, every 2 s: htmx, aimed at #suivi.
func (h *harness) getFollow(path string) (*http.Response, string) {
	h.t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "suivi")
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res, string(b)
}

// inServiceCard is the card of the certificates in service, at the top of the page.
func inServiceCard(body string) string {
	return between(body, `id="en-service"`, `id="renouvellement"`)
}

// rowWith returns the row of the card's table that holds s, or "".
func rowWith(card, s string) string {
	for _, row := range strings.Split(card, "<tr")[1:] {
		if strings.Contains(row, s) {
			return row
		}
	}
	return ""
}

// The certificates in service today, at the top of the page: read as the Certificates page reads
// them, without the agent, one row for each certificate with the services that serve it. The demo's
// server serves a Let's Encrypt certificate on mailboxd, the MTA and the proxy, and its own on LDAP.
func TestLetsEncryptInService(t *testing.T) {
	h := newHarness(t).inFrench()
	h.server.HostedOn(mainServer)
	h.withACME()
	h.signIn("admin@exemple.test")
	reads := h.certReads()
	res, body := h.get(lePage)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d : %s", res.StatusCode, body)
	}
	if n := h.certReads() - reads; n != 1 {
		t.Errorf("%d lectures des certificats pour la page", n)
	}
	card := inServiceCard(body)
	if !strings.Contains(card, "<h2>En service aujourd&#39;hui</h2>") {
		t.Fatalf("carte : %q", card)
	}
	if n := strings.Count(card, "CN = R13"); n != 1 {
		t.Errorf("le certificat de Let's Encrypt sur %d lignes", n)
	}
	le := rowWith(card, "CN = R13")
	for _, want := range []string{"Boîtes aux lettres (mailboxd)", "Envoi et réception (Postfix)", "Proxy (nginx)",
		"webmail.exemple.test", "autodiscover.exemple.test", "expire dans 12 jours"} {
		if !strings.Contains(le, want) {
			t.Errorf("ligne de Let's Encrypt : manque %q", want)
		}
	}
	own := rowWith(card, "O = CA, OU = Zimbra Collaboration Server")
	if strings.Contains(le, "Annuaire (LDAP)") || !strings.Contains(own, "Annuaire (LDAP)") || !strings.Contains(own, "valable 300 jours") {
		t.Errorf("ligne de LDAP : %q", own)
	}

	// The follow of the page, every 2 s, reads only #suivi: not the certificates again, four zmcertmgr
	// each time.
	reads = h.certReads()
	if res, body := h.getFollow(lePage); res.StatusCode != http.StatusOK || !strings.Contains(body, `id="suivi"`) {
		t.Errorf("suivi : %d", res.StatusCode)
	}
	if n := h.certReads() - reads; n != 0 {
		t.Errorf("%d lectures des certificats au suivi", n)
	}
}

// A reading that fails, or that the server refuses, stays in the card: the page shows the rest.
func TestLetsEncryptInServiceError(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"échec", errors.New("zmcertmgr : sortie illisible"), "Le serveur Zimbra n&#39;a pas répondu comme prévu."},
		{"refus", &admin.Refused{Reason: "permission denied: need right: getCertificateInfo"}, "il vous manque un droit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t).inFrench()
			h.server.HostedOn(mainServer)
			h.withACME()
			h.spy.mu.Lock()
			h.spy.certsErr = c.err
			h.spy.mu.Unlock()
			h.signIn("admin@exemple.test")
			res, body := h.get(lePage)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%d : %s", res.StatusCode, body)
			}
			if card := inServiceCard(body); !strings.Contains(card, c.want) {
				t.Errorf("carte : %q", card)
			}
			for _, want := range []string{`id="renouvellement"`, `id="controles"`, "Les 50 dernières lignes"} {
				if !strings.Contains(body, want) {
					t.Errorf("manque %q", want)
				}
			}
		})
	}
}

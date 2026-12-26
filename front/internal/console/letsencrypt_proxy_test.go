// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
)

// proxyHTTPS opens the card of a proxy in https mode.
const proxyHTTPS = "Le proxy de Zimbra est en mode https"

// setProxyMode gives the server's own proxy mode and the global one, as Server answers them.
func (h *harness) setProxyMode(own, global string) {
	h.spy.mu.Lock()
	defer h.spy.mu.Unlock()
	h.spy.proxyMode = &[2]string{own, global}
}

// The page reads the proxy's mode on the server, in its effective value. In https, nothing listens on
// port 80 and Let's Encrypt cannot validate by HTTP-01: a card says so, and neither the controls nor
// an order are offered. The account and the self-signed stay. A mode the console cannot read blocks
// nothing: the agent's probe of the route stays the guard.
func TestLetsEncryptProxyMode(t *testing.T) {
	for _, c := range []struct {
		name        string
		own, global string
		denied      bool
		https       bool
	}{
		{"global https, serveur sans valeur", "", "https", false, true},
		{"global https, serveur redirect", "redirect", "https", false, false},
		{"global redirect, serveur https", "https", "redirect", false, true},
		{"mode illisible", "", "https", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t).inFrench()
			h.server.HostedOn(mainServer)
			h.withACME()
			h.setProxyMode(c.own, c.global)
			if c.denied {
				h.spy.mu.Lock()
				h.spy.deniedAttr = "zimbraReverseProxyMailMode"
				h.spy.mu.Unlock()
			}
			h.signIn("admin@exemple.test")
			res, body := h.get(lePage)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%d : %s", res.StatusCode, body)
			}
			card, offered := strings.Contains(body, proxyHTTPS), strings.Contains(body, `id="controles"`)
			if card != c.https || offered == c.https {
				t.Errorf("carte du mode https : %v ; contrôles offerts : %v", card, offered)
			}
			if c.https {
				if mode := between(body, `id="mode-proxy"`, "</div>"); !strings.Contains(mode, "port 80") ||
					!strings.Contains(mode, "Passez-le en mode redirect") {
					t.Errorf("carte : %q", mode)
				}
				if strings.Contains(body, `href="#controles"`) {
					t.Error("« Commander de nouveau » offert")
				}
			}
			for _, want := range []string{`id="autosigne"`, lePage + "/compte?environnement=production", lePage + "/compte?environnement=staging"} {
				if !strings.Contains(body, want) {
					t.Errorf("manque %q", want)
				}
			}
		})
	}
}

// The summary the controls left is not offered again either, in https.
func TestLetsEncryptProxyModeKept(t *testing.T) {
	h := leHarness(t, &stubACME{summary: leOrderSummary(), command: leCommand})
	h.controlled()
	if _, body := h.get(lePage); !strings.Contains(body, `href="`+leRecap+`"`) {
		t.Fatal("pas de reprise après les contrôles")
	}
	h.setProxyMode("", "https")
	if _, body := h.get(lePage); strings.Contains(body, `href="`+leRecap+`"`) || !strings.Contains(body, proxyHTTPS) {
		t.Error("reprise offerte en https")
	}
}

// A refusal of the route while the proxy is in https: the console names the cause. The controls still
// go to the agent, whose probe is the guard. The page drawn again reads the certificates in service
// again.
func TestLetsEncryptRouteHTTPS(t *testing.T) {
	route := &acmeadmin.Error{Status: http.StatusConflict, Reason: acmeadmin.ReasonRoute,
		Message: "sonde de " + mainServer + " : connexion refusée"}
	for _, c := range []struct {
		name  string
		own   string
		cause bool
	}{
		{"https", "", true},
		{"redirect", "redirect", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := &stubACME{sumErr: route}
			h := leHarness(t, a)
			h.setProxyMode(c.own, "https")
			token := h.csrf(lePage)
			reads := h.certReads()
			res, body := h.post(leControls, url.Values{"csrf": {token}, "environnement": {"production"}, "taille": {"2048"}})
			if res.StatusCode != http.StatusConflict || len(a.controls) != 1 {
				t.Fatalf("%d, %d contrôles", res.StatusCode, len(a.controls))
			}
			alert := between(body, `role="alert"`, "</div>")
			if !strings.Contains(alert, "La route des défis manque") ||
				strings.Contains(alert, "le proxy de Zimbra est en mode https") != c.cause {
				t.Errorf("message : %q", alert)
			}
			if n := h.certReads() - reads; n != 1 {
				t.Errorf("%d lectures des certificats pour la page redessinée", n)
			}
		})
	}
}

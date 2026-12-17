// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func (h *harness) settingsPost(form url.Values) (*http.Response, string) {
	h.t.Helper()
	form.Set("csrf", h.csrf("/ngadmin/reglages"))
	return h.post("/ngadmin/reglages", form)
}

func TestSettingsPage(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/reglages")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("réglages : %d", res.StatusCode)
	}
	for _, want := range []string{`href="/ngadmin/reglages" aria-current="page"`, `id="groupe-tls"`, `id="groupe-acces"`, `id="groupe-2fa"`,
		"<dt>Algorithme</dt><dd>SHA1</dd>", "<dt>Console sur le port 9071</dt><dd>oui<br><span class=\"sous\">La console passe par lui", "rendrait faux les codes",
		"se lisent ici sans s&#39;écrire, à dessein", "Le changer coupe le webmail et la console",
		">127.0.0.1\n::1</textarea>", "Prend effet au redémarrage de mailboxd.",
		"Préfixe du sujet d&#39;un spam", "zmconfigd l&#39;applique de lui-même, en une à deux minutes : il n&#39;y a rien à redémarrer."} {
		if !strings.Contains(body, want) {
			t.Errorf("réglages : %q absent", want)
		}
	}
	// Written by nobody here: the second factor's algorithm and the console's port.
	for _, no := range []string{`name="zimbraTwoFactorAuthHashAlgorithm"`, `name="zimbraReverseProxyAdminEnabled"`, `name="zimbraTwoFactorCodeLength"`} {
		if strings.Contains(body, no) {
			t.Errorf("réglages : %s ne s'écrit pas", no)
		}
	}
	// The global configuration has nothing above it: no empty choice for a required one.
	if strings.Contains(body, `<select name="zimbraMtaTlsAuthOnly">
        <option value="">`) {
		t.Error("pas de choix vide pour un réglage nécessaire")
	}
	h2 := newHarness(t)
	h2.signIn("domaine@filiale.test")
	if _, body := h2.get("/ngadmin/reglages"); !strings.Contains(body, "illisible") || strings.Contains(body, `name="champs"`) {
		t.Error("délégué : tout illisible, rien à écrire")
	}
}

func TestSettingsPlainChange(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	writes := h.writes()
	res, _ := h.settingsPost(url.Values{"champs": {"zimbraGalMaxResults"}, "zimbraGalMaxResults": {"200"}})
	if res.StatusCode != http.StatusSeeOther || h.writes() != writes+1 {
		t.Fatalf("écriture directe : %d", res.StatusCode)
	}
	lines := h.auditLines()
	j := strings.Index(lines, `"action":"settings.modify","soap":["ModifyConfig"],"cible":{"type":"config","nom":"global"}`)
	if j < 0 || !strings.Contains(lines[j:], `"avant":{"zimbraGalMaxResults":"100"}`) || !strings.Contains(lines[j:], `"apres":{"zimbraGalMaxResults":"200"}`) {
		t.Error("journal : avant et après")
	}
	// Nothing above the global configuration: a required one is never emptied.
	res, body := h.settingsPost(url.Values{"champs": {"zimbraGalMaxResults"}, "zimbraGalMaxResults": {""}})
	if res.StatusCode != http.StatusBadRequest || h.writes() != writes+1 || !strings.Contains(body, "une valeur est nécessaire") {
		t.Errorf("vidé : %d", res.StatusCode)
	}
	res, body = h.settingsPost(url.Values{"champs": {"zimbraMailPurgeSleepInterval"}, "zimbraMailPurgeSleepInterval": {"2 heures"}})
	if res.StatusCode != http.StatusBadRequest || h.writes() != writes+1 || !strings.Contains(body, `value="2 heures"`) {
		t.Errorf("durée illisible, la saisie gardée : %d", res.StatusCode)
	}
	if res, _ := h.settingsPost(url.Values{"champs": {"zimbraMailPurgeSleepInterval"}, "zimbraMailPurgeSleepInterval": {"90s"}}); res.StatusCode != http.StatusSeeOther {
		t.Errorf("durée : %d", res.StatusCode)
	}
	// The second factor's algorithm is not among what the console writes, whatever the form says.
	writes = h.writes()
	if h.settingsPost(url.Values{"champs": {"zimbraTwoFactorAuthHashAlgorithm"}, "zimbraTwoFactorAuthHashAlgorithm": {"SHA512"}}); h.writes() != writes {
		t.Error("l'algorithme du second facteur ne s'écrit pas")
	}
}

// TLS: the summary says what weakens, then the second confirmation after five minutes.
func TestSettingsTLSNeedsConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	writes := h.writes()
	form := url.Values{"champs": {"zimbraReverseProxySSLProtocols"}, "zimbraReverseProxySSLProtocols": {"TLSv1.1\nTLSv1.2\nTLSv1.3"}}
	res, body := h.settingsPost(form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Vérifier les changements") || !strings.Contains(body, "obsolètes") ||
		!strings.Contains(body, "la configuration globale") || h.writes() != writes {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	form.Set("certain", "1")
	if res, body = h.settingsPost(form); !strings.Contains(body, "Confirmer votre identité") || h.writes() != writes {
		t.Fatalf("confirmation : %d", res.StatusCode)
	}
	if res, _ = h.settingsPost(confirmWith(form, "x-essai", "000000")); res.StatusCode != http.StatusUnauthorized || h.writes() != writes {
		t.Errorf("mauvais code : %d", res.StatusCode)
	}
	if res, _ = h.settingsPost(confirmWith(form, "x-essai", "123456")); res.StatusCode != http.StatusSeeOther || h.writes() != writes+1 {
		t.Fatalf("confirmé : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"apres":{"zimbraReverseProxySSLProtocols":["TLSv1.1","TLSv1.2","TLSv1.3"]}`) {
		t.Error("journal : l'après")
	}
	if res, _ := h.settingsPost(url.Values{"champs": {"zimbraReverseProxySSLProtocols"}, "zimbraReverseProxySSLProtocols": {"SSLv3"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("SSLv3 : %d", res.StatusCode)
	}
}

// The trusted addresses: addresses or networks, none too wide, what changes said; and the servers
// that set their own value named.
func TestSettingsTrustedAndServers(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	writes := h.writes()
	for _, bad := range []string{"0.0.0.0/0", "::/0", "[::1]", "10.0.0.1/8", "2001:db8::/31", "proxy.exemple.test"} {
		if res, _ := h.settingsPost(url.Values{"champs": {"zimbraMailTrustedIP"}, "zimbraMailTrustedIP": {"127.0.0.1\n" + bad}}); res.StatusCode != http.StatusBadRequest || h.writes() != writes {
			t.Errorf("%s : %d", bad, res.StatusCode)
		}
	}
	if _, body := h.settingsPost(url.Values{"champs": {"zimbraMailTrustedIP"}, "zimbraMailTrustedIP": {"[2001:db8::]/32"}}); !strings.Contains(body, "sans crochets ici") {
		t.Error("IPv6 sans crochets ici : dit tel")
	}
	_, body := h.settingsPost(url.Values{"champs": {"zimbraMailTrustedIP"}, "zimbraMailTrustedIP": {"127.0.0.1\n::1\n10.0.0.5\n2001:db8::/32"}})
	if !strings.Contains(body, "<dt>Ajoutés</dt><dd><code>10.0.0.5</code> <code>2001:db8::/32</code></dd>") || !strings.Contains(body, "<dt>Retirés</dt><dd>aucun</dd>") {
		t.Error("récapitulatif des adresses de confiance")
	}
	// Clear-text IMAP: it weakens, and the archive server keeps its own value.
	_, body = h.settingsPost(url.Values{"champs": {"zimbraImapServerEnabled zimbraImapSSLServerEnabled zimbraImapCleartextLoginEnabled zimbraImapNumThreads"},
		"zimbraImapServerEnabled": {"TRUE"}, "zimbraImapSSLServerEnabled": {"TRUE"}, "zimbraImapCleartextLoginEnabled": {"TRUE"}, "zimbraImapNumThreads": {"200"}})
	if !strings.Contains(body, "IMAP acceptera des mots de passe en clair") || !strings.Contains(body, "archive.exemple.test a sa propre valeur pour « Connexion en clair, sans TLS »") {
		t.Error("ce qui affaiblit, et le serveur qui garde sa valeur")
	}
}

// A setting the server does not show (pd) is not written, even by who may set it.
func TestSettingsDeniedAttribute(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.mu.Lock()
	h.spy.deniedAttr = "zimbraGalMaxResults"
	h.spy.mu.Unlock()
	if _, body := h.get("/ngadmin/reglages"); !strings.Contains(body, "<dt>Résultats de la GAL, au plus</dt><dd><span class=\"etiquette\">illisible</span></dd>") {
		t.Error("illisible, et pas de champ")
	}
	writes := h.writes()
	if h.settingsPost(url.Values{"champs": {"zimbraGalMaxResults"}, "zimbraGalMaxResults": {"5"}}); h.writes() != writes {
		t.Error("un réglage illisible n'est pas écrit")
	}
}

// The password policy and the second factor of a class of service: the second confirmation, as
// their global equivalents; the rest of the class is written at once.
func TestCOSPolicyNeedsConfirmation(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	all := "description quota longueurmin agemax verrouillage agenda contacts porte-documents taches 2fa-disponible 2fa-exigee corbeille corbeille-duree"
	form := func(minLength string) url.Values {
		return url.Values{"champs": {all}, "description": {"Classe par défaut"}, "quota": {"2048"}, "longueurmin": {minLength},
			"agemax": {"0"}, "verrouillage": {"on"}, "agenda": {"on"}, "contacts": {"on"}, "porte-documents": {"on"}, "taches": {"on"},
			"2fa-disponible": {"on"}, "corbeille-duree": {"30d"}}
	}
	post := func(f url.Values) (*http.Response, string) {
		f.Set("csrf", h.csrf("/ngadmin/cos/default"))
		return h.post("/ngadmin/cos/default", f)
	}
	writes := h.cosWrites()
	if res, _ := post(form("8")); res.StatusCode != http.StatusSeeOther || h.cosWrites() != writes {
		t.Fatalf("rien de changé : %d", res.StatusCode)
	}
	weak := form("6")
	res, body := post(weak)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || !strings.Contains(body, "longueur minimale du mot de passe : 8 → 6") ||
		h.cosWrites() != writes {
		t.Fatalf("confirmation : %d", res.StatusCode)
	}
	if res, _ = post(confirmWith(weak, "x-essai", "000000")); res.StatusCode != http.StatusUnauthorized || h.cosWrites() != writes {
		t.Errorf("mauvais code : %d", res.StatusCode)
	}
	if res, _ = post(confirmWith(weak, "x-essai", "123456")); res.StatusCode != http.StatusSeeOther || h.cosWrites() != writes+1 {
		t.Fatalf("confirmé : %d", res.StatusCode)
	}
	// The quota is not guarded: written at once, the confirmation still fresh or not.
	h.later(2*confirmWindow + time.Minute)
	f := form("6")
	f.Set("quota", "4096")
	if res, _ := post(f); res.StatusCode != http.StatusSeeOther || h.cosWrites() != writes+2 {
		t.Errorf("quota, sans confirmation : %d", res.StatusCode)
	}
}

func TestSettingsAuditDownMeansNoWrite(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf("/ngadmin/reglages")
	h.server.audit.Close()
	writes := h.writes()
	res, _ := h.post("/ngadmin/reglages", url.Values{"csrf": {tok}, "champs": {"zimbraGalMaxResults"}, "zimbraGalMaxResults": {"300"}})
	if res.StatusCode != http.StatusServiceUnavailable || h.writes() != writes {
		t.Errorf("journal fermé : %d", res.StatusCode)
	}
}

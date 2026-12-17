// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

const (
	mainServer    = "mail.exemple.test"
	archiveServer = "archive.exemple.test"
)

func serverPath(name string) string { return "/ngadmin/serveurs/" + name }

// serverPost sends a form of the server page, with the fields it offers.
func (h *harness) serverPost(name string, form url.Values) (*http.Response, string) {
	h.t.Helper()
	form.Set("csrf", h.csrf(serverPath(name)))
	return h.post(serverPath(name), form)
}

func TestServersList(t *testing.T) {
	h := newHarness(t)
	h.server.HostedOn(mainServer)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/serveurs")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `href="/ngadmin/serveurs/`+mainServer+`"`) ||
		!strings.Contains(body, `href="/ngadmin/serveurs/`+archiveServer+`"`) || strings.Count(body, "la console lui parle") != 1 {
		t.Errorf("liste : %d", res.StatusCode)
	}
	if strings.Contains(body, "ne sait pas à quel serveur") {
		t.Error("le serveur de la console est connu")
	}
	h2 := newHarness(t)
	h2.signIn("domaine@filiale.test")
	if _, body := h2.get("/ngadmin/serveurs"); !strings.Contains(body, "Aucun serveur visible") {
		t.Error("délégué : aucun serveur, sans refus")
	}
}

// The page tells the server's own values from the inherited ones, and shows the volumes.
func TestServerPage(t *testing.T) {
	h := newHarness(t)
	h.server.HostedOn(mainServer)
	h.signIn("admin@exemple.test")
	res, body := h.get(serverPath(mainServer))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("fiche : %d", res.StatusCode)
	}
	for _, want := range []string{
		"Propre au serveur ; vide : la valeur globale (127.0.0.0/8 [::1]/128)",
		"Hérité : oui.", "Hérité : 25.", "Prend effet au redémarrage du MTA.", "Prend effet au redémarrage de mailboxd.",
		"zmconfigd l&#39;applique de lui-même, en une à deux minutes : il n&#39;y a rien à redémarrer.",
		`<option value="">valeur globale (non)</option>`, ">127.0.0.0/8 [::1]/128 10.20.0.0/24</textarea>",
		"<dt>Port</dt><dd>7143</dd>", "<dt>Port du proxy</dt><dd>143 <span class=\"sous\">hérité</span></dd>",
		"<dt>Cible du proxy</dt><dd>oui</dd>", "message1", "/opt/zimbra/index", "la console en dépend",
		`<input type="hidden" name="service-mailbox" value="on">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("fiche : %q absent", want)
		}
	}
	// The archive server sets clear-text IMAP itself; nothing protected there.
	_, body = h.get(serverPath(archiveServer))
	if !strings.Contains(body, "archives-2024") || strings.Contains(body, "la console en dépend") {
		t.Error("archive : ses volumes, rien de protégé")
	}
	if res, _ := h.get(serverPath("inconnu.exemple.test")); res.StatusCode != http.StatusNotFound {
		t.Errorf("serveur inconnu : %d", res.StatusCode)
	}
}

// A delegated administrator reads none of the attributes: they say so, and nothing is offered.
func TestServerPageDelegated(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	res, body := h.get(serverPath(mainServer))
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "illisible") || strings.Contains(body, `name="champs"`) ||
		!strings.Contains(body, "Le serveur ne vous montre pas cette partie") {
		t.Errorf("délégué : %d", res.StatusCode)
	}
	writes := h.writes()
	h.serverPost(mainServer, url.Values{"champs": {"zimbraSmtpTimeout"}, "zimbraSmtpTimeout": {"5"}})
	if h.writes() != writes {
		t.Error("un attribut illisible n'est pas écrit")
	}
}

// An attribute the server does not show (pd) is not written, even by who may set it.
func TestServerDeniedAttribute(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.mu.Lock()
	h.spy.deniedAttr = "zimbraSmtpTimeout"
	h.spy.mu.Unlock()
	if _, body := h.get(serverPath(mainServer)); !strings.Contains(body, "<dt>Délai SMTP (secondes)</dt><dd><span class=\"etiquette\">illisible</span></dd>") {
		t.Error("illisible, et pas de champ")
	}
	writes := h.writes()
	h.serverPost(mainServer, url.Values{"champs": {"zimbraSmtpTimeout"}, "zimbraSmtpTimeout": {"5"}})
	if h.writes() != writes {
		t.Error("un attribut illisible n'est pas écrit")
	}
}

// A change that touches neither security nor delivery is written at once, before and after logged.
func TestServerPlainChange(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	writes := h.writes()
	res, _ := h.serverPost(mainServer, url.Values{"champs": {"zimbraSmtpTimeout zimbraImapNumThreads"},
		"zimbraSmtpTimeout": {"120"}, "zimbraImapNumThreads": {""}})
	if res.StatusCode != http.StatusSeeOther || h.writes() != writes+1 {
		t.Fatalf("écriture directe : %d", res.StatusCode)
	}
	lines := h.auditLines()
	j := strings.Index(lines, `"action":"server.modify","soap":["ModifyServer"]`)
	if j < 0 || !strings.Contains(lines[j:], `"avant":{"zimbraSmtpTimeout":null}`) || !strings.Contains(lines[j:], `"apres":{"zimbraSmtpTimeout":"120"}`) {
		t.Error("journal : avant (hérité) et après")
	}
	_, body := h.get(serverPath(mainServer))
	if !strings.Contains(body, "Serveur "+mainServer+" enregistré.") || strings.Contains(body, "redémarrage du MTA :") {
		t.Error("message après l'écriture, sans redémarrage à faire")
	}
	// Back to the global value: the server's own is unset.
	h.serverPost(mainServer, url.Values{"champs": {"zimbraSmtpTimeout"}, "zimbraSmtpTimeout": {""}})
	if _, body := h.get(serverPath(mainServer)); !strings.Contains(body, "Hérité : 60.") {
		t.Error("retour à la valeur globale")
	}
	// The same values: nothing written.
	writes = h.writes()
	if h.serverPost(mainServer, url.Values{"champs": {"zimbraSmtpTimeout"}, "zimbraSmtpTimeout": {""}}); h.writes() != writes {
		t.Error("rien à enregistrer")
	}
	// Values the console checks before the server: a port, a choice, a number.
	for _, bad := range []url.Values{
		{"champs": {"zimbraSmtpPort"}, "zimbraSmtpPort": {"70000"}},
		{"champs": {"zimbraMtaSmtpDnsSupportLevel"}, "zimbraMtaSmtpDnsSupportLevel": {"partout"}},
		{"champs": {"zimbraImapNumThreads"}, "zimbraImapNumThreads": {"-3"}},
	} {
		if res, _ := h.serverPost(mainServer, bad); res.StatusCode != http.StatusBadRequest || h.writes() != writes {
			t.Errorf("%v : %d", bad, res.StatusCode)
		}
	}
}

// A sensitive change: the summary first, then the second confirmation after five minutes; nothing
// reaches the server before.
func TestServerSensitiveChange(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.later(confirmWindow + time.Minute)
	writes := h.writes()
	form := url.Values{"champs": {"zimbraMtaTlsAuthOnly zimbraSmtpTimeout"}, "zimbraMtaTlsAuthOnly": {"FALSE"}, "zimbraSmtpTimeout": {"90"}}
	res, body := h.serverPost(mainServer, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Vérifier les changements") || h.writes() != writes ||
		!strings.Contains(body, "<td>Authentification seulement sous TLS</td><td>valeur globale : oui</td><td>non</td>") ||
		!strings.Contains(body, `name="certain" value="1"`) || !strings.Contains(body, `name="zimbraSmtpTimeout" value="90"`) {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	form.Set("certain", "1")
	res, body = h.serverPost(mainServer, form)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Confirmer votre identité") || h.writes() != writes ||
		!strings.Contains(body, `name="zimbraMtaTlsAuthOnly" value="FALSE"`) {
		t.Fatalf("confirmation : %d", res.StatusCode)
	}
	if res, _ = h.serverPost(mainServer, confirmWith(form, "x-essai", "000000")); res.StatusCode != http.StatusUnauthorized || h.writes() != writes {
		t.Errorf("mauvais code : %d", res.StatusCode)
	}
	if res, _ = h.serverPost(mainServer, confirmWith(form, "x-essai", "123456")); res.StatusCode != http.StatusSeeOther || h.writes() != writes+1 {
		t.Fatalf("confirmé : %d", res.StatusCode)
	}
	lines := h.auditLines()
	if !strings.Contains(lines, `"action":"confirmation"`) || !strings.Contains(lines, `"apres":{"zimbraMtaTlsAuthOnly":"FALSE","zimbraSmtpTimeout":"90"}`) {
		t.Error("journal : confirmation, puis l'après")
	}
	// zimbraMtaTlsAuthOnly is watched by zmconfigd, zimbraSmtpTimeout waits for nothing.
	if _, body := h.get(serverPath(mainServer)); !strings.Contains(body, "enregistré. zmconfigd l&#39;applique de lui-même, en une à deux minutes : il n&#39;y a rien à redémarrer.") ||
		strings.Contains(body, "redémarrage du MTA :") {
		t.Error("zmconfigd l'applique de lui-même")
	}
}

// zimbraMtaMyNetworks: networks only, none wider than /8 or /32, and the summary says what is added
// and removed.
func TestServerTrustedNetworks(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	writes := h.writes()
	for _, bad := range []string{"0.0.0.0/0", "10.0.0.0/7", "[::]/0", "[2001:db8::]/31", "10.20.0.1/24", "2001:db8::/32",
		"hash:/opt/zimbra/conf/reseaux", "10.20.0.0/33", "[10.0.0.0]/8", "réseau"} {
		form := url.Values{"champs": {"zimbraMtaMyNetworks"}, "zimbraMtaMyNetworks": {"127.0.0.0/8 " + bad}, "certain": {"1"}}
		res, body := h.serverPost(mainServer, form)
		if res.StatusCode != http.StatusBadRequest || h.writes() != writes || !strings.Contains(body, "Réseaux de confiance") {
			t.Errorf("%s : %d", bad, res.StatusCode)
		}
	}
	if _, body := h.serverPost(mainServer, url.Values{"champs": {"zimbraMtaMyNetworks"}, "zimbraMtaMyNetworks": {"10.20.0.1/24"}}); !strings.Contains(body, "écrivez 10.20.0.0/24") ||
		!strings.Contains(body, ">10.20.0.1/24</textarea>") {
		t.Error("bits d'hôte : la forme à écrire, et la saisie gardée")
	}
	if _, body := h.serverPost(mainServer, url.Values{"champs": {"zimbraMtaMyNetworks"}, "zimbraMtaMyNetworks": {"réseau"}}); !strings.Contains(body, "n&#39;est pas un réseau") {
		t.Error("ni adresse ni réseau : dit tel")
	}
	// /8 and /32 are the widest taken.
	form := url.Values{"champs": {"zimbraMtaMyNetworks"}, "zimbraMtaMyNetworks": {"127.0.0.0/8 [::1]/128\n192.168.10.0/24 10.0.0.0/8 [2001:db8::]/32"}}
	res, body := h.serverPost(mainServer, form)
	if res.StatusCode != http.StatusOK || h.writes() != writes {
		t.Fatalf("récapitulatif : %d", res.StatusCode)
	}
	for _, want := range []string{"<dt>Ajoutés</dt><dd><code>192.168.10.0/24</code> <code>10.0.0.0/8</code> <code>[2001:db8::]/32</code></dd>",
		"<dt>Retirés</dt><dd><code>10.20.0.0/24</code></dd>"} {
		if !strings.Contains(body, want) {
			t.Errorf("récapitulatif : %q absent", want)
		}
	}
	// Back to the global value: what that removes, read in the global configuration.
	_, body = h.serverPost(mainServer, url.Values{"champs": {"zimbraMtaMyNetworks"}, "zimbraMtaMyNetworks": {""}})
	if !strings.Contains(body, "<dt>Ajoutés</dt><dd>aucun</dd>") || !strings.Contains(body, "<dt>Retirés</dt><dd><code>10.20.0.0/24</code></dd>") {
		t.Error("retour à la valeur globale : ce qui est retiré")
	}
	form.Set("certain", "1")
	if res, _ := h.serverPost(mainServer, form); res.StatusCode != http.StatusSeeOther || h.writes() != writes+1 {
		t.Errorf("écrit, la connexion datant de moins de 5 minutes : %d", res.StatusCode)
	}
}

// The services: the console refuses to disable what it depends on, on the server it talks to,
// whatever the confirmation; elsewhere it warns when the last mailbox or MTA goes.
func TestServerServicesGuards(t *testing.T) {
	h := newHarness(t)
	h.server.HostedOn(mainServer)
	h.signIn("admin@exemple.test")
	all := []string{"amavis", "antispam", "antivirus", "ldap", "logger", "mailbox", "memcached", "mta", "opendkim",
		"proxy", "snmp", "spell", "stats", "zmconfigd"}
	without := func(gone ...string) url.Values {
		f := url.Values{"champs": {"zimbraServiceEnabled"}, "certain": {"1"}}
		for _, x := range all {
			if !strings.Contains(" "+strings.Join(gone, " ")+" ", " "+x+" ") {
				f.Set("service-"+x, "on")
			}
		}
		return f
	}
	writes := h.writes()
	for _, x := range []string{"mailbox", "ldap", "proxy"} {
		res, body := h.serverPost(mainServer, confirmWith(without(x), "x-essai", "123456"))
		if res.StatusCode != http.StatusConflict || h.writes() != writes || !strings.Contains(body, "La console dépend de « "+x+" »") {
			t.Errorf("%s sur son serveur : %d", x, res.StatusCode)
		}
	}
	// The last MTA: said in the summary, then written once confirmed.
	f := without("mta")
	f.Del("certain")
	res, body := h.serverPost(mainServer, f)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "dernier serveur de l&#39;annuaire où « mta » est activé") {
		t.Errorf("dernier MTA : %d", res.StatusCode)
	}
	if res, _ := h.serverPost(mainServer, without("mta")); res.StatusCode != http.StatusSeeOther || h.writes() != writes+1 {
		t.Errorf("MTA désactivé : %d", res.StatusCode)
	}
	if !strings.Contains(h.auditLines(), `"action":"server.modify"`) {
		t.Error("journal")
	}
	// On the archive server, mailbox is not the last one, and not the console's.
	arch := url.Values{"champs": {"zimbraServiceEnabled"}, "service-memcached": {"on"}, "service-snmp": {"on"}, "service-stats": {"on"},
		"service-zmconfigd": {"on"}, "service-inconnu": {"on"}}
	_, body = h.serverPost(archiveServer, arch)
	if !strings.Contains(body, "Vérifier les changements") || strings.Contains(body, "dernier serveur") || strings.Contains(body, "inconnu") ||
		!strings.Contains(body, "<dt>Activés</dt><dd>aucun</dd>") || !strings.Contains(body, "<dt>Désactivés</dt><dd><code>mailbox</code></dd>") ||
		strings.Contains(body, "<th>Réglage</th>") {
		t.Error("archive : ni dernier, ni service inventé ; mailbox désactivé, rien d'activé")
	}
}

// Unknown, the console's server is every server: the guard holds on all of them. And LDAP is not
// disabled on the last server that runs it, whichever that is.
func TestServerServicesGuardsUnknownHost(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	writes := h.writes()
	arch := url.Values{"champs": {"zimbraServiceEnabled"}, "service-memcached": {"on"}, "service-snmp": {"on"}, "service-stats": {"on"},
		"service-zmconfigd": {"on"}, "certain": {"1"}}
	res, body := h.serverPost(archiveServer, confirmWith(arch, "x-essai", "123456"))
	if res.StatusCode != http.StatusConflict || h.writes() != writes || !strings.Contains(body, "ne sait pas sur quel serveur elle tourne") {
		t.Errorf("hôte inconnu : %d", res.StatusCode)
	}
	if _, body := h.get(serverPath(archiveServer)); !strings.Contains(body, "protégé") || !strings.Contains(body, "ne sait pas à quel serveur") {
		t.Error("hôte inconnu : la fiche le dit")
	}
	// The console talks to the archive server: on the main one, LDAP is the last.
	h.server.HostedOn(archiveServer)
	f := url.Values{"champs": {"zimbraServiceEnabled"}, "certain": {"1"}}
	for _, x := range []string{"amavis", "antispam", "antivirus", "logger", "mailbox", "memcached", "mta", "opendkim", "proxy",
		"snmp", "spell", "stats", "zmconfigd"} {
		f.Set("service-"+x, "on")
	}
	res, body = h.serverPost(mainServer, confirmWith(f, "x-essai", "123456"))
	if res.StatusCode != http.StatusConflict || h.writes() != writes || !strings.Contains(body, "dernier serveur de l&#39;annuaire où « ldap »") {
		t.Errorf("dernier LDAP : %d", res.StatusCode)
	}
}

func TestServerAuditDownMeansNoWrite(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	tok := h.csrf(serverPath(mainServer))
	h.server.audit.Close()
	writes := h.writes()
	res, _ := h.post(serverPath(mainServer), url.Values{"csrf": {tok}, "champs": {"zimbraSmtpTimeout"}, "zimbraSmtpTimeout": {"30"}})
	if res.StatusCode != http.StatusServiceUnavailable || h.writes() != writes {
		t.Errorf("journal fermé : %d", res.StatusCode)
	}
}

// serviceGuard on a directory of three servers: the console talks to « a ».
func TestServiceGuard(t *testing.T) {
	h := newHarness(t)
	h.server.HostedOn("a.test")
	srv := func(name string, services ...string) admin.Server {
		return admin.Server{ID: name, Name: name, Attrs: admin.Attrs{"zimbraServiceEnabled": services, "zimbraServiceInstalled": services}}
	}
	all := []admin.Server{srv("a.test", "mailbox", "ldap", "proxy"), srv("b.test", "mailbox", "mta"), srv("c.test", "ldap")}
	b, c := all[1], all[2]
	guard := func(sv admin.Server, next []string, list []admin.Server, err error) (*problem, []string) {
		return h.server.serviceGuard(french, &sv, admin.Attrs{"zimbraServiceEnabled": next}, list, err)
	}
	if pb, w := guard(b, nil, all, nil); pb != nil || len(w) != 1 || !strings.Contains(w[0], "« mta »") {
		t.Errorf("b sans mta : le dernier MTA ; mailbox reste sur a : %v %v", pb, w)
	}
	if pb, _ := guard(c, nil, all, nil); pb != nil {
		t.Errorf("c sans ldap : a le garde : %v", pb)
	}
	if pb, _ := guard(c, nil, all[1:], nil); pb == nil || !strings.Contains(pb.Message, "« ldap »") {
		t.Errorf("le dernier LDAP : %v", pb)
	}
	listErr := &admin.Refused{Reason: "listServer"}
	if pb, _ := guard(c, nil, nil, listErr); pb == nil || !strings.Contains(pb.Message, "ne sait pas sur quel serveur") {
		t.Errorf("LDAP, les serveurs illisibles : refusé, le serveur de la console inconnu : %v", pb)
	}
	solo := []admin.Server{all[0], srv("b.test", "mailbox"), srv("d.test", "mta")}
	if pb, w := guard(solo[1], nil, solo, nil); pb != nil || len(w) != 0 {
		t.Errorf("b sans mailbox, a l'a encore : %v %v", pb, w)
	}
	last := []admin.Server{all[0], srv("b.test", "mailbox"), srv("d.test", "mailbox")}
	last[0].Attrs = admin.Attrs{"zimbraServiceEnabled": {"ldap", "proxy"}}
	if _, w := guard(last[2], nil, last[:1+1], nil); len(w) != 0 {
		t.Errorf("d n'est pas dans la liste, b garde mailbox : %v", w)
	}
	if _, w := guard(last[1], nil, last[:2], nil); len(w) != 1 || !strings.Contains(w[0], "« mailbox »") {
		t.Errorf("le dernier mailbox : %v", w)
	}
	// The servers unread, the console does not know its own: mailbox is protected everywhere, and
	// whether the MTA is the last one is unknown.
	if pb, _ := guard(b, nil, nil, listErr); pb == nil || !strings.Contains(pb.Message, "« mailbox »") {
		t.Errorf("mailbox, les serveurs illisibles : %v", pb)
	}
	if pb, w := guard(b, []string{"mailbox"}, nil, listErr); pb != nil || len(w) != 1 || !strings.Contains(w[0], "n'a pas pu lire") {
		t.Errorf("mta, les serveurs illisibles : %v %v", pb, w)
	}
}

// When changes take effect: zmconfigd applies what it watches, the rest waits for the restart Zimbra
// names; a change that holds both names the fields that wait.
func TestEffectOf(t *testing.T) {
	relay, _ := fieldOf("zimbraMtaRelayHost")
	port, _ := fieldOf("zimbraSmtpPort")
	excl, _ := settingOf("zimbraSSLExcludeCipherSuites")
	proto, _ := settingOf("zimbraMailboxdSSLProtocols")
	upstream, _ := settingOf("zimbraReverseProxySSLToUpstreamEnabled")
	for _, c := range []struct {
		fields []serverField
		want   string
	}{
		{nil, ""},
		{[]serverField{relay}, french.T(zmconfigdText)},
		{[]serverField{port}, "Selon Zimbra, cela prend effet au redémarrage du MTA : la console ne redémarre rien."},
		{[]serverField{excl, upstream}, "Selon Zimbra, cela prend effet au redémarrage de mailboxd et du proxy : la console ne redémarre rien."},
		{[]serverField{relay, excl}, "Selon Zimbra, « " + french.T(excl.Label) + " » prend effet au redémarrage de mailboxd ; zmconfigd applique le reste de lui-même, en une à deux minutes. La console ne redémarre rien."},
		{[]serverField{excl, relay, proto}, "Selon Zimbra, « " + french.T(excl.Label) + " », « " + french.T(proto.Label) + " » prennent effet au redémarrage de mailboxd ; zmconfigd applique le reste de lui-même, en une à deux minutes. La console ne redémarre rien."},
	} {
		if got := effectOf(french, c.fields); got != c.want {
			t.Errorf("effectOf = %q, attendu %q", got, c.want)
		}
	}
	if !relay.Zmconfigd || port.Zmconfigd || excl.Zmconfigd || upstream.Zmconfigd {
		t.Error("champs surveillés par zmconfigd")
	}
}

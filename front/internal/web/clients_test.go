// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rsc.io/qr"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const clientsSpec = "web=webmail.exemple.fr,imap=imap.exemple.fr,smtp=smtp.exemple.fr,eas=eas.exemple.fr"

// lockedBuffer is the log of a test server, read while it serves.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// clientsServer is a server with the second factor on, application passwords open, and spec as
// its -clients; its clock moves when the test moves it.
type clientsServer struct {
	h       http.Handler
	s       *Server
	st      *withSession
	log     *lockedBuffer
	account string
	clock   time.Time
}

func newClientsServer(t *testing.T, spec string) *clientsServer {
	t.Helper()
	c := &clientsServer{clock: time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC), log: &lockedBuffer{}}
	c.st = &withSession{Store: demo.New(c.clock)}
	c.st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true, MobileSync: true}
	c.st.security.unique = true
	s, err := New(c.st, "/ng", slog.New(slog.NewTextHandler(c.log, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return c.clock }
	if err := s.UseClients(spec); err != nil {
		t.Fatal(err)
	}
	identity, err := c.st.Identity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	c.s, c.h, c.account = s, s.Handler(), identity.Account
	return c
}

func (c *clientsServer) create(t *testing.T, kind, name string) (*http.Response, string) {
	t.Helper()
	return submit(t, c.h, http.MethodPost, "/ng/reglages/securite/clients", sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "genre": {kind}, "nom": {name}}, nil)
}

var profileLink = regexp.MustCompile(`/ng/profil/[A-Za-z0-9_-]+`)

// link creates a profile and gives its link, as the page shows it.
func (c *clientsServer) link(t *testing.T, kind, name string) string {
	t.Helper()
	res, body := c.create(t, kind, name)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("créer : %d", res.StatusCode)
	}
	l := profileLink.FindString(body)
	if l == "" {
		t.Fatal("pas de lien de profil")
	}
	return l
}

func TestParseClients(t *testing.T) {
	c, err := ParseClients(" web=Webmail.exemple.fr , imap=imap.exemple.fr:143,smtp=smtp.exemple.fr:465 ")
	if err != nil {
		t.Fatal(err)
	}
	want := Clients{Web: Endpoint{"webmail.exemple.fr", 443}, IMAP: Endpoint{"imap.exemple.fr", 143}, SMTP: Endpoint{"smtp.exemple.fr", 465}}
	if *c != want {
		t.Errorf("%+v", *c)
	}
	if c.IMAP.TLS() != "STARTTLS" || c.SMTP.TLS() != "SSL/TLS" {
		t.Error("TLS")
	}
	c, err = ParseClients(clientsSpec)
	if err != nil || c.EAS != (Endpoint{"eas.exemple.fr", 443}) || c.IMAP.Port != 993 || c.SMTP.Port != 587 {
		t.Errorf("%+v %v", c, err)
	}
	if c, err := ParseClients("  "); c != nil || err != nil {
		t.Error("vide")
	}
	// What the package's configuration tool takes, the binary takes too (paquets/fluid-ng-front).
	for _, good := range []string{"web=mail.exemple.fr,imap=imap.exemple.fr,smtp=smtp.exemple.fr", "web=Mail.Exemple.fr:8443,imap=a.fr:0143,smtp=a.fr:465,eas=a.fr",
		"web=mail.exemple.fr,imap=imap.exemple.fr,smtp=smtp.exemple.fr:465,eas=mail.exemple.fr"} {
		if _, err := ParseClients(good); err != nil {
			t.Errorf("%q refusé : %v", good, err)
		}
	}
	for _, bad := range []string{
		"web=a.fr,imap=a.fr",                        // smtp manque
		"web=a.fr,imap=a.fr,smtp=a.fr,pop=a.fr",     // clé inconnue
		"web=a.fr,web=b.fr,imap=a.fr,smtp=a.fr",     // deux fois
		"web=192.0.2.1,imap=a.fr,smtp=a.fr",         // une adresse
		"web=[2001:db8::1]:443,imap=a.fr,smtp=a.fr", // une adresse
		"web=a.fr:0,imap=a.fr,smtp=a.fr",
		"web=a.fr:65536,imap=a.fr,smtp=a.fr",
		"web=a.fr:x,imap=a.fr,smtp=a.fr",
		"web=webmail,imap=a.fr,smtp=a.fr", // un seul label
		"web=a.fr.,imap=a.fr,smtp=a.fr",   // le point final
		"web=a_b.fr,imap=a.fr,smtp=a.fr",
		"web=-a.fr,imap=a.fr,smtp=a.fr",
		"web,imap=a.fr,smtp=a.fr",
		"web=,imap=a.fr,smtp=a.fr",
	} {
		if _, err := ParseClients(bad); err == nil {
			t.Errorf("%q accepté", bad)
		}
	}
}

// -verifier-clients: each name of -clients, dialled at the proxy's address, must be covered by the
// certificate served there, under the authorities given.
func TestVerifyClients(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer srv.Close()
	addr, ctx := srv.Listener.Addr().String(), context.Background()
	if err := VerifyClients(ctx, "web=example.com,imap=example.com,smtp=example.com,eas=example.com", addr, testAuthority(srv)); err != nil {
		t.Errorf("le nom du certificat : %v", err)
	}
	for _, tc := range []struct {
		spec  string
		roots *x509.CertPool
		want  string
	}{
		{"web=autre.exemple.fr,imap=autre.exemple.fr,smtp=autre.exemple.fr", testAuthority(srv), "x509"},
		{"web=example.com,imap=autre.exemple.fr,smtp=example.com", testAuthority(srv), "autre.exemple.fr"},
		{"web=example.com,imap=example.com,smtp=example.com", nil, "x509"}, // the system's: not httptest's
		{"web=example.com", testAuthority(srv), "is missing"},
		{"web=127.0.0.1,imap=example.com,smtp=example.com", testAuthority(srv), "not an address"},
		{"", testAuthority(srv), "no name"},
	} {
		if err := VerifyClients(ctx, tc.spec, addr, tc.roots); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q : %v", tc.spec, err)
		}
	}
	if asked.Load() != 0 {
		t.Error("une requête HTTP : la poignée de main TLS suffit")
	}
}

func TestClientsNeedTheSecondFactor(t *testing.T) {
	c := newClientsServer(t, clientsSpec)
	c.st.security.state = mail.TwoFactor{Available: true}
	_, body := submit(t, c.h, http.MethodGet, "/ng/reglages/securite/clients", sessionCookies(), nil, nil)
	if !strings.Contains(body, "Activez d’abord la double authentification") || strings.Contains(body, `name="genre"`) {
		t.Error("sans second facteur")
	}
	if res, _ := c.create(t, kindOther, "Thunderbird"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("%d", res.StatusCode)
	}
	c.st.security.state = mail.TwoFactor{Available: true, Enabled: true}
	_, body = submit(t, c.h, http.MethodGet, "/ng/reglages/securite/clients", sessionCookies(), nil, nil)
	if !strings.Contains(body, "n’a pas ouvert les mots de passe d’application") {
		t.Error("mots de passe d’application fermés")
	}
	if res, _ := c.create(t, kindIPhone, "iPhone"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("%d", res.StatusCode)
	}
	if len(c.st.security.created) != 0 {
		t.Error("créé")
	}
}

func TestClientsFormNeedsTheToken(t *testing.T) {
	c := newClientsServer(t, clientsSpec)
	res, _ := submit(t, c.h, http.MethodPost, "/ng/reglages/securite/clients", sessionCookies(), url.Values{"csrf": {"faux"}, "genre": {kindOther}, "nom": {"x"}}, nil)
	if res.StatusCode != http.StatusForbidden || len(c.st.security.created) != 0 {
		t.Errorf("%d", res.StatusCode)
	}
}

func TestClientsOtherShowsThePasswordOnce(t *testing.T) {
	c := newClientsServer(t, "")
	_, body := submit(t, c.h, http.MethodGet, "/ng/reglages/securite/clients", sessionCookies(), nil, nil)
	if strings.Contains(body, `value="iphone"`) || !strings.Contains(body, `name="genre" value="autre"`) {
		t.Error("sans -clients, pas de profil")
	}
	if res, _ := c.create(t, kindIPhone, "iPhone"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("profil sans -clients : %d", res.StatusCode)
	}
	res, body := c.create(t, kindOther, "Thunderbird")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "mot-de-passe-neuf") || !strings.Contains(body, `data-copier="mot-de-passe-neuf"`) {
		t.Errorf("%d", res.StatusCode)
	}
	if len(c.st.security.created) != 1 || c.st.security.created[0].name != "Thunderbird" {
		t.Errorf("%+v", c.st.security.created)
	}
	if strings.Contains(c.log.String(), "mot-de-passe-neuf") {
		t.Error("le mot de passe au journal")
	}
	c = newClientsServer(t, clientsSpec)
	_, body = c.create(t, kindOther, "Thunderbird")
	for _, want := range []string{"imap.exemple.fr</code>, port 993, SSL/TLS", "smtp.exemple.fr</code>, port 587, STARTTLS", "eas.exemple.fr"} {
		if !strings.Contains(body, want) {
			t.Errorf("réglages : %q manque", want)
		}
	}
}

func TestClientsRefuseTakenAndReservedNames(t *testing.T) {
	c := newClientsServer(t, clientsSpec)
	c.st.security.apps = []mail.AppPassword{{Name: "iPhone de C"}}
	for _, name := range []string{"IPHONE DE C", "MCP — Claude", "  ", strings.Repeat("é", maxAppName+1)} {
		res, body := c.create(t, kindIPhone, name)
		if res.StatusCode != http.StatusUnprocessableEntity || profileLink.MatchString(body) {
			t.Errorf("%q : %d", name, res.StatusCode)
		}
	}
	if res, _ := c.create(t, "tablette", "iPad"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("genre : %d", res.StatusCode)
	}
	if res, body := c.create(t, kindOther, "pris"); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "déjà pris") {
		t.Errorf("refusé par le serveur : %d", res.StatusCode)
	}
	if len(c.st.security.created) != 0 {
		t.Error("créé")
	}
}

func TestProfileLinkServesOnce(t *testing.T) {
	c := newClientsServer(t, clientsSpec)
	res, body := c.create(t, kindIPhone, "iPhone de C")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `<svg class="qr"`) || !strings.Contains(body, "Ne le faites suivre à personne") {
		t.Fatalf("%d", res.StatusCode)
	}
	if len(c.st.security.created) != 0 {
		t.Fatal("« Créer » ne fait pas encore le mot de passe d’un profil")
	}
	for _, want := range []string{"le courrier et l’agenda (ActiveSync)", "Les contacts n’en font pas partie"} {
		if !strings.Contains(body, want) {
			t.Errorf("page du code : %q manque", want)
		}
	}
	link := profileLink.FindString(body)

	// The device opens the link, without the session's cookie.
	res, body = submit(t, c.h, http.MethodGet, link, nil, nil, nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Referrer-Policy") != "no-referrer" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	for _, want := range []string{c.account, "iPhone de C", "ActiveSync", `action="` + link + `"`, "Installer le profil"} {
		if !strings.Contains(body, want) {
			t.Errorf("page : %q manque", want)
		}
	}
	if strings.Contains(body, "<script") || len(c.st.security.created) != 0 {
		t.Error("la page du lien ne charge rien et ne crée rien")
	}
	// ActiveSync carries the mail and the calendar here, not the contacts: the page says so, and no longer says it brings them.
	for _, want := range []string{"le courrier et l’agenda (ActiveSync)", "Les contacts n’en font pas partie"} {
		if !strings.Contains(body, want) {
			t.Errorf("page du lien : %q manque", want)
		}
	}
	if strings.Contains(body, "les contacts (ActiveSync)") {
		t.Error("la page du lien promet les contacts par ActiveSync")
	}

	res, body = submit(t, c.h, http.MethodPost, link, nil, url.Values{}, nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != profileType ||
		res.Header.Get("Content-Disposition") != `attachment; filename="messagerie-iPhone-de-C.mobileconfig"` {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if len(c.st.security.created) != 1 || c.st.security.created[0] != (createdApp{"iPhone de C", "jeton-c@exemple.fr"}) {
		t.Errorf("%+v", c.st.security.created)
	}
	for _, want := range []string{"com.apple.eas.account", "<key>Host</key><string>eas.exemple.fr</string>", "<key>Password</key><string>mot-de-passe-neuf</string>", "<key>UserName</key><string>" + c.account + "</string>"} {
		if !strings.Contains(body, want) {
			t.Errorf("profil : %q manque", want)
		}
	}

	res, body = submit(t, c.h, http.MethodPost, link, nil, url.Values{}, nil)
	if res.StatusCode != http.StatusConflict || !strings.Contains(body, "déjà été installé") || strings.Contains(body, "mot-de-passe-neuf") {
		t.Errorf("une seconde fois : %d", res.StatusCode)
	}
	for _, secret := range []string{"mot-de-passe-neuf", c.account, link[len("/ng/profil/"):], "iPhone de C"} {
		if strings.Contains(c.log.String(), secret) {
			t.Errorf("%q au journal", secret)
		}
	}
}

func TestProfileOfTheMacAndOfAnIPhoneWithoutActiveSync(t *testing.T) {
	for _, tc := range []struct {
		spec, kind string
		mobile     bool
	}{
		{clientsSpec, kindMac, true},
		{"web=webmail.exemple.fr,imap=imap.exemple.fr,smtp=smtp.exemple.fr", kindIPhone, true},
		{clientsSpec, kindIPhone, false}, // the account may not use ActiveSync
	} {
		c := newClientsServer(t, tc.spec)
		c.st.security.state.MobileSync = tc.mobile
		link := c.link(t, tc.kind, "Appareil")
		_, body := submit(t, c.h, http.MethodPost, link, nil, url.Values{}, nil)
		for _, want := range []string{"com.apple.mail.managed", "<key>IncomingMailServerHostName</key><string>imap.exemple.fr</string>", "<key>OutgoingMailServerPortNumber</key><integer>587</integer>", "<key>OutgoingPassword</key><string>mot-de-passe-neuf</string>"} {
			if !strings.Contains(body, want) {
				t.Errorf("%+v : %q manque", tc, want)
			}
		}
		if strings.Contains(body, "com.apple.eas.account") {
			t.Errorf("%+v : ActiveSync", tc)
		}
	}
}

func TestProfileSealIsNotASession(t *testing.T) {
	c := newClientsServer(t, clientsSpec)
	link := c.link(t, kindIPhone, "iPhone")
	sealed := link[len("/ng/profil/"):]
	res, _ := submit(t, c.h, http.MethodGet, "/ng/", map[string]string{cookieSession: sealed}, nil, nil)
	if res.StatusCode == http.StatusOK {
		t.Error("le scellé d’un profil ouvre une session")
	}
	res, body := submit(t, c.h, http.MethodGet, "/ng/profil/"+sessionCookies()[cookieSession], nil, nil, nil)
	if res.StatusCode != http.StatusNotFound || !strings.Contains(body, "n’est pas valable") {
		t.Errorf("le cookie de session comme profil : %d", res.StatusCode)
	}
	res, _ = submit(t, c.h, http.MethodPost, "/ng/profil/"+sessionCookies()[cookieSession], nil, url.Values{}, nil)
	if res.StatusCode != http.StatusNotFound || len(c.st.security.created) != 0 {
		t.Errorf("%d", res.StatusCode)
	}
}

// forgedToken is the token of a profile link with its last two characters changed, each for another
// one: never the token itself, which a fixed tail would be one time in 4096.
func forgedToken(link string) string {
	tok := []byte(link[len("/ng/profil/"):])
	for i := len(tok) - 2; i < len(tok); i++ {
		if tok[i] == 'A' {
			tok[i] = 'B'
		} else {
			tok[i] = 'A'
		}
	}
	return string(tok)
}

func TestForgedTokenDiffersFromTheRealOne(t *testing.T) {
	for _, link := range []string{"/ng/profil/abcdAA", "/ng/profil/abcdBA", "/ng/profil/abcdAB", "/ng/profil/abcdzz"} {
		if forgedToken(link) == link[len("/ng/profil/"):] {
			t.Errorf("%s: the forged token is the real one", link)
		}
	}
}

func TestProfileLinkExpiresAndRefusesForgeries(t *testing.T) {
	c := newClientsServer(t, clientsSpec)
	link := c.link(t, kindMac, "Mac")
	seen := len(c.st.tokensSeen)
	c.clock = c.clock.Add(profileTerm)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		res, body := submit(t, c.h, method, link, nil, url.Values{}, nil)
		if res.StatusCode != http.StatusGone || !strings.Contains(body, "10 minutes") {
			t.Errorf("%s échu : %d", method, res.StatusCode)
		}
	}
	for _, forged := range []string{"abc", strings.Repeat("A", 9000), forgedToken(link)} {
		res, _ := submit(t, c.h, http.MethodPost, "/ng/profil/"+forged, nil, url.Values{}, nil)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("%.20q : %d", forged, res.StatusCode)
		}
	}
	if len(c.st.security.created) != 0 || len(c.st.tokensSeen) != seen {
		t.Error("le serveur de courrier a été appelé")
	}
}

func TestProfileWhenTheServerRefuses(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		want string
	}{
		{mail.ErrSession, http.StatusGone, "la session qui l’a créé est fermée"},
		{mail.ErrTooManyAppPasswords, http.StatusConflict, "nombre maximum"},
		{mail.ErrReauth, http.StatusForbidden, "Confirmez que c’est vous"},
		{errors.New("panne"), http.StatusBadGateway, "Réessayez"},
	} {
		c := newClientsServer(t, clientsSpec)
		link := c.link(t, kindIPhone, "iPhone")
		c.st.security.createErr = tc.err
		res, body := submit(t, c.h, http.MethodPost, link, nil, url.Values{}, nil)
		if res.StatusCode != tc.code || !strings.Contains(body, tc.want) {
			t.Errorf("%v : %d", tc.err, res.StatusCode)
		}
		if l := c.log.String(); strings.Contains(l, c.account) || strings.Contains(l, link[len("/ng/profil/"):]) {
			t.Errorf("%v : le compte ou le lien au journal", tc.err)
		}
	}
}

func TestProfileNeedsClients(t *testing.T) {
	c := newClientsServer(t, "")
	sealed := c.s.sealTicket(profileTicket{Term: c.clock.Add(time.Minute).Unix(), Account: c.account, Token: "jeton", Name: "x", Kind: kindMac})
	if res, _ := submit(t, c.h, http.MethodGet, "/ng/profil/"+sealed, nil, nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("%d", res.StatusCode)
	}
}

func TestMobileconfigIsValidXML(t *testing.T) {
	clients, err := ParseClients(clientsSpec)
	if err != nil {
		t.Fatal(err)
	}
	trap := `<a href="x">&]]></a>`
	for _, eas := range []bool{true, false} {
		doc := mobileconfig(french, profileTicket{Account: "c@exemple.fr", Name: trap, Kind: kindIPhone, EAS: eas}, `p<&>"'`, *clients)
		d := xml.NewDecoder(bytes.NewReader(doc))
		d.Strict = true
		var texts []string
		for {
			tok, err := d.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("XML : %v", err)
			}
			if cd, ok := tok.(xml.CharData); ok {
				texts = append(texts, string(cd))
			}
		}
		all := strings.Join(texts, "\n")
		if !strings.Contains(all, `p<&>"'`) || !strings.Contains(all, trap) {
			t.Error("les valeurs ne reviennent pas telles quelles")
		}
		if bytes.Contains(doc, []byte("]]>")) || bytes.Contains(doc, []byte("<a href")) {
			t.Error("non échappé")
		}
	}
	id1, uuid1 := profileID("c@exemple.fr", "iPhone", "profil")
	id2, uuid2 := profileID("C@exemple.fr", "iPhone", "profil")
	id3, uuid3 := profileID("c@exemple.fr", "Mac", "profil")
	if id1 != id2 || uuid1 != uuid2 || id1 == id3 || uuid1 == uuid3 {
		t.Error("identifiants")
	}
	if !regexp.MustCompile(`^[0-9A-F]{8}-[0-9A-F]{4}-8[0-9A-F]{3}-[89AB][0-9A-F]{3}-[0-9A-F]{12}$`).MatchString(uuid1) {
		t.Errorf("UUID %s", uuid1)
	}
}

func TestProfileFile(t *testing.T) {
	for name, want := range map[string]string{
		"iPhone de Cé <x>": "messagerie-iPhone-de-C-x.mobileconfig",
		"ééé":              "messagerie-appareil.mobileconfig",
		`a"b\c`:            "messagerie-a-b-c.mobileconfig",
	} {
		if got := profileFile(name); got != want {
			t.Errorf("%q : %q", name, got)
		}
	}
}

// TestProfileQRStaysReadable: a Zimbra token is a few hundred characters; the link that seals it,
// and the longest name, must stay a code an iPhone's camera reads off a screen.
func TestProfileQRStaysReadable(t *testing.T) {
	c := newClientsServer(t, clientsSpec)
	sealed := c.s.sealTicket(profileTicket{Term: c.clock.Unix(), Account: strings.Repeat("a", 40) + "@" + strings.Repeat("b", 20) + ".fr",
		Token: "0_" + strings.Repeat("f", 40) + "_" + strings.Repeat("e", 360), Name: strings.Repeat("n", maxAppName), Kind: kindIPhone, EAS: true})
	link := profileURL(c.s.clients, "/ng/profil/"+sealed)
	code, err := qr.Encode(link, qr.L)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("lien de %d caractères, QR de %d modules", len(link), code.Size)
	if len(link) > 1000 || code.Size > 101 { // version 21: 3 px a module at 288 px
		t.Errorf("lien de %d caractères, QR de %d modules", len(link), code.Size)
	}
}

// The profile is replaced, not doubled, when it is installed again: its identifiers are those of the profiles
// already installed (computed before the name « Fluid-NG »), and only the displayed name carries the brand.
func TestProfileIdentifiersStayWhenTheBrandChanges(t *testing.T) {
	id, uuid := profileID("c@exemple.fr", "iPhone", "profil")
	if id != "zcs-ng.messagerie.0c25667ce3d847b1" || uuid != "DA9A03D8-54F7-8A1C-8394-79E6F501CA1E" {
		t.Errorf("l'identifiant du profil a changé : %s %s", id, uuid)
	}
	aid, auuid := profileID("c@exemple.fr", "iPhone", "compte")
	if aid != "zcs-ng.messagerie.f8337498d9e51914" || auuid != "09085991-45C0-835F-9F0B-0ADFD12DCB24" {
		t.Errorf("l'identifiant du compte a changé : %s %s", aid, auuid)
	}
	doc := string(mobileconfig(french, profileTicket{Account: "c@exemple.fr", Name: "iPhone", Kind: kindIPhone}, "mdp", Clients{}))
	for _, want := range []string{"<string>" + id + "</string>", "<string>" + uuid + "</string>", "<string>Fluid-NG — messagerie de c@exemple.fr</string>"} {
		if !strings.Contains(doc, want) {
			t.Errorf("profil sans %s", want)
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // the zones of these tests, in a container without the system's too

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

var errTest = errors.New("essai : refusé")

// gwNow is the clock of these tests, the webmail's and the gateway's.
var gwNow = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

const gwSession = "jeton-c@exemple.fr" // the session sessionCookies carries

// falseGateway plays front.sock on a Unix socket, for the account of gwSession: it reads the
// requests as strictly as the gateway does, lists its grants, and removes those it is asked to.
type falseGateway struct {
	socket string

	mu         sync.Mutex
	known      string // the session mailboxd accepts
	door       bool   // the administrator lets the account in, and it is active unless inactive
	inactive   bool   // the account may activate MCP, and has not
	complete   bool
	maxDays    int // the ceiling of the account's domain the list tells; 0: it tells none
	grants     []gatewayGrant
	paths      []string               // what was asked, in order
	clients    []string               // the browser's address of each request
	revokes    []gatewayRevokeRequest // the revocations asked
	down       bool                   // every request answers 503 unavailable
	failID     map[string]bool        // a revocation of these answers 503
	sessionID  map[string]bool        // a revocation of these answers that the session is refused
	goneID     map[string]bool        // these were removed by someone else meanwhile: removed false
	other      map[string]string      // the app_password the revocation of these names, whatever the grant's
	afterList  func()                 // called once the list is made, before it is answered
	listStatus int                    // the list answers this status, with {"error": listError}
	listError  string
	listRaw    string        // the list answers 200 with this body
	listLead   int           // the list's answer starts with that many spaces
	hang       chan struct{} // when set, the list waits for it to close
	credential string        // the kind the list says new grants hold: "mcp", or "" for an application password

	creates      []gatewayCreateRequest // the creations asked
	createStatus int                    // a creation answers this status, with {"error": createError}
	createError  string
	createRaw    string // a creation answers 200 with this body
	createCut    bool   // a creation closes the connection without an answer

	renews      []gatewayRenewRequest // the renewals asked
	renewStatus int                   // a renewal answers this status, with {"error": renewError}
	renewError  string
	renewRaw    string // a renewal answers 200 with this body
	renewCut    bool   // a renewal closes the connection without an answer

	links      map[string]string    // the message each link opens to, for the account of known
	linksAsked []gatewayLinkRequest // the links asked
	linkStatus int                  // a link answers this status, with {"error": linkError}
	linkError  string
	linkRaw    string // a link answers 200 with this body

	activations      []bool   // what each activation asked: true to activate
	activationStatus int      // an activation answers this status, with {"error": activationError}
	activationError  string   //
	activationNames  []string // and these application passwords in the refusal, when set
}

func newFalseGateway(t *testing.T) *falseGateway {
	t.Helper()
	// A short directory: a socket's path is bound to about a hundred bytes.
	dir, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &falseGateway{socket: filepath.Join(dir, "front.sock"), known: gwSession, door: true, complete: true,
		failID: map[string]bool{}, sessionID: map[string]bool{}, goneID: map[string]bool{}, other: map[string]string{},
		links: map[string]string{}}
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return f
}

func gwAnswer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *falseGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case gatewayPathCreate:
		f.serveCreate(w, r)
		return
	case gatewayPathRenew:
		f.serveRenew(w, r)
		return
	case gatewayPathLink:
		f.serveLink(w, r)
		return
	case gatewayPathActivation:
		f.serveActivation(w, r)
		return
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var q gatewayRevokeRequest
	var err error
	switch r.URL.Path {
	case gatewayPathGrants:
		err = dec.Decode(&q.gatewayCommon)
	case gatewayPathRevoke:
		err = dec.Decode(&q)
	default:
		gwAnswer(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if err != nil || r.Method != http.MethodPost {
		gwAnswer(w, http.StatusBadRequest, map[string]string{"error": "invalid"})
		return
	}
	f.mu.Lock()
	f.paths, f.clients = append(f.paths, r.URL.Path), append(f.clients, q.Client)
	down, known := f.down, f.known
	f.mu.Unlock()
	switch {
	case q.Session != known:
		gwAnswer(w, http.StatusUnauthorized, map[string]string{"error": gatewaySessionRefused})
		return
	case down:
		gwAnswer(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
		return
	}
	if r.URL.Path == gatewayPathGrants {
		f.mu.Lock()
		hang := f.hang
		f.mu.Unlock()
		if hang != nil {
			<-hang
		}
		f.mu.Lock()
		out := gatewayGrants{Door: f.door && !f.inactive, Allowed: f.door, Active: f.door && !f.inactive,
			MaxDays: f.maxDays, Complete: f.complete, Grants: slices.Clone(f.grants), Credential: f.credential}
		status, code, after, raw, lead := f.listStatus, f.listError, f.afterList, f.listRaw, f.listLead
		f.mu.Unlock()
		if out.Grants == nil {
			out.Grants = []gatewayGrant{}
		}
		if after != nil {
			after()
		}
		switch {
		case status != 0:
			gwAnswer(w, status, map[string]string{"error": code})
		case raw != "":
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, raw)
		case lead > 0:
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, strings.Repeat(" ", lead))
			_ = json.NewEncoder(w).Encode(out)
		default:
			gwAnswer(w, http.StatusOK, out)
		}
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revokes = append(f.revokes, q)
	switch {
	case f.failID[q.ID]:
		gwAnswer(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
		return
	case f.sessionID[q.ID]:
		gwAnswer(w, http.StatusUnauthorized, map[string]string{"error": gatewaySessionRefused})
		return
	}
	i := slices.IndexFunc(f.grants, func(g gatewayGrant) bool { return g.ID == q.ID })
	if i < 0 || f.goneID[q.ID] {
		gwAnswer(w, http.StatusOK, gatewayRevoked{})
		return
	}
	g := f.grants[i]
	f.grants = slices.Delete(f.grants, i, i+1)
	name := g.AppPassword
	if other, ok := f.other[q.ID]; ok {
		name = other
	}
	gwAnswer(w, http.StatusOK, gatewayRevoked{Removed: true, AppPassword: name, Credential: g.Credential})
}

// gwToken is the token of the grants the false gateway creates.
const gwToken = "zcsng_mcp_00112233445566778899aabbccddeeff_c2VjcmV0LWR1LWZhdXgtamV0b24tZGUtbC1lc3NhaQ"

// serveCreate plays a creation: the provisional token "provisoire" and the code "123456" write the
// grant n1, for as many days as asked, and answer its token.
func (f *falseGateway) serveCreate(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var q gatewayCreateRequest
	if err := dec.Decode(&q); err != nil || r.Method != http.MethodPost {
		gwAnswer(w, http.StatusBadRequest, map[string]string{"error": refusedInvalid})
		return
	}
	f.mu.Lock()
	f.paths, f.clients, f.creates = append(f.paths, r.URL.Path), append(f.clients, q.Client), append(f.creates, q)
	status, code, raw, cut, known := f.createStatus, f.createError, f.createRaw, f.createCut, f.known
	f.mu.Unlock()
	switch {
	case cut:
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			conn.Close()
		}
		return
	case q.Session != known:
		gwAnswer(w, http.StatusUnauthorized, map[string]string{"error": gatewaySessionRefused})
		return
	case status != 0:
		gwAnswer(w, status, map[string]string{"error": code})
		return
	case raw != "":
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, raw)
		return
	case q.Password != "":
		// The whole login by the password: this one is "bon-mot-de-passe", and the account has no second factor.
		if q.Early != "" || q.Password != "bon-mot-de-passe" {
			gwAnswer(w, http.StatusForbidden, map[string]string{"error": refusedPasswordRefused})
			return
		}
	case q.Early != "provisoire":
		gwAnswer(w, http.StatusForbidden, map[string]string{"error": refusedProvisionalExpired})
		return
	case q.Code != "123456":
		gwAnswer(w, http.StatusForbidden, map[string]string{"error": refusedCode})
		return
	}
	g := liveGrant("n1", q.Name)
	if f.credential == credentialMCP {
		g.Credential = credentialMCP
	}
	g.Created, g.Expires = gwNow, gwNow.AddDate(0, 0, q.Days)
	f.add(g)
	gwAnswer(w, http.StatusOK, gatewayCreated{ID: g.ID, Name: g.Name, AppPassword: g.AppPassword, Credential: g.Credential, Expires: g.Expires, Token: gwToken})
}

// serveRenew plays a renewal: the provisional token "provisoire" and the code "123456" move the end
// of a live grant of the list to as many days from now as asked, and answer it.
func (f *falseGateway) serveRenew(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var q gatewayRenewRequest
	if err := dec.Decode(&q); err != nil || r.Method != http.MethodPost {
		gwAnswer(w, http.StatusBadRequest, map[string]string{"error": refusedInvalid})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths, f.clients, f.renews = append(f.paths, r.URL.Path), append(f.clients, q.Client), append(f.renews, q)
	i := slices.IndexFunc(f.grants, func(g gatewayGrant) bool { return g.ID == q.ID })
	switch {
	case f.renewCut:
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			conn.Close()
		}
		return
	case q.Session != f.known:
		gwAnswer(w, http.StatusUnauthorized, map[string]string{"error": gatewaySessionRefused})
		return
	case f.renewStatus != 0:
		gwAnswer(w, f.renewStatus, map[string]string{"error": f.renewError})
		return
	case f.renewRaw != "":
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, f.renewRaw)
		return
	case i < 0:
		gwAnswer(w, http.StatusNotFound, map[string]string{"error": refusedGrantNotFound})
		return
	case f.grants[i].State != grantLive:
		gwAnswer(w, http.StatusConflict, map[string]string{"error": refusedNotLive})
		return
	case q.Password != "":
		if q.Early != "" || q.Password != "bon-mot-de-passe" {
			gwAnswer(w, http.StatusForbidden, map[string]string{"error": refusedPasswordRefused})
			return
		}
	case q.Early != "provisoire":
		gwAnswer(w, http.StatusForbidden, map[string]string{"error": refusedProvisionalExpired})
		return
	case q.Code != "123456":
		gwAnswer(w, http.StatusForbidden, map[string]string{"error": refusedCode})
		return
	}
	f.grants[i].Expires = gwNow.AddDate(0, 0, q.Days)
	gwAnswer(w, http.StatusOK, gatewayRenewed{ID: q.ID, Expires: f.grants[i].Expires})
}

// serveLink opens a link, as the gateway does: for the account of known only.
func (f *falseGateway) serveLink(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var q gatewayLinkRequest
	if err := dec.Decode(&q); err != nil || r.Method != http.MethodPost {
		gwAnswer(w, http.StatusBadRequest, map[string]string{"error": "invalid"})
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths, f.clients, f.linksAsked = append(f.paths, r.URL.Path), append(f.clients, q.Client), append(f.linksAsked, q)
	message, found := f.links[q.ID]
	switch {
	case q.Session != f.known:
		gwAnswer(w, http.StatusUnauthorized, map[string]string{"error": gatewaySessionRefused})
	case f.linkStatus != 0:
		gwAnswer(w, f.linkStatus, map[string]string{"error": f.linkError})
	case f.linkRaw != "":
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, f.linkRaw)
	case !found:
		gwAnswer(w, http.StatusNotFound, map[string]string{"error": refusedLinkNotFound})
	default:
		gwAnswer(w, http.StatusOK, gatewayLinked{Message: message})
	}
}

// renewed is the renewals asked.
func (f *falseGateway) renewed() []gatewayRenewRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.renews)
}

// created is the creations asked.
func (f *falseGateway) created() []gatewayCreateRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.creates)
}

func (f *falseGateway) add(g ...gatewayGrant) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants = append(f.grants, g...)
}

// revoked is the revocations asked, as « id:reason ».
func (f *falseGateway) revoked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, q := range f.revokes {
		out = append(out, q.ID+":"+q.Reason)
	}
	return out
}

func (f *falseGateway) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.paths)
}

// serverGateway is the account c@exemple.fr, with the second factor and its application passwords,
// and the gateway behind f.
func serverGateway(t *testing.T) (http.Handler, *withSession, *falseGateway) {
	t.Helper()
	return serverGatewayLog(t, io.Discard)
}

// serverGatewayLog is serverGateway, its log written to w.
func serverGatewayLog(t *testing.T, w io.Writer) (http.Handler, *withSession, *falseGateway) {
	t.Helper()
	f := newFalseGateway(t)
	st := &withSession{Store: demo.New(gwNow)}
	if err := st.Store.WriteTimezone(context.Background(), "UTC"); err != nil {
		t.Fatal(err)
	}
	st.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(w, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return gwNow }
	s.UseGateway(f.socket)
	return s.Handler(), st, f
}

// liveGrant is a grant of a month ago that can still serve for a month, its application password
// named as the gateway names it.
func liveGrant(id, name string) gatewayGrant {
	return gatewayGrant{ID: id, Name: name, AppPassword: mcpPrefix + name, Created: gwNow.AddDate(0, -1, 0),
		Expires: gwNow.AddDate(0, 1, 0), State: grantLive}
}

// appPassword is an application password created age ago.
func appPassword(name string, age time.Duration) mail.AppPassword {
	return mail.AppPassword{Name: name, Created: gwNow.Add(-age)}
}

const (
	pathVisit  = "/ng/reglages/securite/applications-connectees/visite"
	pathRemove = "/ng/reglages/securite/applications-connectees/retirer"
	loadsVisit = `hx-trigger="load"`
)

func readSecurity(t *testing.T, h http.Handler) string {
	t.Helper()
	res, body := submit(t, h, http.MethodGet, "/ng/reglages/securite", sessionCookies(), nil, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	return body
}

// visitFromPage is the POST the page makes once loaded, as htmx sends it.
func visitFromPage(t *testing.T, h http.Handler) (*http.Response, string) {
	t.Helper()
	return submit(t, h, http.MethodPost, pathVisit, sessionCookies(), url.Values{},
		map[string]string{"HX-Request": "true", "X-CSRF-Token": tokenCSRFTest})
}

// The card lists every grant with what it can still do, and what the visit will remove; the mail
// clients' list no longer shows the gateway's application passwords.
func TestConnectedCard(t *testing.T) {
	h, st, f := serverGateway(t)
	used := gwNow.Add(-2 * time.Hour)
	withUse := liveGrant("l1", "Claude")
	withUse.LastUsed, withUse.LastFrom = &used, "192.0.2.7"
	expired := liveGrant("e1", "Ancien")
	expired.State, expired.Expires = grantExpired, time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	refused := liveGrant("d1", "Refusé")
	refused.State, refused.Dead = grantDead, deadRefused
	otherAccount := liveGrant("d2", "Ailleurs")
	otherAccount.State, otherAccount.Dead = grantDead, deadOtherAccount
	deadOther := liveGrant("d3", "Autre")
	deadOther.State, deadOther.Dead = grantDead, "other"
	unknown := liveGrant("u1", "Inconnu")
	unknown.State = "sleeping"
	noFrom := liveGrant("l3", "Sans adresse")
	usedEarlier := gwNow.Add(-3 * time.Hour)
	noFrom.LastUsed = &usedEarlier
	f.add(withUse, liveGrant("l2", "Jamais"), noFrom, expired, refused, otherAccount, deadOther, unknown, liveGrant("g1", "Perdu"))
	st.security.apps = []mail.AppPassword{appPassword("Thunderbird", 48*time.Hour), appPassword(mcpPrefix+"Claude", 30*24*time.Hour),
		appPassword(mcpPrefix+"Jamais", 30*24*time.Hour), appPassword(mcpPrefix+"Sans adresse", 30*24*time.Hour)}
	body := readSecurity(t, h)
	for _, want := range []string{
		`id="applications-connectees"`, "Applications connectées",
		"Claude", "Peut lire votre boîte jusqu’au 04/12/2026", "utilisé le 04/11/2026 à 10:00 depuis 192.0.2.7",
		"Jamais", "Peut lire votre boîte jusqu’au 04/12/2026 · jamais utilisé</span>",
		"Sans adresse", "utilisé le 04/11/2026 à 09:00</span>",
		"Ancien", "Échu le 30/10/2026",
		"Arrêté : le serveur de messagerie a refusé son mot de passe d’application ou votre compte",
		"Arrêté : son mot de passe d’application ouvrait un autre compte que le vôtre",
		"Arrêté : le serveur de messagerie l’a refusé",
		"Inconnu", "État inconnu",
		"Perdu", "Ne peut plus servir : son mot de passe d’application a été retiré du compte",
		"Créé le 04/10/2026",
		`action="/ng/reglages/securite/applications-connectees/retirer"><input type="hidden" name="csrf" value="` + tokenCSRFTest +
			`"><input type="hidden" name="id" value="g1">`,
		// The line the visit's answer replaces when it cannot act (HX-Retarget), and what it asks.
		`<p class="discret" id="connectees-visite" role="status" hx-post="/ng/reglages/securite/applications-connectees/visite" ` +
			`hx-trigger="load" hx-target="#applications-connectees" hx-swap="outerHTML">`,
		"Retirer ce qui ne peut plus servir",
		"Thunderbird",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, `name="nom" value="`+mcpPrefix) {
		t.Error("an application password of the gateway's is among the mail clients'")
	}
	if strings.Contains(body, "Votre administrateur a fermé") {
		t.Error("door open")
	}
	if got := f.revoked(); got != nil || st.security.revokedApps != nil {
		t.Errorf("a GET removed: %v %v", got, st.security.revokedApps)
	}
}

// Door closed, the account still sees its grants and can remove them; with none, there is no card.
// Door open with none, the card says so. Nothing to remove: the page does not ask to.
func TestConnectedCardShows(t *testing.T) {
	h, st, f := serverGateway(t)
	// Younger than the grace: a creation may be half way, and no card shows for it.
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", leftoverGrace-time.Second)}
	f.door = false
	if body := readSecurity(t, h); strings.Contains(body, "Applications connectées") {
		t.Error("door closed, no grant: a card")
	}
	f.add(liveGrant("l1", "Claude"))
	body := readSecurity(t, h)
	if !strings.Contains(body, "Votre administrateur a fermé cet accès") || !strings.Contains(body, `name="id" value="l1"`) {
		t.Error("door closed, a grant: no card")
	}
	if strings.Contains(body, loadsVisit) {
		t.Error("nothing to remove, and the page asks")
	}
	f.door, f.grants = true, nil
	st.security.apps = nil
	if body := readSecurity(t, h); !strings.Contains(body, "Aucune application n’a accès à votre boîte.") {
		t.Error("door open, no grant")
	}
}

// Door closed and no grant, an application password of the gateway's that no grant holds keeps the
// card once older than the grace, as a closure by the administrator leaves them: it opens IMAP and
// POP, and the visit removes it; nothing left, the card goes. Younger, it may be a creation half
// way: no card.
func TestConnectedCardShowsALeftover(t *testing.T) {
	h, st, f := serverGateway(t)
	f.door = false
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Laissé", leftoverGrace-time.Second), appPassword("Thunderbird", time.Hour)}
	if body := readSecurity(t, h); strings.Contains(body, "Applications connectées") {
		t.Error("a leftover younger than the grace: a card")
	}
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Laissé", leftoverGrace), appPassword("Thunderbird", time.Hour)}
	body := readSecurity(t, h)
	if !strings.Contains(body, `id="applications-connectees"`) || !strings.Contains(body, loadsVisit) {
		t.Fatal("a leftover older than the grace: no card, or no visit")
	}
	if len(st.security.revokedApps) != 0 {
		t.Fatalf("a GET removed: %q", st.security.revokedApps)
	}
	res, body := visitFromPage(t, h)
	if res.StatusCode != http.StatusOK || !slices.Equal(st.security.revokedApps, []string{mcpPrefix + "Laissé"}) ||
		!strings.Contains(body, "Le mot de passe d’application « MCP — Laissé », créé le 04/11/2026, qu’aucune autorisation ne tenait.") {
		t.Fatalf("%d %q %s", res.StatusCode, st.security.revokedApps, body)
	}
	if body := readSecurity(t, h); strings.Contains(body, "Applications connectées") || !strings.Contains(body, "Thunderbird") {
		t.Error("nothing left: a card, or the mail client's password gone")
	}
	if got := f.revoked(); len(got) != 0 {
		t.Errorf("grants revoked: %q", got)
	}
}

// What the visit cannot judge, it does not offer to remove: a list the gateway says incomplete, an
// account whose application passwords are not read. Nor does the card say that a grant's password
// is gone when the passwords were not read.
func TestConnectedNoVisitWithoutWholeLists(t *testing.T) {
	h, st, f := serverGateway(t)
	expired := liveGrant("e1", "Ancien")
	expired.State = grantExpired
	f.add(expired, liveGrant("l1", "Claude"))
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Vieux", 30*24*time.Hour)}
	if body := readSecurity(t, h); !strings.Contains(body, loadsVisit) {
		t.Fatal("no visit with whole lists")
	}
	f.complete = false
	if body := readSecurity(t, h); strings.Contains(body, loadsVisit) || !strings.Contains(body, "Ancien") {
		t.Error("incomplete list")
	}
	f.complete = true
	st.security.state = mail.TwoFactor{Available: true}
	body := readSecurity(t, h)
	if strings.Contains(body, loadsVisit) || !strings.Contains(body, "Ancien") || !strings.Contains(body, "Échu le") {
		t.Error("second factor off: the grants show, and nothing is removed")
	}
	if !strings.Contains(body, "Peut lire votre boîte jusqu’au 04/12/2026") || strings.Contains(body, "Ne peut plus servir") {
		t.Error("second factor off: the passwords not read, a grant is said to have lost its own")
	}
	st.security.state = mail.TwoFactor{Available: true, Enabled: true}
	if body := readSecurity(t, h); strings.Contains(body, loadsVisit) {
		t.Error("no application passwords for the account")
	}
}

// The gateway down, the card says so and the page stays; a session it says refused sends to the
// login; without the gateway, no card, and the mail clients' list shows every password.
func TestConnectedGatewayFailures(t *testing.T) {
	h, st, f := serverGateway(t)
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", time.Hour)}
	f.down = true
	if body := readSecurity(t, h); !strings.Contains(body, "La liste des applications connectées est indisponible pour l’instant.") ||
		!strings.Contains(body, "Double authentification") {
		t.Error("gateway down")
	}
	f.down = false
	f.listStatus, f.listError = http.StatusUnauthorized, gatewaySessionRefused
	res, _ := submit(t, h, http.MethodGet, "/ng/reglages/securite", sessionCookies(), nil, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") {
		t.Errorf("session refused: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	f.listStatus, f.listError = http.StatusUnauthorized, "other"
	if body := readSecurity(t, h); !strings.Contains(body, "indisponible pour l’instant") {
		t.Error("a 401 without session_refused is not a session refused")
	}
	f.listStatus, f.listError = http.StatusForbidden, gatewaySessionRefused
	if body := readSecurity(t, h); !strings.Contains(body, "indisponible pour l’instant") {
		t.Error("session_refused without a 401 is not a session refused")
	}
	f.listStatus = 0
	f.add(liveGrant("l1", "Claude"))
	// An answer that cannot be read, and one longer than the webmail reads: the card says so.
	f.listRaw = `{"door": true, "complete": tr`
	if body := readSecurity(t, h); !strings.Contains(body, "indisponible pour l’instant") {
		t.Error("an answer that cannot be read")
	}
	f.listRaw, f.listLead = "", maxGatewayAnswer
	if body := readSecurity(t, h); !strings.Contains(body, "indisponible pour l’instant") || strings.Contains(body, `name="id" value="l1"`) {
		t.Error("an answer past the bound")
	}
	f.listLead = maxGatewayAnswer - 1024
	if body := readSecurity(t, h); !strings.Contains(body, `name="id" value="l1"`) {
		t.Error("an answer within the bound")
	}
	f.listLead = 0

	plain, st2 := serverSession(t)
	st2.security.state = mail.TwoFactor{Available: true, Enabled: true, AppPasswords: true}
	st2.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", time.Hour)}
	body := readSecurity(t, plain)
	if strings.Contains(body, "Applications connectées") || !strings.Contains(body, `name="nom" value="`+mcpPrefix+`Claude"`) {
		t.Error("without the gateway")
	}
}

// The browser's address goes with each request; unknown, the gateway is not asked.
func TestConnectedClientAddress(t *testing.T) {
	h, _, f := serverGateway(t)
	f.add(liveGrant("l1", "Claude"))
	from := func(addr string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/ng/reglages/securite", nil)
		r.RemoteAddr = addr
		for k, v := range sessionCookies() {
			r.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	from("198.51.100.7:40000")
	if got := f.clients; len(got) != 1 || got[0] != "198.51.100.7" {
		t.Fatalf("%q", got)
	}
	w := from("@") // a local socket the front was not told to trust
	if body := w.Body.String(); w.Code != http.StatusOK || !strings.Contains(body, "indisponible pour l’instant") {
		t.Errorf("%d", w.Code)
	}
	if got := f.asked(); len(got) != 1 {
		t.Errorf("asked without the address: %q", got)
	}
}

// The visit removes what can no longer serve, with the reason, then the application passwords:
// those of the grants it removed when the account still had them, and the gateway's that no grant
// holds, past the grace. Nothing else. Again, it removes nothing more.
func TestConnectedVisit(t *testing.T) {
	h, st, f := serverGateway(t)
	expired := liveGrant("e1", "Ancien")
	expired.State, expired.Expires = grantExpired, time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	dead := liveGrant("d1", "Refusé")
	dead.State, dead.Dead = grantDead, deadRefused
	odd := liveGrant("o1", "Bizarre")
	odd.AppPassword = "Bizarre" // not named as the gateway names them: not judged by its password
	unknown := liveGrant("u1", "Inconnu")
	unknown.State = "sleeping" // a state this webmail does not know: not judged, its password gone or not
	f.add(liveGrant("l1", "Claude"), expired, dead, liveGrant("g1", "Perdu"), odd, unknown)
	st.security.apps = []mail.AppPassword{
		appPassword(mcpPrefix+"Claude", 30*24*time.Hour),
		appPassword(mcpPrefix+"Ancien", 30*24*time.Hour),
		appPassword(mcpPrefix+"Refusé", 30*24*time.Hour),
		appPassword(mcpPrefix+"Vieux", 11*time.Minute),
		appPassword(mcpPrefix+"Borne", leftoverGrace),
		appPassword(mcpPrefix+"Presque", leftoverGrace-time.Second),
		{Name: mcpPrefix + "Sans date", Created: time.UnixMilli(0)},
		appPassword(mcpPrefix+"À venir", -time.Hour),
		appPassword("Thunderbird", 30*24*time.Hour),
		appPassword("mcp — minuscules", 30*24*time.Hour),
	}
	res, body := visitFromPage(t, h)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	if got, want := f.revoked(), []string{"e1:expired", "d1:dead", "g1:app_password_gone"}; !slices.Equal(got, want) {
		t.Errorf("grants: %q, want %q", got, want)
	}
	if got, want := st.security.revokedApps, []string{mcpPrefix + "Ancien", mcpPrefix + "Refusé", mcpPrefix + "Vieux", mcpPrefix + "Borne"}; !slices.Equal(got, want) {
		t.Errorf("application passwords: %q, want %q", got, want)
	}
	for _, want := range []string{
		`<section class="carte" id="applications-connectees">`, "Retiré à cette visite",
		"« Ancien », créé le 04/10/2026. Son accès ne pouvait plus servir : son échéance était passée, le 30/10/2026. L’application qui le détenait ne lit plus votre boîte.",
		"« Refusé », créé le 04/10/2026. Son accès ne pouvait plus servir : le serveur de messagerie a refusé son mot de passe d’application ou votre compte.",
		"« Perdu », créé le 04/10/2026. Son accès ne pouvait plus servir : son mot de passe d’application, « MCP — Perdu », avait été retiré du compte.",
		"Le mot de passe d’application « MCP — Vieux », créé le 04/11/2026, qu’aucune autorisation ne tenait. S’il avait été créé à la main sous ce nom, pour un logiciel de messagerie, ce logiciel devra en recevoir un nouveau.",
		"« MCP — Borne »", `name="id" value="l1"`, `name="id" value="o1"`, `name="id" value="u1"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, unwanted := range []string{loadsVisit, `name="id" value="e1"`, `name="id" value="g1"`, "Réessayer", "<html", french.T(appLeftBehind)} {
		if strings.Contains(body, unwanted) {
			t.Errorf("%q in the answer", unwanted)
		}
	}
	_, body = visitFromPage(t, h)
	if got := f.revoked(); len(got) != 3 || len(st.security.revokedApps) != 4 {
		t.Errorf("again: %q %q", got, st.security.revokedApps)
	}
	if strings.Contains(body, "Retiré à cette visite") || !strings.Contains(body, `name="id" value="l1"`) {
		t.Error("again: something said removed")
	}
}

// What the visit could not remove stays, a line says so, and a button, not the page, asks again.
// A grant removed meanwhile by someone else is gone: nothing said. An application password that
// could not follow its grant is said to stay, unusable.
func TestConnectedVisitPartial(t *testing.T) {
	h, st, f := serverGateway(t)
	for _, id := range []string{"e1", "e2", "e3"} {
		g := liveGrant(id, "Échu "+id)
		g.State = grantExpired
		f.add(g)
		st.security.apps = append(st.security.apps, appPassword(mcpPrefix+"Échu "+id, 30*24*time.Hour))
	}
	f.failID["e1"], f.goneID["e2"] = true, true
	_, body := visitFromPage(t, h)
	if got := f.revoked(); !slices.Equal(got, []string{"e1:expired", "e2:expired", "e3:expired"}) {
		t.Errorf("%q", got)
	}
	if got := st.security.revokedApps; !slices.Equal(got, []string{mcpPrefix + "Échu e3"}) {
		t.Errorf("%q", got)
	}
	for _, want := range []string{"« Échu e3 »", french.T(visitPartial), ">Réessayer</button>", `name="id" value="e1"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, loadsVisit) || strings.Contains(body, "« Échu e2 »") || strings.Contains(body, "« Échu e1 », créé") {
		t.Error(body)
	}

	h, st, f = serverGateway(t)
	g := liveGrant("e1", "Échu")
	g.State = grantExpired
	f.add(g)
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Échu", 30*24*time.Hour)}
	st.security.revokeAppErr = errTest
	_, body = visitFromPage(t, h)
	if !strings.Contains(body, "« Échu », créé le 04/10/2026. Son accès ne pouvait plus servir : son échéance était passée, le 04/12/2026. L’application qui le détenait ne lit plus votre boîte."+french.T(appLeftBehind)) {
		t.Error(body)
	}
	if strings.Contains(body, french.T(visitPartial)) {
		t.Error("the grant is removed: not a failure")
	}

	// A password alone that cannot be revoked is a failure; a grant gone meanwhile is not, nor is it
	// said removed.
	h, st, f = serverGateway(t)
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Vieux", 30*24*time.Hour)}
	st.security.revokeAppErr = errTest
	_, body = visitFromPage(t, h)
	if !strings.Contains(body, french.T(visitPartial)) || !strings.Contains(body, ">Réessayer</button>") || strings.Contains(body, "Retiré à cette visite") {
		t.Errorf("a password alone not revoked: %s", body)
	}
	h, st, f = serverGateway(t)
	g = liveGrant("e1", "Échu")
	g.State = grantExpired
	f.add(g)
	f.goneID["e1"] = true
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Échu", 30*24*time.Hour)}
	_, body = visitFromPage(t, h)
	if got := f.revoked(); !slices.Equal(got, []string{"e1:expired"}) {
		t.Errorf("%q", got)
	}
	for _, unwanted := range []string{"Retiré à cette visite", "<li>", french.T(visitPartial), "Réessayer"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("removed meanwhile: %q in the answer", unwanted)
		}
	}
	if st.security.revokedApps != nil {
		t.Errorf("%q", st.security.revokedApps)
	}
}

// Door closed, the visit that removes the last grant still answers the card: what it removed, and
// that the door is closed.
func TestConnectedVisitEmptiesAClosedDoor(t *testing.T) {
	h, st, f := serverGateway(t)
	g := liveGrant("e1", "Échu")
	g.State = grantExpired
	f.add(g)
	f.door = false
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Échu", 30*24*time.Hour)}
	res, body := visitFromPage(t, h)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, want := range []string{`id="applications-connectees"`, "Retiré à cette visite", "« Échu », créé", "Votre administrateur a fermé",
		"Aucune application n’a accès à votre boîte."} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if body := readSecurity(t, h); strings.Contains(body, "Applications connectées") {
		t.Error("door closed, nothing left: a card on the next visit")
	}
}

// The visit revokes the application password the gateway names only when it is the grant's, under
// the gateway's prefix, and the account had it.
func TestConnectedVisitRevokesOnlyTheGrantsPassword(t *testing.T) {
	h, st, f := serverGateway(t)
	for _, id := range []string{"e1", "e2", "e3"} {
		g := liveGrant(id, id)
		g.State = grantExpired
		f.add(g)
	}
	f.grants[2].State, f.grants[2].Dead, f.grants[2].AppPassword = grantDead, deadRefused, "Thunderbird"
	f.add(liveGrant("l1", "Autre"))
	f.other["e1"] = mcpPrefix + "Autre"
	st.security.apps = []mail.AppPassword{appPassword("Thunderbird", 30*24*time.Hour), appPassword(mcpPrefix+"e1", 30*24*time.Hour),
		appPassword(mcpPrefix+"Autre", 30*24*time.Hour)}
	visitFromPage(t, h)
	if got := f.revoked(); len(got) != 3 {
		t.Errorf("%q", got)
	}
	// e1's answer names another password of the gateway's, held by l1; e2's was not in the account;
	// e3's is in it, but not under the gateway's prefix. « MCP — e1 » stays: held by e1 when the
	// lists were read, it is a password alone for the next visit.
	if got := st.security.revokedApps; got != nil {
		t.Errorf("%q", got)
	}
	visitFromPage(t, h)
	if got := st.security.revokedApps; !slices.Equal(got, []string{mcpPrefix + "e1"}) {
		t.Errorf("next visit: %q", got)
	}
}

// A visit that cannot act removes nothing, changes only its line, and asks nothing again; without
// JavaScript, the settings say why.
func TestConnectedVisitRefused(t *testing.T) {
	setUp := func() (http.Handler, *withSession, *falseGateway) {
		h, st, f := serverGateway(t)
		g := liveGrant("e1", "Échu")
		g.State = grantExpired
		f.add(g)
		st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Échu", 30*24*time.Hour), appPassword(mcpPrefix+"Vieux", 30*24*time.Hour)}
		return h, st, f
	}
	nothing := func(t *testing.T, st *withSession, f *falseGateway) {
		t.Helper()
		if got := f.revoked(); got != nil || st.security.revokedApps != nil {
			t.Errorf("removed: %q %q", got, st.security.revokedApps)
		}
	}
	line := func(t *testing.T, res *http.Response, body, want string) {
		t.Helper()
		if res.StatusCode != http.StatusOK || res.Header.Get("HX-Retarget") != "#connectees-visite" || res.Header.Get("HX-Reswap") != "outerHTML" {
			t.Errorf("%d %q %q", res.StatusCode, res.Header.Get("HX-Retarget"), res.Header.Get("HX-Reswap"))
		}
		if body != `<p class="erreur" id="connectees-visite" role="status">`+want+`</p>` {
			t.Errorf("%q", body)
		}
	}
	t.Run("csrf", func(t *testing.T) {
		h, st, f := setUp()
		res, body := submit(t, h, http.MethodPost, pathVisit, sessionCookies(), url.Values{},
			map[string]string{"HX-Request": "true", "X-CSRF-Token": "périmé-périmé-périmé-périmé-périmé"})
		line(t, res, body, french.T(visitExpired))
		res, _ = submit(t, h, http.MethodPost, pathVisit, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}},
			map[string]string{"HX-Request": "true", "Sec-Fetch-Site": "cross-site"})
		if res.Header.Get("HX-Retarget") == "" {
			t.Error("another site")
		}
		res, _ = submit(t, h, http.MethodPost, pathVisit, sessionCookies(), url.Values{}, nil)
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("without htmx: %d", res.StatusCode)
		}
		nothing(t, st, f)
		if got := f.asked(); got != nil {
			t.Errorf("asked: %q", got)
		}
	})
	t.Run("gateway down", func(t *testing.T) {
		h, st, f := setUp()
		f.down = true
		res, body := visitFromPage(t, h)
		line(t, res, body, french.T(visitUnavailable))
		nothing(t, st, f)
		res, body = submit(t, h, http.MethodPost, pathVisit, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}}, nil)
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, french.T(visitUnavailable)) || !strings.Contains(body, "Double authentification") {
			t.Errorf("without htmx: %d", res.StatusCode)
		}
	})
	t.Run("incomplete", func(t *testing.T) {
		h, st, f := setUp()
		f.complete = false
		res, body := visitFromPage(t, h)
		line(t, res, body, french.T(visitIncomplete))
		nothing(t, st, f)
	})
	t.Run("application passwords unreadable", func(t *testing.T) {
		h, st, f := setUp()
		st.security.appsErr = errTest
		res, body := visitFromPage(t, h)
		line(t, res, body, french.T(visitNoApps))
		nothing(t, st, f)
	})
	// The application passwords are read only when the second factor is on, and the account has them.
	for name, state := range map[string]mail.TwoFactor{
		"second factor off":            {Available: true},
		"second factor off, passwords": {Available: true, AppPasswords: true},
		"no application passwords":     {Available: true, Enabled: true},
	} {
		t.Run(name, func(t *testing.T) {
			h, st, f := setUp()
			st.security.state = state
			res, body := visitFromPage(t, h)
			if res.StatusCode != http.StatusOK || strings.Contains(body, "Retiré") || !strings.Contains(body, `name="id" value="e1"`) {
				t.Errorf("%d", res.StatusCode)
			}
			nothing(t, st, f)
		})
	}
	t.Run("mailbox server", func(t *testing.T) {
		h, st, f := setUp()
		st.security.stateErr = errTest
		res, body := visitFromPage(t, h)
		line(t, res, body, french.T(visitMailbox))
		nothing(t, st, f)
	})
	signIn := func(t *testing.T, res *http.Response) {
		t.Helper()
		if res.StatusCode != http.StatusUnauthorized || res.Header.Get("HX-Redirect") != "/ng/connexion" {
			t.Errorf("%d %q", res.StatusCode, res.Header.Get("HX-Redirect"))
		}
	}
	t.Run("session refused", func(t *testing.T) {
		h, st, f := setUp()
		f.listStatus, f.listError = http.StatusUnauthorized, gatewaySessionRefused
		res, _ := visitFromPage(t, h)
		signIn(t, res)
		nothing(t, st, f)
	})
	t.Run("session refused, second factor", func(t *testing.T) {
		h, st, f := setUp()
		st.security.stateErr = mail.ErrSession
		res, _ := visitFromPage(t, h)
		signIn(t, res)
		nothing(t, st, f)
	})
	t.Run("session refused, application passwords", func(t *testing.T) {
		h, st, f := setUp()
		st.security.appsErr = mail.ErrSession
		res, _ := visitFromPage(t, h)
		signIn(t, res)
		nothing(t, st, f)
	})
	// Refused while removing: the visit stops there, and the rest waits for the next.
	t.Run("session refused, removal", func(t *testing.T) {
		h, st, f := setUp()
		f.sessionID["e1"] = true
		res, _ := visitFromPage(t, h)
		signIn(t, res)
		if got := f.revoked(); !slices.Equal(got, []string{"e1:expired"}) || st.security.revokedApps != nil {
			t.Errorf("%q %q", got, st.security.revokedApps)
		}
	})
	t.Run("GET", func(t *testing.T) {
		h, st, f := setUp()
		res, _ := submit(t, h, http.MethodGet, pathVisit, sessionCookies(), nil, map[string]string{"X-CSRF-Token": tokenCSRFTest})
		if res.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%d", res.StatusCode)
		}
		nothing(t, st, f)
	})
	t.Run("without the gateway", func(t *testing.T) {
		h, _ := serverSession(t)
		if res, _ := visitFromPage(t, h); res.StatusCode != http.StatusNotFound {
			t.Errorf("%d", res.StatusCode)
		}
	})
}

// Without JavaScript, the button gives the settings, with what was removed, and asks nothing again.
func TestConnectedVisitWithoutScript(t *testing.T) {
	h, st, f := serverGateway(t)
	g := liveGrant("e1", "Échu")
	g.State = grantExpired
	f.add(g, liveGrant("e2", "Échu aussi"))
	f.failID["e2"] = true
	f.grants[1].State = grantExpired
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Échu", 30*24*time.Hour), appPassword(mcpPrefix+"Échu aussi", 30*24*time.Hour)}
	res, body := submit(t, h, http.MethodPost, pathVisit, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}}, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, want := range []string{"<html", "Double authentification", "Retiré à cette visite", "« Échu », créé", french.T(visitPartial), ">Réessayer</button>"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, loadsVisit) {
		t.Error("the page asks again by itself")
	}
}

// A creation that ends between the two reads leaves its application password without its grant,
// which the grace spares: the gateway is read first. Read the other way, the grant would show
// without its password, and be removed.
func TestConnectedReadsTheGatewayFirst(t *testing.T) {
	setUp := func() (http.Handler, *withSession, *falseGateway) {
		h, st, f := serverGateway(t)
		var once sync.Once
		create := func() {
			once.Do(func() {
				st.addApp(appPassword(mcpPrefix+"Neuf", 0))
				f.add(liveGrant("n1", "Neuf"))
			})
		}
		f.afterList, st.security.afterApps = create, create
		return h, st, f
	}
	h, st, f := setUp()
	if body := readSecurity(t, h); strings.Contains(body, loadsVisit) {
		t.Error("the page would remove a creation")
	}
	if got := f.asked(); !slices.Equal(got, []string{gatewayPathGrants}) {
		t.Errorf("%q", got)
	}
	h, st, f = setUp()
	visitFromPage(t, h)
	if got := f.revoked(); got != nil || st.security.revokedApps != nil {
		t.Errorf("a creation removed: %q %q", got, st.security.revokedApps)
	}
	if got := f.asked(); !slices.Equal(got, []string{gatewayPathGrants}) {
		t.Errorf("the visit read the gateway: %q", got)
	}
	if body := readSecurity(t, h); !strings.Contains(body, `name="id" value="n1"`) || strings.Contains(body, loadsVisit) {
		t.Error("the creation, once done")
	}
}

// Removing one grant: the gateway with the reason « requested », then its application password.
func TestConnectedRemove(t *testing.T) {
	h, st, f := serverGateway(t)
	f.add(liveGrant("l1", "Claude"), liveGrant("l2", "Autre"))
	f.other["l2"] = "Thunderbird"
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", time.Hour), appPassword("Thunderbird", time.Hour)}
	remove := func(id string, form url.Values) (*http.Response, string) {
		if form == nil {
			form = url.Values{"csrf": {tokenCSRFTest}, "id": {id}}
		}
		return submit(t, h, http.MethodPost, pathRemove, sessionCookies(), form, nil)
	}
	res, _ := remove("l1", nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/securite?ok=application-retiree" {
		t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if got := f.revoked(); !slices.Equal(got, []string{"l1:requested"}) {
		t.Errorf("%q", got)
	}
	if got := st.security.revokedApps; !slices.Equal(got, []string{mcpPrefix + "Claude"}) {
		t.Errorf("%q", got)
	}
	if res, _ = remove("l1", nil); res.Header.Get("Location") != "/ng/reglages/securite?ok=application-deja-retiree" || len(st.security.revokedApps) != 1 {
		t.Errorf("again: %q", res.Header.Get("Location"))
	}
	if res, _ = remove("l2", nil); res.Header.Get("Location") != "/ng/reglages/securite?ok=application-retiree" || len(st.security.revokedApps) != 1 {
		t.Errorf("a password not the gateway's: %q %q", res.Header.Get("Location"), st.security.revokedApps)
	}
	f.add(liveGrant("l3", "Trois"))
	st.security.revokeAppErr = errTest
	if res, _ = remove("l3", nil); res.Header.Get("Location") != "/ng/reglages/securite?ok=application-retiree-reste" {
		t.Errorf("password left: %q", res.Header.Get("Location"))
	}
	st.security.revokeAppErr = nil
	f.add(liveGrant("l4", "Quatre"))
	f.down = true
	res, body := remove("l4", nil)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "ne répond pas : rien n’est retiré") {
		t.Errorf("down: %d", res.StatusCode)
	}
	f.down = false
	for _, id := range []string{"", strings.Repeat("a", 65)} {
		if res, _ = remove(id, nil); res.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: %d", id, res.StatusCode)
		}
	}
	if res, _ = remove("", url.Values{"id": {"l4"}}); res.StatusCode != http.StatusForbidden {
		t.Errorf("csrf: %d", res.StatusCode)
	}
	if got := f.revoked(); len(got) != 4 { // l1 twice, l2, l3: neither l4, the gateway down, nor the refused
		t.Errorf("%q", got)
	}
	f.add(liveGrant("l5", "Cinq"))
	f.sessionID["l5"] = true
	if res, _ = remove("l5", nil); res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") ||
		len(st.security.revokedApps) != 1 {
		t.Errorf("session refused: %d %q %q", res.StatusCode, res.Header.Get("Location"), st.security.revokedApps)
	}
	for ok, want := range map[string]string{
		"application-retiree":       "Accès retiré : l’application ne lit plus votre boîte.",
		"application-retiree-reste": "Accès retiré : l’application ne lit plus votre boîte." + french.T(appLeftBehind),
		"application-deja-retiree":  "Cet accès était déjà retiré.",
	} {
		if got := settingsMessage(french, ok); got != want {
			t.Errorf("%s: %q", ok, got)
		}
	}
	plain, _ := serverSession(t)
	if res, _ := submit(t, plain, http.MethodPost, pathRemove, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "id": {"l1"}}, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("without the gateway: %d", res.StatusCode)
	}
}

// The names of the gateway's application passwords are not given by hand, whatever the case.
func TestReservedAppName(t *testing.T) {
	h, _ := serverSession(t)
	for name, refused := range map[string]bool{
		mcpPrefix + "Claude": true, "mcp — claude": true, " " + mcpPrefix + "x": true,
		mcpPrefix: false, // trimmed, it loses its last space: no longer the gateway's form
		"MCP x":   false, "MCP —": false, "Thunderbird": false,
	} {
		res, body := submit(t, h, http.MethodPost, "/ng/reglages/securite/applications", sessionCookies(),
			url.Values{"csrf": {tokenCSRFTest}, "nom": {name}}, nil)
		if got := strings.Contains(body, "sont réservés aux applications connectées"); got != refused {
			t.Errorf("%q: %d %v", name, res.StatusCode, got)
		}
	}
	// The form exactly, which no trimmed name can be.
	if !reservedAppName(mcpPrefix) || !reservedAppName("mcp — ") || reservedAppName("MCP —") {
		t.Error("the prefix alone")
	}
}

// A gateway that does not answer gives up the card, not the page. The page is waited for here a
// bounded time: without the webmail's own bound, this test fails instead of hanging.
func TestConnectedGatewayHangs(t *testing.T) {
	defer func(d time.Duration) { gatewayTimeout = d }(gatewayTimeout)
	gatewayTimeout = 200 * time.Millisecond
	h, _, f := serverGateway(t)
	f.hang = make(chan struct{})
	defer close(f.hang)
	r := httptest.NewRequest(http.MethodGet, "/ng/reglages/securite", nil)
	for k, v := range sessionCookies() {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(w, r)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the page waits for the gateway")
	}
	if body := w.Body.String(); w.Code != http.StatusOK || !strings.Contains(body, "indisponible pour l’instant") {
		t.Errorf("no word of it: %d", w.Code)
	}
}

// The dates are the account's zone, the gateway's and the account's alike.
func TestConnectedZone(t *testing.T) {
	h, st, f := serverGateway(t)
	if err := st.Store.WriteTimezone(t.Context(), "Pacific/Auckland"); err != nil { // UTC+13 in November
		t.Fatal(err)
	}
	used := gwNow.Add(-2 * time.Hour) // 10:00 UTC, 23:00 in Auckland
	live := liveGrant("l1", "Claude")
	live.LastUsed = &used
	expired := liveGrant("e1", "Ancien")
	expired.State, expired.Expires = grantExpired, time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	f.add(live, expired)
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Claude", 30*24*time.Hour), appPassword(mcpPrefix+"Ancien", 30*24*time.Hour),
		appPassword(mcpPrefix+"Vieux", 11*time.Minute)} // 11:49 UTC, past midnight in Auckland
	body := readSecurity(t, h)
	for _, want := range []string{"Créé le 05/10/2026", "Peut lire votre boîte jusqu’au 05/12/2026", "utilisé le 04/11/2026 à 23:00", "Échu le 31/10/2026"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	_, body = visitFromPage(t, h)
	for _, want := range []string{"« Ancien », créé le 05/10/2026. Son accès ne pouvait plus servir : son échéance était passée, le 31/10/2026.",
		"« MCP — Vieux », créé le 05/11/2026,"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// The webmail's log says what went wrong with the gateway, never the session, and keeps a refusal's
// code bounded.
func TestConnectedLogsNoSession(t *testing.T) {
	var log strings.Builder
	h, st, f := serverGatewayLog(t, &log)
	g := liveGrant("e1", "Échu")
	g.State = grantExpired
	f.add(g, liveGrant("l1", "Claude"))
	st.security.apps = []mail.AppPassword{appPassword(mcpPrefix+"Échu", 30*24*time.Hour)}
	f.failID["e1"] = true
	visitFromPage(t, h)
	submit(t, h, http.MethodPost, pathRemove, sessionCookies(), url.Values{"csrf": {tokenCSRFTest}, "id": {"e1"}}, nil)
	f.listStatus, f.listError = http.StatusServiceUnavailable, strings.Repeat("x", 1000)
	readSecurity(t, h)
	out := log.String()
	if strings.Contains(out, gwSession) {
		t.Error("the session is in the log")
	}
	if !strings.Contains(out, "connected applications: grant not removed") || !strings.Contains(out, "connected applications: list unreadable") {
		t.Errorf("%s", out)
	}
	if !strings.Contains(out, strings.Repeat("x", maxGatewayCode)) || strings.Contains(out, strings.Repeat("x", maxGatewayCode+1)) {
		t.Error("the refusal's code is not bounded")
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/audit"
	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/frontapi"
	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/issue"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/web"
)

// The webmail's copy of what travels on front.sock, against the gateway's own: its names, and its
// handler behind a socket, with the webmail in front of it. A request the gateway reads strictly
// refuses any field it does not know, and the page shows what each field of the answers says.

const (
	accountID   = "4d1a7c2e-0000-4000-8000-000000000001"
	accountName = "c@exemple.fr"
)

// openDoor is the door open for the account of these tests: its domain, and its activation.
func openDoor() grant.Door {
	return grant.Door{Version: grant.DoorVersion, Domains: []grant.Domain{{Name: "exemple.fr", Policy: grant.DefaultPolicy()}},
		Active: []grant.Activation{{Account: grant.Account{ID: accountID, Address: accountName}}}}
}

var contractNow = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

func TestGatewayCopies(t *testing.T) {
	want := map[string]string{
		"PathGrants": frontapi.PathGrants, "PathRevoke": frontapi.PathRevoke, "CodeSessionRefused": frontapi.CodeSessionRefused,
		"StateLive": frontapi.StateLive, "StateExpired": frontapi.StateExpired, "StateDead": frontapi.StateDead,
		"DeadRefused": frontapi.DeadRefused, "DeadOtherAccount": frontapi.DeadOtherAccount, "DeadBeforeActivation": frontapi.DeadBeforeActivation,
		"AppPasswordPrefix": grant.AppPasswordPrefix, "PathCreate": frontapi.PathCreate,
		"CodeInvalid": frontapi.CodeInvalid, "CodeUnavailable": frontapi.CodeUnavailable, "CodeBusy": frontapi.CodeBusy,
		"CodeCodeRefused": frontapi.CodeCodeRefused, "CodeProvisionalExpired": frontapi.CodeProvisionalExpired,
		"CodePasswordExpired": frontapi.CodePasswordExpired, "CodeDoorClosed": frontapi.CodeDoorClosed,
		"CodeNameTaken": frontapi.CodeNameTaken, "CodeFolderNotFound": frontapi.CodeFolderNotFound,
		"CodeFolderOutside": frontapi.CodeFolderOutside, "CodePerimeterEmpty": frontapi.CodePerimeterEmpty,
		"CodeLabelNotFound": frontapi.CodeLabelNotFound, "CodeLabelUnsearchable": frontapi.CodeLabelUnsearchable,
		"CodeTooManyAppPasswords": frontapi.CodeTooManyAppPasswords, "ScopeSearch": string(tools.ScopeSearch),
		"ScopeRead": string(tools.ScopeRead), "PathRenew": frontapi.PathRenew, "CodeGrantNotFound": frontapi.CodeGrantNotFound,
		"CodeNotLive": frontapi.CodeNotLive, "PathLink": frontapi.PathLink, "CodeLinkNotFound": frontapi.CodeLinkNotFound,
		"PathActivation": frontapi.PathActivation,
	}
	for name, v := range want {
		if got, ok := web.GatewayCopies[name]; !ok || got != v {
			t.Errorf("%s: the webmail has %q, the gateway %q", name, got, v)
		}
	}
	if len(web.GatewayCopies) != len(want) {
		t.Errorf("%d copies, %d checked", len(web.GatewayCopies), len(want))
	}
	if web.LeftoverGrace != issue.Fresh {
		t.Errorf("grace: %v, the gateway's %v", web.LeftoverGrace, issue.Fresh)
	}
}

// mailboxd names the account of the session it knows, and refuses any other.
type mailboxd struct{ known string }

func (m mailboxd) Call(_ context.Context, token, name string, _, out any) error {
	if token != m.known || name != "GetInfo" {
		return mail.ErrSession
	}
	return json.Unmarshal([]byte(`{"id":"`+accountID+`","name":"`+accountName+`"}`), out)
}

// grants is the gateway's store: the door and the grants, removed and renewed when asked.
type grants struct {
	mu       sync.Mutex
	door     grant.Door
	list     []*grant.Grant
	revoked  []string
	renewErr error           // Renew fails with it
	earlier  map[string]bool // grants made before their account's current activation
	// stopAfterOne: a deactivation revokes the first grant of the account, then stops.
	stopAfterOne bool
}

// DoorFor is the door, with the activation of that account alone, which lists every grant of the
// account but the earlier ones, as the gateway lists those it makes.
func (s *grants) DoorFor(account string) (grant.Door, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.door
	d.Active = nil
	for _, a := range s.door.Active {
		if a.ID != account {
			continue
		}
		a.Grants = nil
		for _, g := range s.list {
			if g.Account == a.ID && !s.earlier[g.ID] {
				a.Grants = append(a.Grants, g.ID)
			}
		}
		d.Active = append(d.Active, a)
	}
	return d, nil
}

func (s *grants) List() ([]*grant.Grant, []error, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.list), nil, nil
}

func (s *grants) RevokeOf(id, account string) (*grant.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.list, func(g *grant.Grant) bool { return g.ID == id })
	switch {
	case i < 0:
		return nil, grant.ErrNotFound
	case s.list[i].Account != account:
		return nil, grant.ErrOtherAccount
	}
	g := s.list[i]
	s.list = slices.Delete(s.list, i, i+1)
	s.revoked = append(s.revoked, id)
	return g, nil
}

func (s *grants) Renew(id, account string, life grant.Lifetime) (*grant.Grant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.list, func(g *grant.Grant) bool { return g.ID == id })
	switch {
	case s.renewErr != nil:
		return nil, s.renewErr
	case i < 0:
		return nil, grant.ErrNotFound
	case s.list[i].Account != account:
		return nil, grant.ErrOtherAccount
	}
	g := *s.list[i]
	g.Expires = contractNow.Add(life.Span)
	s.list[i] = &g
	return &g, nil
}

// Activate activates an account the door admits, as the store does: an account active already keeps
// its activation, at the address it has now.
func (s *grants) Activate(id, address string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.door.Admits(id, address) {
		return grant.ErrDoorClosed
	}
	account := grant.Account{ID: id, Address: address}
	if i := slices.IndexFunc(s.door.Active, func(a grant.Activation) bool { return a.ID == id }); i >= 0 {
		s.door.Active[i].Account = account // its address alone changes, after a rename
	} else {
		s.door.Active = append(s.door.Active, grant.Activation{Account: account})
	}
	return nil
}

// Deactivate deactivates an account and revokes its grants, as the store does.
func (s *grants) Deactivate(id string, why grant.Revocation) (grant.Closure, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := grant.Closure{Why: why}
	if s.stopAfterOne {
		if i := slices.IndexFunc(s.list, func(g *grant.Grant) bool { return g.Account == id }); i >= 0 {
			c.Revoked = append(c.Revoked, s.list[i])
			s.revoked = append(s.revoked, s.list[i].ID)
			s.list = slices.Delete(s.list, i, i+1)
		}
		return c, errors.New("grants: EROFS")
	}
	s.door.Active = slices.DeleteFunc(s.door.Active, func(a grant.Activation) bool {
		if a.ID == id {
			c.Deactivated = append(c.Deactivated, a.Account)
		}
		return a.ID == id
	})
	s.list = slices.DeleteFunc(s.list, func(g *grant.Grant) bool {
		if g.Account == id {
			c.Revoked = append(c.Revoked, g)
			s.revoked = append(s.revoked, g.ID)
		}
		return g.Account == id
	})
	return c, nil
}

// expires is the end of the grant id.
func (s *grants) expires(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.IndexFunc(s.list, func(g *grant.Grant) bool { return g.ID == id }); i >= 0 {
		return s.list[i].Expires
	}
	return time.Time{}
}

type noIssuer struct{}

func (noIssuer) UsesSecret() bool { return false }

func (noIssuer) Free(string, string, string) error { return errors.New("not in this test") }
func (noIssuer) Account(context.Context, string) (string, string, error) {
	return "", "", errors.New("not in this test")
}
func (noIssuer) Issue(context.Context, string, *issue.Request, func(grant.Token, *grant.Grant) error) (*grant.Grant, error) {
	return nil, errors.New("not in this test")
}

type noLogin struct{}

func (noLogin) Login(context.Context, string, string, mail.Device) (string, error) {
	return "", errors.New("not in this test")
}

func (noLogin) LoginCode(context.Context, string, string, string, bool) (string, mail.Device, error) {
	return "", mail.Device{}, errors.New("not in this test")
}
func (noLogin) Logout(context.Context, string) error { return nil }

type auditLog struct {
	mu     sync.Mutex
	events []audit.Event
}

func (a *auditLog) Record(e audit.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
	return nil
}

// all are the lines written.
func (a *auditLog) all() []audit.Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.events)
}

// details are the details of the revocations written, by grant.
func (a *auditLog) details() map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]string{}
	for _, e := range a.events {
		if e.Action == audit.ActionRevoke && e.Grant != nil {
			out[e.Grant.ID] = e.Detail
		}
	}
	return out
}

// serveGateway runs the gateway's handler on front.sock, in a short directory.
func serveGateway(t *testing.T, store *grants, log *auditLog, known string) string {
	t.Helper()
	return serveGatewayWith(t, store, log, known, noIssuer{}, noLogin{})
}

// serveGatewayWith is serveGateway, its creations made by is and login.
func serveGatewayWith(t *testing.T, store *grants, log *auditLog, known string, is frontapi.Issuer, login frontapi.Login) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "gw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "front.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	h := frontapi.Handler(frontapi.API{Mail: mailboxd{known: known}, Store: store, Forget: func(string) {}, Issuer: is,
		Login: login, IDs: contractIDs(t), Audit: log, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return contractNow }})
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return socket
}

// contractIDs is the key that seals the tools' identifiers, the same in every test.
func contractIDs(t *testing.T) *opaque.Sealer {
	t.Helper()
	ids, err := opaque.New([]byte(strings.Repeat("k", opaque.KeySize)))
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// A link of the tools, under the webmail's own prefix, opens through the gateway to the message it
// names, for the account that read it; another account's, under the same key, does not open.
func TestGatewayLink(t *testing.T) {
	socket := serveGateway(t, &grants{}, &auditLog{}, web.GatewaySession)
	c := web.NewContractServer(t, socket, contractNow, nil)
	ids := contractIDs(t)
	page := map[string]string{"Sec-Fetch-Dest": "document"}
	res, _ := c.GetWith(t, tools.LinkPrefix+ids.Seal(opaque.Message, accountID, "31"), page)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/d/2/m/3/msg/31" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if res, body := c.Get(t, res.Header.Get("Location")); res.StatusCode != http.StatusOK || !strings.Contains(body, "Formation sécurité au travail") {
		t.Errorf("the message: %d", res.StatusCode)
	}
	for name, link := range map[string]string{
		"another account": ids.Seal(opaque.Message, "4d1a7c2e-0000-4000-8000-000000000002", "31"),
		"a conversation":  "msg_" + strings.TrimPrefix(ids.Seal(opaque.Thread, accountID, "31"), "thr_"),
	} {
		if res, body := c.GetWith(t, tools.LinkPrefix+link, page); res.StatusCode != http.StatusNotFound || !strings.Contains(body, "Ce lien n’ouvre aucun message") {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
	}
	// The longest identifier the gateway takes is the longest the webmail sends.
	longest := ids.Seal(opaque.Message, accountID, strings.Repeat("9", opaque.MaxCoreID))
	if len(longest) != web.GatewayBounds["MaxLink"] || web.GatewayBounds["MaxLink"] != frontapi.MaxLink {
		t.Errorf("%d, the webmail's %d, the gateway's %d", len(longest), web.GatewayBounds["MaxLink"], frontapi.MaxLink)
	}
}

func contractGrant(id, name string, expires time.Time) *grant.Grant {
	g := &grant.Grant{ID: id, Expires: expires}
	g.Account, g.Address, g.Name, g.Created = accountID, accountName, name, contractNow.AddDate(0, -1, 0)
	return g
}

func grantID(n byte) string { return strings.Repeat(string('0'+n), 32) }

// The webmail lists what the gateway answers, removes at the visit what can no longer serve with
// the reason the gateway accepts, and removes on demand.
func TestGatewayContract(t *testing.T) {
	month := contractNow.AddDate(0, 1, 0)
	used := contractNow.Add(-2 * time.Hour)
	live := contractGrant(grantID(1), "Claude", month)
	live.LastUsed, live.LastFrom = used, "192.0.2.7"
	expired := contractGrant(grantID(2), "Ancien", time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC))
	dead := contractGrant(grantID(3), "Refusé", month)
	dead.Dead = grant.DeadOtherAccount
	gone := contractGrant(grantID(4), "Perdu", month)
	other := contractGrant(grantID(5), "Voisin", month)
	other.Account = "4d1a7c2e-0000-4000-8000-000000000002"
	earlier := contractGrant(grantID(6), "Avant", month)
	store := &grants{door: openDoor(), list: []*grant.Grant{live, expired, dead, gone, other, earlier},
		earlier: map[string]bool{earlier.ID: true}}
	log := &auditLog{}
	socket := serveGateway(t, store, log, web.GatewaySession)
	old := contractNow.AddDate(0, -1, 0)
	c := web.NewContractServer(t, socket, contractNow, []mail.AppPassword{
		{Name: grant.AppPasswordPrefix + "Claude", Created: old}, {Name: grant.AppPasswordPrefix + "Ancien", Created: old},
		{Name: grant.AppPasswordPrefix + "Refusé", Created: old}, {Name: grant.AppPasswordPrefix + "Seul", Created: old},
		{Name: grant.AppPasswordPrefix + "Avant", Created: old},
	})

	res, body := c.Get(t, "/ng/reglages/securite")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	for _, want := range []string{
		`name="id" value="` + grantID(1) + `"`, "Claude", "Créé le 04/10/2026", "Peut lire votre boîte jusqu’au 04/12/2026",
		"utilisé le 04/11/2026 à 10:00 depuis 192.0.2.7",
		"Échu le 30/10/2026",
		"Arrêté : son mot de passe d’application ouvrait un autre compte que le vôtre",
		"Perdu", "Ne peut plus servir : son mot de passe d’application a été retiré du compte",
		"Arrêté : il ne fait pas partie de l’activation en cours du MCP sur votre compte",
		`hx-trigger="load"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "Voisin") || strings.Contains(body, "Votre administrateur a fermé") {
		t.Error("another account's grant, or the door read closed")
	}

	_, body = c.Post(t, "/ng/reglages/securite/applications-connectees/visite", url.Values{}, true)
	if got, want := store.revoked, []string{grantID(2), grantID(3), grantID(4), grantID(6)}; !slices.Equal(got, want) {
		t.Errorf("removed %q, want %q", got, want)
	}
	details := log.details()
	for id, reason := range map[string]string{grantID(2): "expired", grantID(3): "dead", grantID(4): "application password gone",
		grantID(6): "dead"} {
		if !strings.Contains(details[id], "reason given: "+reason+";") {
			t.Errorf("%s: %q", id, details[id])
		}
	}
	if got, want := c.RevokedApps(), []string{grant.AppPasswordPrefix + "Ancien", grant.AppPasswordPrefix + "Refusé", grant.AppPasswordPrefix + "Avant",
		grant.AppPasswordPrefix + "Seul"}; !slices.Equal(got, want) {
		t.Errorf("application passwords %q, want %q", got, want)
	}
	if !strings.Contains(body, "Retiré à cette visite") || strings.Contains(body, `hx-trigger="load"`) {
		t.Error(body)
	}

	res, _ = c.Post(t, "/ng/reglages/securite/applications-connectees/retirer", url.Values{"id": {grantID(1)}}, false)
	if res.Header.Get("Location") != "/ng/reglages/securite?ok=application-retiree" {
		t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if !strings.Contains(log.details()[grantID(1)], "reason given: requested;") {
		t.Error(log.details()[grantID(1)])
	}
	if got := c.RevokedApps(); len(got) != 5 || got[4] != grant.AppPasswordPrefix+"Claude" {
		t.Errorf("%q", got)
	}
	res, _ = c.Post(t, "/ng/reglages/securite/applications-connectees/retirer", url.Values{"id": {grantID(5)}}, false)
	if res.Header.Get("Location") != "/ng/reglages/securite?ok=application-deja-retiree" || len(store.list) != 1 {
		t.Errorf("another account's: %q", res.Header.Get("Location"))
	}
}

// The switch of the card activates the account at the gateway; the deactivation revokes its grants,
// and the webmail removes from the account the application passwords the gateway names, stopped half
// way too: its refusal names them, under the field the webmail reads.
func TestGatewayActivation(t *testing.T) {
	door := openDoor()
	door.Active = nil
	month := contractNow.AddDate(0, 1, 0)
	store := &grants{door: door}
	log := &auditLog{}
	socket := serveGateway(t, store, log, web.GatewaySession)
	c := web.NewContractServer(t, socket, contractNow, nil)
	if _, body := c.Get(t, "/ng/reglages/securite"); !strings.Contains(body, "Activer l’accès MCP") {
		t.Fatal("no switch")
	}
	res, _ := c.Post(t, "/ng/reglages/securite/applications-connectees/activer", url.Values{}, false)
	if res.Header.Get("Location") != "/ng/reglages/securite?ok=mcp-active" || len(store.door.Active) != 1 || store.door.Active[0].ID != accountID {
		t.Fatalf("%q %+v", res.Header.Get("Location"), store.door.Active)
	}
	if _, body := c.Get(t, "/ng/reglages/securite"); !strings.Contains(body, "Connecter une application") || !strings.Contains(body, "Désactiver l’accès MCP") {
		t.Fatal("activated: no creation, or no deactivation")
	}
	store.list = []*grant.Grant{contractGrant(grantID(1), "Claude", month), contractGrant(grantID(2), "Autre", month)}
	res, _ = c.Post(t, "/ng/reglages/securite/applications-connectees/desactiver", url.Values{}, false)
	if res.Header.Get("Location") != "/ng/reglages/securite?ok=mcp-desactive" || len(store.list) != 0 || len(store.door.Active) != 0 {
		t.Fatalf("%q %d %+v", res.Header.Get("Location"), len(store.list), store.door.Active)
	}
	if got := c.RevokedApps(); !slices.Equal(sorted(got), []string{grant.AppPasswordPrefix + "Autre", grant.AppPasswordPrefix + "Claude"}) {
		t.Fatalf("removed %q", got)
	}

	if err := store.Activate(accountID, accountName); err != nil {
		t.Fatal(err)
	}
	store.list = []*grant.Grant{contractGrant(grantID(3), "Trois", month), contractGrant(grantID(4), "Quatre", month)}
	store.stopAfterOne = true
	res, body := c.Post(t, "/ng/reglages/securite/applications-connectees/desactiver", url.Values{}, false)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "jusqu’au bout") {
		t.Fatalf("stopped: %d", res.StatusCode)
	}
	if got := c.RevokedApps(); len(got) != 3 || got[2] != grant.AppPasswordPrefix+"Trois" || len(store.list) != 1 {
		t.Fatalf("stopped: removed %q, left %d", got, len(store.list))
	}
	var doors int
	for _, e := range log.all() {
		if e.Action == audit.ActionDoor {
			doors++
		}
	}
	if doors != 4 { // the activation's intention and result, and two deactivations
		t.Errorf("%d lines of the door", doors)
	}
}

func sorted(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return s
}

// Every reason the webmail may give is one the gateway takes.
func TestGatewayReasons(t *testing.T) {
	store := &grants{door: openDoor()}
	socket := serveGateway(t, store, &auditLog{}, web.GatewaySession)
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	for _, reason := range append(slices.Clone(web.GatewayReasons), "unknown") {
		body := `{"session":"` + web.GatewaySession + `","client":"192.0.2.1","id":"` + grantID(9) + `","reason":"` + reason + `"}`
		res, err := client.Post("http://gateway"+frontapi.PathRevoke, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if want := map[bool]int{true: http.StatusBadRequest, false: http.StatusOK}[reason == "unknown"]; res.StatusCode != want {
			t.Errorf("%s: %d", reason, res.StatusCode)
		}
	}
}

// A session mailboxd no longer accepts sends the webmail to its login.
func TestGatewaySessionRefused(t *testing.T) {
	socket := serveGateway(t, &grants{}, &auditLog{}, "another session")
	c := web.NewContractServer(t, socket, contractNow, nil)
	res, _ := c.Get(t, "/ng/reglages/securite")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/ng/connexion") {
		t.Errorf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
}

// login makes the second step: the provisional token "provisoire" and the code "123456" of the
// account open the session "née".
type login struct {
	mu    sync.Mutex
	err   error
	trust []bool   // what each second step asked
	out   []string // the sessions ended
}

// seen is what the second steps asked, and the sessions ended once the gateway has ended n of
// them. The gateway answers first, then ends the session: seen waits for it, five seconds at most.
func (l *login) seen(n int) ([]bool, []string) {
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		l.mu.Lock()
		trust, out := slices.Clone(l.trust), slices.Clone(l.out)
		l.mu.Unlock()
		if len(out) >= n || time.Now().After(deadline) {
			return trust, out
		}
	}
}

func (l *login) LoginCode(_ context.Context, account, provisional, code string, trust bool) (string, mail.Device, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.trust = append(l.trust, trust)
	switch {
	case l.err != nil:
		return "", mail.Device{}, l.err
	case account != accountName || provisional != "provisoire" || code != "123456":
		return "", mail.Device{}, mail.ErrCredentials
	}
	return "née", mail.Device{}, nil
}

func (l *login) Login(context.Context, string, string, mail.Device) (string, error) {
	return "", errors.New("not in this test")
}

func (i *issuer) UsesSecret() bool { return false }

func (l *login) Logout(_ context.Context, session string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.out = append(l.out, session)
	return nil
}

// issuer writes the grant asked with the session "née", and hands its token.
type issuer struct {
	mu    sync.Mutex
	free  error // Free fails with it
	fail  error // Issue fails with it
	other bool  // the session of the second step is another account's
	asked *issue.Request
	token string // the token handed
}

func (i *issuer) Free(address, account, _ string) error {
	if address != accountName || account != accountID {
		return errors.New("not the session's account")
	}
	return i.free
}

func (i *issuer) Account(_ context.Context, session string) (string, string, error) {
	switch {
	case session != "née":
		return "", "", mail.ErrSession
	case i.other:
		return "4d1a7c2e-0000-4000-8000-000000000002", "d@exemple.fr", nil
	}
	return accountID, accountName, nil
}

func (i *issuer) Issue(_ context.Context, session string, r *issue.Request, deliver func(grant.Token, *grant.Grant) error) (*grant.Grant, error) {
	i.mu.Lock()
	i.asked = r
	i.mu.Unlock()
	switch {
	case session != "née":
		return nil, errors.New("not the session of the code")
	case i.fail != nil:
		return nil, i.fail
	}
	tok := grant.NewToken()
	g := contractGrant(tok.ID, r.Terms.Name, contractNow.Add(r.Lifetime))
	i.mu.Lock()
	i.token = tok.Reveal()
	i.mu.Unlock()
	return g, deliver(tok, g)
}

// handed is the request the issuer received, and the token it handed.
func (i *issuer) handed() (*issue.Request, string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.asked, i.token
}

// connectForm is what the user asks: two folders, a label, the last year, thirty days, a network.
func connectForm() url.Values {
	return url.Values{"nom": {"Assistant"}, "chercher": {"1"}, "lire": {"1"}, "perimetre": {"dossiers"},
		"dossier": {"/Inbox", "/Archives"}, "etiquette": {"Planning"}, "periode": {"fenetre"}, "fenetre": {"365"},
		"jours": {"30"}, "reseau": {"192.0.2.0/24"}}
}

// The webmail connects an application through the gateway's handler: the form, from the page of
// the code too, makes the request the gateway asks for; the code makes the second step without the
// trusted device; the token handed is the one shown, once; the session of the second step ends.
func TestGatewayCreate(t *testing.T) {
	store := &grants{door: openDoor()}
	log, is, lg := &auditLog{}, &issuer{}, &login{}
	socket := serveGatewayWith(t, store, log, web.GatewaySession, is, lg)
	c := web.NewContractServer(t, socket, contractNow, nil)
	res, body := c.Connect(t, connectForm(), "second facteur", "123 456")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d", res.StatusCode)
	}
	r, token := is.handed()
	if token == "" || !strings.Contains(body, "<code>"+token+"</code>") || !strings.Contains(body, "Il vaut jusqu’au 04/12/2026.") {
		t.Error("token not shown")
	}
	if trust, out := lg.seen(1); !slices.Equal(trust, []bool{false}) || !slices.Equal(out, []string{"née"}) {
		t.Errorf("trust %v, ended %q", trust, out)
	}
	if r == nil {
		t.Fatal("nothing asked")
	}
	terms := r.Terms
	if terms.Account != accountID || terms.Address != accountName || terms.Name != "Assistant" ||
		!slices.Equal(terms.Scopes, []tools.Scope{tools.ScopeSearch, tools.ScopeRead}) || terms.AllowedFrom != "192.0.2.0/24" ||
		terms.Perimeter.Window != 365*24*time.Hour || !terms.Perimeter.Since.IsZero() {
		t.Errorf("%+v", terms)
	}
	if !reflect.DeepEqual(r.Folders, []string{"Inbox", "Archives"}) || r.Exclude != nil || r.Label != "Planning" || r.Lifetime != 30*24*time.Hour {
		t.Errorf("%+v", r)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if i := slices.IndexFunc(log.events, func(e audit.Event) bool {
		return e.Action == audit.ActionGrant && e.Result == audit.ResultOK
	}); i < 0 {
		t.Error("no grant in the audit log")
	}
}

// Each refusal of the gateway's is said on the page, and no token is shown.
func TestGatewayCreateRefusals(t *testing.T) {
	failed := errors.New("mailboxd: failed")
	for _, c := range []struct {
		name string
		set  func(*issuer, *login)
		want string
	}{
		{"door closed", func(i *issuer, _ *login) { i.free = grant.ErrDoorClosed }, web.ConnectMessage(frontapi.CodeDoorClosed)},
		{"name taken", func(i *issuer, _ *login) { i.free = grant.ErrNameTaken }, web.ConnectMessage(frontapi.CodeNameTaken)},
		{"busy", func(i *issuer, _ *login) { i.free = issue.ErrBusy }, web.ConnectMessage(frontapi.CodeBusy)},
		{"folder not found", func(i *issuer, _ *login) { i.fail = issue.ErrFolderNotFound }, web.ConnectMessage(frontapi.CodeFolderNotFound)},
		{"folder outside", func(i *issuer, _ *login) { i.fail = issue.ErrFolderOutside }, web.ConnectMessage(frontapi.CodeFolderOutside)},
		{"perimeter empty", func(i *issuer, _ *login) { i.fail = issue.ErrPerimeterEmpty }, web.ConnectMessage(frontapi.CodePerimeterEmpty)},
		{"label not found", func(i *issuer, _ *login) { i.fail = issue.ErrLabelNotFound }, web.ConnectMessage(frontapi.CodeLabelNotFound)},
		{"label unsearchable", func(i *issuer, _ *login) { i.fail = core.ErrLabelNotSearchable }, web.ConnectMessage(frontapi.CodeLabelUnsearchable)},
		{"too many", func(i *issuer, _ *login) { i.fail = mail.ErrTooManyAppPasswords }, web.ConnectMessage(frontapi.CodeTooManyAppPasswords)},
		{"invalid", func(i *issuer, _ *login) { i.fail = grant.ErrInvalid }, web.ConnectMessage(frontapi.CodeInvalid)},
		{"another account", func(i *issuer, _ *login) { i.other = true }, web.ConnectMessage(frontapi.CodeInvalid)},
		{"code refused", func(_ *issuer, l *login) { l.err = mail.ErrCredentials }, web.ConnectMessage(frontapi.CodeCodeRefused)},
		{"provisional expired", func(_ *issuer, l *login) { l.err = mail.ErrSession }, web.ConnectMessage(frontapi.CodeProvisionalExpired)},
		{"password expired", func(_ *issuer, l *login) { l.err = mail.ErrPasswordExpired }, web.ConnectMessage(frontapi.CodePasswordExpired)},
		{"second step failed", func(_ *issuer, l *login) { l.err = failed }, web.ConnectPartial("Assistant")},
		{"write failed", func(i *issuer, _ *login) { i.fail = failed }, web.ConnectPartial("Assistant")},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := &grants{door: openDoor()}
			is, lg := &issuer{}, &login{}
			c.set(is, lg)
			socket := serveGatewayWith(t, store, &auditLog{}, web.GatewaySession, is, lg)
			_, body := web.NewContractServer(t, socket, contractNow, nil).Connect(t, connectForm(), "second facteur", "123456")
			if c.want == "" || !strings.Contains(body, c.want) {
				t.Errorf("missing %q", c.want)
			}
			if _, token := is.handed(); token != "" || strings.Contains(body, grant.Prefix) {
				t.Error("a token")
			}
		})
	}
}

// The bounds the webmail checks are the gateway's: the lifetimes and the window, and a name, a code
// and a request at the bound and just past it.
func TestGatewayCreateBounds(t *testing.T) {
	b := web.GatewayBounds
	if time.Duration(b["Days"])*24*time.Hour != grant.DefaultLifetime || time.Duration(b["MaxDays"])*24*time.Hour != grant.MaxLifetime ||
		b["MaxWindow"] != issue.MaxWindowDays {
		t.Errorf("%v", b)
	}
	socket := serveGateway(t, &grants{}, &auditLog{}, "another session")
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	// Read through, a request reaches mailboxd, which refuses the session; refused, it is invalid.
	ask := func(name, code string, size int) int {
		q := map[string]any{"session": web.GatewaySession, "client": "192.0.2.1", "early": "provisoire", "code": code,
			"name": name, "scopes": []string{"mail.read"}, "days": 30}
		body, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		if pad := size - len(body); pad > 0 {
			body = append(body, strings.Repeat(" ", pad)...)
		}
		res, err := client.Post("http://gateway"+frontapi.PathCreate, "application/json", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for _, c := range []struct {
		name, code string
		size, want int
	}{
		{strings.Repeat("é", b["MaxName"]), "123456", 0, http.StatusUnauthorized},
		{strings.Repeat("é", b["MaxName"]+1), "123456", 0, http.StatusBadRequest},
		{"Assistant", strings.Repeat("1", b["MaxCode"]), 0, http.StatusUnauthorized},
		{"Assistant", strings.Repeat("1", b["MaxCode"]+1), 0, http.StatusBadRequest},
		{"Assistant", "123456", b["MaxAsked"], http.StatusUnauthorized},
		{"Assistant", "123456", b["MaxAsked"] + 1, http.StatusBadRequest},
	} {
		if got := ask(c.name, c.code, c.size); got != c.want {
			t.Errorf("%d runes, code %d, %d bytes: %d", len([]rune(c.name)), len(c.code), c.size, got)
		}
	}
}

// The webmail renews a grant through the gateway's handler: the code makes the second step without
// the trusted device, the gateway moves the end to the days asked and nothing else, the session of
// the second step ends, and the audit log writes the renewal.
func TestGatewayRenew(t *testing.T) {
	live := contractGrant(grantID(1), "Claude", contractNow.AddDate(0, 1, 0))
	store := &grants{door: openDoor(), list: []*grant.Grant{live}}
	log, lg := &auditLog{}, &login{}
	socket := serveGatewayWith(t, store, log, web.GatewaySession, &issuer{}, lg)
	old := contractNow.AddDate(0, -1, 0)
	c := web.NewContractServer(t, socket, contractNow, []mail.AppPassword{{Name: grant.AppPasswordPrefix + "Claude", Created: old}})
	res, _ := c.Renew(t, grantID(1), "60", "second facteur", "123 456")
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/reglages/securite?ok=application-renouvelee" {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if got, want := store.expires(grantID(1)), contractNow.AddDate(0, 0, 60); !got.Equal(want) {
		t.Errorf("end %v, want %v", got, want)
	}
	if trust, out := lg.seen(1); !slices.Equal(trust, []bool{false}) || !slices.Equal(out, []string{"née"}) {
		t.Errorf("trust %v, ended %q", trust, out)
	}
	log.mu.Lock()
	i := slices.IndexFunc(log.events, func(e audit.Event) bool {
		return e.Action == audit.ActionRenew && e.Result == audit.ResultOK && e.Grant != nil && e.Grant.ID == grantID(1)
	})
	log.mu.Unlock()
	if i < 0 {
		t.Error("no renewal in the audit log")
	}
	if _, body := c.Get(t, "/ng/reglages/securite"); !strings.Contains(body, "Peut lire votre boîte jusqu’au 03/01/2027") {
		t.Error("new end not shown")
	}
}

// Each refusal of the gateway's renewal is said on the page, and the end does not move.
func TestGatewayRenewRefusals(t *testing.T) {
	failed := errors.New("mailboxd: failed")
	for _, c := range []struct {
		name string
		set  func(*grants, *issuer, *login)
		want string
	}{
		{"code refused", func(_ *grants, _ *issuer, l *login) { l.err = mail.ErrCredentials }, web.RenewMessage(frontapi.CodeCodeRefused)},
		{"provisional expired", func(_ *grants, _ *issuer, l *login) { l.err = mail.ErrSession }, web.RenewMessage(frontapi.CodeProvisionalExpired)},
		{"password expired", func(_ *grants, _ *issuer, l *login) { l.err = mail.ErrPasswordExpired }, web.RenewMessage(frontapi.CodePasswordExpired)},
		{"second step failed", func(_ *grants, _ *issuer, l *login) { l.err = failed }, web.RenewMessage(frontapi.CodeUnavailable)},
		{"another account", func(_ *grants, i *issuer, _ *login) { i.other = true }, web.RenewMessage(frontapi.CodeInvalid)},
		{"gone meanwhile", func(g *grants, _ *issuer, _ *login) { g.renewErr = grant.ErrNotFound }, web.RenewMessage(frontapi.CodeGrantNotFound)},
		{"dead meanwhile", func(g *grants, _ *issuer, _ *login) { g.renewErr = grant.ErrNotLive }, web.RenewMessage(frontapi.CodeNotLive)},
		{"door closed meanwhile", func(g *grants, _ *issuer, _ *login) { g.renewErr = grant.ErrDoorClosed }, web.RenewMessage(frontapi.CodeDoorClosed)},
		{"write failed", func(g *grants, _ *issuer, _ *login) { g.renewErr = failed }, web.RenewMessage(frontapi.CodeUnavailable)},
	} {
		t.Run(c.name, func(t *testing.T) {
			end := contractNow.AddDate(0, 1, 0)
			store := &grants{door: openDoor(), list: []*grant.Grant{contractGrant(grantID(1), "Claude", end)}}
			is, lg := &issuer{}, &login{}
			c.set(store, is, lg)
			socket := serveGatewayWith(t, store, &auditLog{}, web.GatewaySession, is, lg)
			srv := web.NewContractServer(t, socket, contractNow, []mail.AppPassword{{Name: grant.AppPasswordPrefix + "Claude", Created: contractNow.AddDate(0, -1, 0)}})
			res, body := srv.Renew(t, grantID(1), "60", "second facteur", "123456")
			if res.StatusCode == http.StatusSeeOther || c.want == "" || !strings.Contains(body, c.want) {
				t.Errorf("%d, missing %q", res.StatusCode, c.want)
			}
			if got := store.expires(grantID(1)); !got.Equal(end) {
				t.Errorf("end moved: %v", got)
			}
		})
	}
}

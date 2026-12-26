// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// asked is one request the fake mailboxd received.
type asked struct {
	Path, Host, SNI, Token, Agent, Name string
	Body                                map[string]any
}

// mailboxd is a fake administration port. answer gives the HTTP status and body for each request,
// by its name (GetInfo, CheckRight) and its body.
type mailboxd struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []asked
}

func newMailboxd(t *testing.T, answer func(name string, body map[string]any) (int, string)) *mailboxd {
	t.Helper()
	m := &mailboxd{}
	m.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env struct {
			Header struct {
				Context struct {
					AuthToken struct {
						Content string `json:"_content"`
					} `json:"authToken"`
					UserAgent struct{ Name string } `json:"userAgent"`
				} `json:"context"`
			}
			Body map[string]map[string]any
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &env); err != nil || len(env.Body) != 1 {
			t.Errorf("requête illisible : %s", raw)
			return
		}
		var name string
		var body map[string]any
		for k, v := range env.Body {
			name, body = strings.TrimSuffix(k, "Request"), v
		}
		m.mu.Lock()
		m.seen = append(m.seen, asked{Path: r.URL.Path, Host: r.Host, SNI: r.TLS.ServerName,
			Token: env.Header.Context.AuthToken.Content, Agent: env.Header.Context.UserAgent.Name, Name: name, Body: body})
		m.mu.Unlock()
		code, out := answer(name, body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

// rights: a client of m, the server named example.com as in httptest's certificate. Its dial lands
// on m, and only for 127.0.0.1:7071.
func (m *mailboxd) rights(t *testing.T) *Rights {
	pool := x509.NewCertPool()
	pool.AddCert(m.srv.Certificate())
	return &Rights{Server: "example.com", Roots: pool, Dial: func(ctx context.Context, ap netip.AddrPort) (net.Conn, error) {
		if ap != netip.MustParseAddrPort("127.0.0.1:7071") {
			t.Errorf("%s joint", ap)
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", m.srv.Listener.Addr().String())
	}}
}

func (m *mailboxd) asked() []asked {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]asked(nil), m.seen...)
}

const (
	adminID   = "6d2c3f6e-8a0b-4b7e-9c55-2f0a1e7b9d10"
	infoOK    = `{"Body":{"GetInfoResponse":{"id":"` + adminID + `","name":"Admin@Example.org","used":0}}}`
	allowTrue = `{"Body":{"CheckRightResponse":{"allow":true}}}`
)

func fault(code string) string {
	return `{"Body":{"Fault":{"Code":{"Value":"soap:Sender"},"Reason":{"Text":"refus"},"Detail":{"Error":{"Code":"` +
		code + `","_jsns":"urn:zimbra"}}}}}`
}

// granting answers GetInfo with info, and CheckRight with allow for each right.
func granting(info string, allow map[string]string) func(string, map[string]any) (int, string) {
	return func(name string, body map[string]any) (int, string) {
		if name == "GetInfo" {
			return 200, info
		}
		right, _ := body["right"].(map[string]any)["_content"].(string)
		if a, ok := allow[right]; ok {
			return 200, a
		}
		return 200, allowTrue
	}
}

// The name sent in SNI is the one Host carries: with a certificate of several names Jetty compares
// them, and answers 400 to a Host that is the address.
func TestRightsGranted(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	admin, err := m.rights(t).Check(context.Background(), "jeton-essai", ActRights...)
	if err != nil || admin != (Admin{Name: "admin@example.org", ID: adminID}) {
		t.Fatalf("%+v %v", admin, err)
	}
	seen := m.asked()
	if len(seen) != 3 {
		t.Fatalf("%d requêtes : %+v", len(seen), seen)
	}
	for _, s := range seen {
		if s.Token != "jeton-essai" || s.Agent != "fluid-ng-admin-acme" || s.SNI != "example.com" ||
			s.Host != "example.com:7071" || s.Path != "/service/admin/soap/"+s.Name+"Request" {
			t.Errorf("%+v", s)
		}
	}
	if seen[0].Name != "GetInfo" || !reflect.DeepEqual(seen[0].Body, map[string]any{"_jsns": "urn:zimbraAccount", "sections": "mbox"}) {
		t.Errorf("GetInfo : %+v", seen[0])
	}
	for i, right := range ActRights {
		want := map[string]any{"_jsns": "urn:zimbraAdmin",
			"target":  map[string]any{"type": "server", "by": "name", "_content": "example.com"},
			"grantee": map[string]any{"type": "usr", "by": "id", "_content": adminID},
			"right":   map[string]any{"_content": right}}
		if s := seen[1+i]; s.Name != "CheckRight" || !reflect.DeepEqual(s.Body, want) {
			t.Errorf("CheckRight %s : %+v", right, s)
		}
	}
}

func TestRightsRefused(t *testing.T) {
	cases := []struct {
		allow map[string]string
		right string // "" : granted
		calls int
		fault bool // Zimbra refuses to weigh the right
	}{
		{map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`}, RightInstall, 3, false},
		{map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{"allow":false}}}`}, RightCSR, 2, false},
		{map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{"allow":"1"}}}`}, "", 3, false},
		{map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{"allow":"true"}}}`}, "", 3, false},
		{map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{"allow":"0"}}}`}, RightCSR, 2, false},
		{map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{"allow":"oui"}}}`}, RightCSR, 2, false},
		{map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{}}}`}, RightCSR, 2, false},
		{map[string]string{RightCSR: `{"Body":{"CheckRightResponse":{"allow":1}}}`}, RightCSR, 2, false},
		// A token that is not an administrator's: Zimbra refuses to weigh the right.
		{map[string]string{RightCSR: fault("service.PERM_DENIED")}, RightCSR, 2, true},
	}
	for i, c := range cases {
		m := newMailboxd(t, granting(infoOK, c.allow))
		admin, err := m.rights(t).Check(context.Background(), "jeton-essai", ActRights...)
		var r *Refused
		switch {
		case c.right == "" && err != nil, c.right != "" && (!errors.As(err, &r) || r.Right != c.right):
			t.Errorf("%d : %v, voulu %q", i, err, c.right)
		case c.right != "" && !c.fault && (r.Fault != "" || err.Error() != "the right "+c.right+" is missing on the server example.com"):
			t.Errorf("%d : %q", i, err)
		case c.fault && (r.Fault != "service.PERM_DENIED" || err.Error() != "Zimbra refuses to check the right "+c.right+
			" on the server example.com for this token (service.PERM_DENIED): an administrator's is needed"):
			t.Errorf("%d : %q", i, err)
		case admin.ID != adminID:
			t.Errorf("%d : %+v", i, admin)
		}
		if n := len(m.asked()); n != c.calls {
			t.Errorf("%d : %d requêtes, voulu %d", i, n, c.calls)
		}
	}
}

func TestRightsErrors(t *testing.T) {
	long := `{"Body":{"GetInfoResponse":{"id":"` + adminID + `","name":"a@example.org"}}}` + strings.Repeat(" ", maxRightsAnswer)
	cases := []struct {
		name    string
		answer  func(string, map[string]any) (int, string)
		session bool
		has     string
	}{
		{"jeton échu", func(string, map[string]any) (int, string) { return 500, fault("service.AUTH_EXPIRED") }, true, ""},
		{"jeton refusé", func(string, map[string]any) (int, string) { return 500, fault("account.AUTH_FAILED") }, true, ""},
		{"jeton absent au droit", granting(infoOK, map[string]string{RightCSR: fault("service.AUTH_REQUIRED")}), true, ""},
		{"serveur inconnu", granting(infoOK, map[string]string{RightCSR: fault("account.NO_SUCH_SERVER")}), false,
			"Zimbra refuses the request: account.NO_SUCH_SERVER"},
		{"refus à GetInfo", func(string, map[string]any) (int, string) { return 500, fault("service.PERM_DENIED") }, false,
			"service.PERM_DENIED"},
		{"fault without a code", granting(infoOK, map[string]string{RightCSR: `{"Body":{"Fault":{}}}`}), false, "fault without a code"},
		{"sans id", granting(`{"Body":{"GetInfoResponse":{"name":"a@example.org"}}}`, nil), false, "neither the administrator's name nor id"},
		{"sans nom", granting(`{"Body":{"GetInfoResponse":{"id":"`+adminID+`"}}}`, nil), false, "neither the administrator's name nor id"},
		{"id en objet", granting(`{"Body":{"GetInfoResponse":{"id":{"_content":"x"},"name":"a"}}}`, nil), false, "unreadable"},
		{"pas du JSON", granting("<html>", nil), false, "unreadable GetInfoResponse (HTTP 200)"},
		{"réponse absente", granting(`{"Body":{"AutreResponse":{}}}`, nil), false, "GetInfoResponse missing"},
		{"trop longue", granting(long, nil), false, "exceeds 1048576 bytes"},
	}
	for _, c := range cases {
		m := newMailboxd(t, c.answer)
		_, err := m.rights(t).Check(context.Background(), "jeton-essai", ActRights...)
		var r *Refused
		switch {
		case err == nil || errors.As(err, &r):
			t.Errorf("%s : %v", c.name, err)
		case errors.Is(err, ErrSession) != c.session:
			t.Errorf("%s : session %v : %v", c.name, !c.session, err)
		case !strings.Contains(err.Error(), c.has):
			t.Errorf("%s : %q, voulu %q", c.name, err, c.has)
		}
	}
}

func TestRightsBeforeAsking(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ctx := context.Background()
	r := m.rights(t)
	if _, err := r.Check(ctx, "", ActRights...); !errors.Is(err, ErrSession) {
		t.Errorf("sans jeton : %v", err)
	}
	const before = "nothing to check, or neither server nor authorities"
	if _, err := r.Check(ctx, "jeton-essai"); err == nil || !strings.Contains(err.Error(), before) {
		t.Errorf("sans droit à vérifier : %v", err)
	}
	for _, bad := range []*Rights{{Roots: r.Roots}, {Server: "example.com"}} {
		bad.Dial = r.Dial
		if _, err := bad.Check(ctx, "jeton-essai", ActRights...); err == nil || !strings.Contains(err.Error(), before) {
			t.Errorf("%+v : %v", bad, err)
		}
	}
	if n := len(m.asked()); n != 0 {
		t.Errorf("%d requêtes", n)
	}
}

func TestRightsTLS(t *testing.T) {
	m := newMailboxd(t, granting(infoOK, nil))
	ctx := context.Background()
	// An authority that did not sign mailboxd's certificate.
	r := m.rights(t)
	r.Roots = x509.NewCertPool()
	if _, err := r.Check(ctx, "jeton-essai", ActRights...); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("autorité inconnue : %v", err)
	}
	// A certificate that does not carry the server's name, though it carries 127.0.0.1.
	r = m.rights(t)
	r.Server = "autre.example.org"
	if _, err := r.Check(ctx, "jeton-essai", ActRights...); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("autre nom : %v", err)
	}
	if n := len(m.asked()); n != 0 {
		t.Errorf("%d requêtes", n)
	}
}

func TestRightsDestinations(t *testing.T) {
	ctx := context.Background()
	r := &Rights{Server: "example.com", Dial: func(_ context.Context, ap netip.AddrPort) (net.Conn, error) {
		t.Errorf("%s joint", ap)
		return nil, errors.New("joint")
	}}
	for _, a := range []string{"10.0.0.1:7071", "127.0.0.1:7072", "127.0.0.2:7071", "[::1]:7071", "0.0.0.0:7071"} {
		if _, err := r.dial(ctx, netip.MustParseAddrPort(a)); !errors.Is(err, ErrDestination) {
			t.Errorf("%s : %v", a, err)
		}
	}
	r.Port = 7072
	if _, err := r.dial(ctx, netip.MustParseAddrPort("127.0.0.1:7071")); !errors.Is(err, ErrDestination) {
		t.Errorf("port 7072 : %v", err)
	}
	if !r.allowed(netip.MustParseAddrPort("[::ffff:127.0.0.1]:7072")) || !r.allowed(netip.MustParseAddrPort("127.0.0.1:7072")) {
		t.Errorf("127.0.0.1:7072 refusé")
	}
	// The transport dials by address, never by name.
	tr := r.client().Transport.(*http.Transport)
	if _, err := tr.DialContext(ctx, "tcp", "localhost:7072"); !errors.Is(err, ErrDestination) {
		t.Errorf("localhost : %v", err)
	}
	if tr.Proxy != nil {
		t.Errorf("un mandataire")
	}
}

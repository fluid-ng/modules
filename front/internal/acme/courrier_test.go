// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/fluid-ng/modules/front/internal/mailcheck"
	"github.com/fluid-ng/modules/front/internal/maildns"
)

func rrRaw(name string, qt dnsmessage.Type, body dnsmessage.ResourceBody) dnsmessage.Resource {
	h := rrName(name)
	h.Type = qt
	return dnsmessage.Resource{Header: h, Body: body}
}

// The records other than addresses, in both views: TXT in several strings, MX, PTR, through an alias too.
func TestRecords(t *testing.T) {
	mx := rrRaw("example.org", dnsmessage.TypeMX, &dnsmessage.MXResource{Pref: 10, MX: dnsmessage.MustNewName("mail.example.org.")})
	ptr := rrRaw("10.example.org", dnsmessage.TypePTR, &dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("mail.example.org.")})
	txt := rrRaw("cle.example.org", dnsmessage.TypeTXT, &dnsmessage.TXTResource{TXT: []string{"v=DKIM1; ", "p=QUJD"}})
	records := []dnsmessage.Resource{mx, ptr, txt, rrCNAME("s1.example.org", "cle.example.org"), rrA("example.org", "198.51.100.9")}
	server := &fakeServer{records: records}
	internal := &DNS{Servers: []netip.AddrPort{ns1}, Exchange: (&fakeNet{servers: map[netip.AddrPort]*fakeServer{ns1: server}}).exchange}
	auth := &authNet{servers: map[netip.AddrPort]*authServer{testRoots[1]: {zone: "", records: records}}}
	public := &Iterative{Roots: testRoots, Exchange: auth.exchange, IsPublic: docPublic}
	for what, l := range map[string]maildns.Lookup{"interne": internal, "publique": public} {
		ctx := context.Background()
		got, err := l.Records(ctx, "S1.example.org.", dnsmessage.TypeTXT)
		if err != nil || len(got) != 1 || strings.Join(got[0].(*dnsmessage.TXTResource).TXT, "") != "v=DKIM1; p=QUJD" {
			t.Errorf("%s, TXT par un alias : %v %v", what, got, err)
		}
		if got, err := l.Records(ctx, "example.org", dnsmessage.TypeMX); err != nil || len(got) != 1 {
			t.Errorf("%s, MX : %v %v", what, got, err)
		}
		if got, err := l.Records(ctx, "10.example.org", dnsmessage.TypePTR); err != nil || len(got) != 1 {
			t.Errorf("%s, PTR : %v %v", what, got, err)
		}
		if got, err := l.Records(ctx, "example.org", dnsmessage.TypeTXT); err != nil || len(got) != 0 {
			t.Errorf("%s, un nom sans TXT : %v %v", what, got, err)
		}
		if _, err := l.Records(ctx, "absent.example.org", dnsmessage.TypeTXT); lookupError(t, what, "absent.example.org", err) != "absent" {
			t.Errorf("%s, nom absent : %v", what, err)
		}
	}
}

// slowDNS counts what runs at once.
type slowDNS struct{ now, most atomic.Int32 }

func (s *slowDNS) Records(ctx context.Context, name string, qt dnsmessage.Type) ([]dnsmessage.ResourceBody, error) {
	if strings.HasPrefix(name, "_dmarc.") {
		n := s.now.Add(1)
		defer s.now.Add(-1)
		for m := s.most.Load(); n > m && !s.most.CompareAndSwap(m, n); m = s.most.Load() {
		}
		time.Sleep(30 * time.Millisecond)
	}
	return nil, nil
}

func TestMailChecks(t *testing.T) {
	ta := newTestAgent(t, newMailboxd(t, granting(infoOK, nil)))
	dns := &slowDNS{}
	ta.Mail = func() *maildns.Checker {
		return &maildns.Checker{Server: "mail.example.org", Public: dns, IsPublic: docPublic}
	}
	// An action under way does not hold a reading.
	ta.act.Lock()
	defer ta.act.Unlock()
	const body = `{"domain":"example.org","selector":"","record":""}`
	w := ta.do("POST", "/mail-checks", "jeton-essai", body)
	var r mailcheck.Report
	if err := json.Unmarshal(w.Body.Bytes(), &r); w.Code != http.StatusOK || err != nil || r.DKIM.Code != mailcheck.CodeNoKey || r.DMARC.Code != mailcheck.CodeAbsent {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for _, bad := range []string{`{"domain":"a b"}`, `{"domain":"a.org)(cn=*"}`, `{"domain":"example.org","selector":"a.b","record":"x"}`,
		`{"domain":"example.org","selector":"s1"}`, `{"domain":"example.org","record":"x"}`, `{"nom":"example.org"}`, ``} {
		if w := ta.do("POST", "/mail-checks", "jeton-essai", bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s : %d", bad, w.Code)
		}
	}
	if w := ta.do("POST", "/mail-checks", "", body); w.Code != http.StatusUnauthorized {
		t.Errorf("sans jeton : %d", w.Code)
	}
	done := make(chan int)
	for range 6 {
		go func() { done <- ta.do("POST", "/mail-checks", "jeton-essai", body).Code }()
	}
	for range 6 {
		if c := <-done; c != http.StatusOK {
			t.Errorf("en même temps : %d", c)
		}
	}
	if m := dns.most.Load(); m > maxMailChecks {
		t.Errorf("%d vérifications en même temps", m)
	}
	if len(ta.lines(t)) != 0 {
		t.Error("une lecture écrit au journal")
	}
}

func TestMakeDKIM(t *testing.T) {
	answer := `{"ok":true,"dkim":{"selector":"fluid-0123456789abcdef","record":"( \"v=DKIM1; p=QUJD\" )","created":true}}`
	make := func(t *testing.T, allow map[string]string) (*testAgent, *fakeSocket) {
		ta := newTestAgent(t, newMailboxd(t, granting(infoOK, allow)))
		dir := shortDir(t)
		s := listenGestures(t, dir, "actions.sock", func(string) string { return answer })
		ta.Gestures = &Gestures{Dir: dir}
		return ta, s
	}
	const body = `{"domain":"example.org"}`
	ta, s := make(t, nil)
	w := ta.do("POST", "/dkim", "jeton-essai", body)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"selector":"fluid-0123456789abcdef"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := <-s.got; got != `{"gesture":"dkim","domain":"example.org"}` {
		t.Errorf("geste envoyé : %s", got)
	}
	l := ta.lines(t)
	if len(l) != 2 || l[0].Step != StepAsked || l[1].Result != ResultOK || l[1].Names[0] != "example.org" || !strings.Contains(l[1].Detail, "fluid-0123456789abcdef") {
		t.Errorf("journal : %+v", l)
	}
	// A right missing, a name that is not one, another action: nothing leaves.
	ta, s = make(t, map[string]string{RightInstall: `{"Body":{"CheckRightResponse":{"allow":false}}}`})
	if w := ta.do("POST", "/dkim", "jeton-essai", body); w.Code != http.StatusForbidden {
		t.Errorf("sans le droit : %d", w.Code)
	}
	if s.accepts.Load() != 0 {
		t.Error("un geste est parti sans le droit")
	}
	ta, s = make(t, nil)
	if w := ta.do("POST", "/dkim", "jeton-essai", `{"domain":"a.org;id"}`); w.Code != http.StatusBadRequest {
		t.Errorf("nom : %d", w.Code)
	}
	ta.act.Lock()
	if w := ta.do("POST", "/dkim", "jeton-essai", body); w.Code != http.StatusConflict {
		t.Errorf("occupé : %d", w.Code)
	}
	ta.act.Unlock()
	if s.accepts.Load() != 0 {
		t.Error("un geste est parti")
	}
	answer = `{"ok":false,"error":"The key was not made."}`
	if w := ta.do("POST", "/dkim", "jeton-essai", body); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "not made") {
		t.Errorf("échec du geste : %d %s", w.Code, w.Body)
	}
	if l := ta.lines(t); l[len(l)-1].Result != ResultError || l[len(l)-1].Code != ReasonGestures {
		t.Errorf("journal d'un échec : %+v", l[len(l)-1])
	}
}

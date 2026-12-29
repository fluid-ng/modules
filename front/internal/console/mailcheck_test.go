// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/admin/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mailcheck"
)

const (
	testSelector = "fluid-0123456789abcdef"
	testRecord   = testSelector + "._domainkey\tIN\tTXT\t( \"v=DKIM1; k=rsa; \"\n\t  \"p=QUJD\" )  ; ----- DKIM key"
	domainPath   = "/ngadmin/domaines/exemple.test"
)

func goodReport() mailcheck.Report {
	ok := mailcheck.Check{State: mailcheck.StateOK, Code: mailcheck.CodeOK, Address: "203.0.113.10"}
	return mailcheck.Report{Server: mainServer, DKIM: ok, SPF: []mailcheck.Check{ok}, DMARC: ok, Reverse: []mailcheck.Check{ok}}
}

func withAgent(h *harness, a *stubACME) *stubACME {
	h.server.UseACME(a)
	return a
}

func (h *harness) fragment(path string) (*http.Response, string) {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, h.srv.URL+path, nil)
	req.Header.Set("HX-Request", "true")
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return res, string(b)
}

// The page does not wait for DNS: it leaves without asking the agent anything, with the card to load.
func TestMailCheckLoadsAfterThePage(t *testing.T) {
	h := newHarness(t).inFrench()
	a := withAgent(h, &stubACME{report: goodReport()})
	h.signIn("admin@exemple.test")
	res, body := h.get(domainPath)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `hx-get="`+domainPath+`/mail-check" hx-trigger="load"`) || len(a.mailAsked) != 0 {
		t.Fatalf("%d, %d demandes à l'agent", res.StatusCode, len(a.mailAsked))
	}
	res, body = h.fragment(domainPath + "/mail-check")
	if res.StatusCode != http.StatusOK || strings.Contains(body, "<html") || strings.Count(body, `class="point up"`) != 4 {
		t.Errorf("le bloc : %d %s", res.StatusCode, body)
	}
	// Without JavaScript, the same card in a page.
	if _, body = h.get(domainPath + "/mail-check"); !strings.Contains(body, "<html") || strings.Count(body, `class="point up"`) != 4 {
		t.Error("la page sans JavaScript")
	}
	// Without the agent, nor its socket: no card, and the page is whole.
	a.absent = true
	if _, body = h.get(domainPath); strings.Contains(body, "mail-check") {
		t.Error("un bloc sans agent")
	}
}

func TestMailCheckNeverBlocks(t *testing.T) {
	h := newHarness(t).inFrench()
	a := withAgent(h, &stubACME{})
	h.signIn("admin@exemple.test")
	for _, c := range []struct {
		err  error
		want string
	}{
		{&acmeadmin.Error{Reason: acmeadmin.ReasonUnreachable}, "Le courrier n&#39;est pas touché"},
		{&acmeadmin.Error{Status: 404, Reason: acmeadmin.ReasonAnswer}, "Le courrier n&#39;est pas touché"},
		{context.DeadlineExceeded, "Le courrier n&#39;est pas touché"},
		{&acmeadmin.Error{Status: 403, Reason: acmeadmin.ReasonRight, Right: "getCertificateInfo"}, "l&#39;administrateur du serveur"},
	} {
		a.mailErr = c.err
		if res, body := h.fragment(domainPath + "/mail-check"); res.StatusCode != http.StatusOK || !strings.Contains(body, c.want) {
			t.Errorf("%v : %d %s", c.err, res.StatusCode, body)
		}
	}
	if res, _ := h.get(domainPath); res.StatusCode != http.StatusOK {
		t.Errorf("la page : %d", res.StatusCode)
	}
}

// Every code has its words, in a language that is not English, and a gesture when there is something to do.
func TestMailCheckWords(t *testing.T) {
	l := i18n.Choose("fr")
	codes := []string{mailcheck.CodeOK, mailcheck.CodeParent, mailcheck.CodeNoKey, mailcheck.CodeAbsent, mailcheck.CodeSeveral, mailcheck.CodeUnreadable,
		mailcheck.CodeRevoked, mailcheck.CodeOther, mailcheck.CodeNotCovered, mailcheck.CodeOpen, mailcheck.CodeTooMany, mailcheck.CodeMacro,
		mailcheck.CodeSilent, mailcheck.CodeNoAddress, "un-code-d-un-agent-plus-recent"}
	of := map[string][]string{
		"DKIM":    {"ok", "no-key", "absent", "several", "unreadable", "revoked", "other"},
		"SPF":     {"ok", "absent", "several", "unreadable", "not-covered", "open", "too-many", "macro", "no-address"},
		"DMARC":   {"ok", "parent", "absent", "several", "unreadable"},
		"inverse": {"ok", "absent", "other", "no-address"},
	}
	const silent = "Le DNS n'a pas répondu. Vérifiez de nouveau dans un moment."
	key := mailcheck.Record{Name: testSelector + "._domainkey.exemple.test", Value: "v=DKIM1; p=QUJD"}
	for _, code := range codes {
		state := mailcheck.StateTodo
		switch code {
		case mailcheck.CodeOK, mailcheck.CodeParent:
			state = mailcheck.StateOK
		case mailcheck.CodeSilent, mailcheck.CodeMacro, mailcheck.CodeNoAddress:
			state = mailcheck.StateUnknown
		}
		c := mailcheck.Check{State: state, Code: code, Address: "203.0.113.10", At: "test"}
		k := key
		if code == mailcheck.CodeNoKey {
			k = mailcheck.Record{}
		}
		rows := mailCheckRows(l, "exemple.test", mailcheck.Report{Server: mainServer, DKIM: c, SPF: []mailcheck.Check{c}, DMARC: c, Reverse: []mailcheck.Check{c}},
			k, false, "", true, true)
		for i, what := range []string{"DKIM", "SPF", "DMARC", "inverse"} {
			known := false
			for _, x := range of[what] {
				known = known || x == code
			}
			if (rows[i].Says == silent) == known || rows[i].Says == "" {
				t.Errorf("%s %s : %q", what, code, rows[i].Says)
			}
			if known && state == mailcheck.StateTodo && rows[i].Do == "" {
				t.Errorf("%s %s : rien à faire ?", what, code)
			}
			if state != mailcheck.StateTodo && rows[i].Do != "" {
				t.Errorf("%s %s : à faire sans raison : %q", what, code, rows[i].Do)
			}
			if rows[i].Point.Text == "" {
				t.Errorf("%s %s : un point sans texte", what, code)
			}
		}
	}
	// A relay: what the address of this server is worth says nothing, good or bad.
	for _, code := range []string{mailcheck.CodeOK, mailcheck.CodeNotCovered} {
		rep := goodReport()
		rep.SPF[0].Code, rep.Reverse[0].Code = code, mailcheck.CodeOther
		rows := mailCheckRows(l, "exemple.test", rep, key, false, "relais.exemple.test:25", true, true)
		if rows[1].Point.State != pointUnknown || rows[3].Point.State != pointUnknown || !strings.Contains(rows[1].Says, "relais.exemple.test:25") {
			t.Errorf("relais, %s : %+v %+v", code, rows[1], rows[3])
		}
	}
	// The service that signs is not enabled: the key alone does nothing.
	if rows := mailCheckRows(l, "exemple.test", goodReport(), key, false, "", false, true); rows[0].Point.State != pointDown || !strings.Contains(rows[0].Says, "opendkim") {
		t.Errorf("sans opendkim : %+v", rows[0])
	}
}

func TestMakeDKIM(t *testing.T) {
	h := newHarness(t).inFrench()
	report := goodReport()
	report.DKIM = mailcheck.Check{State: mailcheck.StateTodo, Code: mailcheck.CodeNoKey}
	a := withAgent(h, &stubACME{report: report, command: strings.Repeat("a", 18), dkim: acmeadmin.DKIMKey{Selector: testSelector, Record: testRecord, Created: true}})
	h.signIn("admin@exemple.test")
	if _, body := h.fragment(domainPath + "/mail-check"); !strings.Contains(body, `action="`+domainPath+`/dkim"`) || !strings.Contains(body, "avant que vous la publiiez") {
		t.Fatalf("pas de bouton, ou rien sur la signature : %s", body)
	}
	if _, body := h.fragment(domainPath + "/mail-check"); !strings.Contains(body, `/dkim" class="champs" hx-disabled-elt="find button"`) ||
		!strings.Contains(body, "Création de la clé…") || !strings.Contains(body, "htmx-indicator") {
		t.Error("le bouton ne répond pas au clic")
	}
	tok := h.csrf(domainPath)
	// Past the sign-in's window, the console asks to confirm, and says that the server signs at once.
	h.later(confirmWindow + time.Minute)
	res, body := h.post(domainPath+"/dkim", url.Values{"csrf": {tok}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Le serveur signe son courrier aussitôt") || len(a.dkimMade) != 0 {
		t.Fatalf("confirmation : %d, %v", res.StatusCode, a.dkimMade)
	}
	res, _ = h.post(domainPath+"/dkim", url.Values{"csrf": {tok}, "confirmer": {"1"}, "motdepasse": {"x-essai"}, "code": {demo.Code}})
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != domainPath+"#mail-check" || len(a.dkimMade) != 1 || a.dkimMade[0] != "exemple.test" {
		t.Fatalf("%d %q %v", res.StatusCode, res.Header.Get("Location"), a.dkimMade)
	}
	// The directory still answers without the key: the page shows the record all the same, and asks the checks with it.
	a.report.DKIM = mailcheck.Check{State: mailcheck.StateTodo, Code: mailcheck.CodeAbsent}
	_, body = h.fragment(domainPath + "/mail-check")
	want := mailcheck.Record{Name: testSelector + "._domainkey.exemple.test", Value: "v=DKIM1; k=rsa; p=QUJD"}
	if !strings.Contains(body, want.Name) || !strings.Contains(body, want.Value) || a.mailAsked[len(a.mailAsked)-1] != want || strings.Contains(body, "/dkim\"") {
		t.Errorf("après la création : %+v %s", a.mailAsked, body)
	}
	// A second click makes nothing.
	if res, _ := h.post(domainPath+"/dkim", url.Values{"csrf": {tok}}); res.StatusCode != http.StatusSeeOther || len(a.dkimMade) != 1 {
		t.Errorf("second clic : %d %v", res.StatusCode, a.dkimMade)
	}
	lines := h.auditOf(acmeadmin.ActionDKIM)
	if len(lines) != 2 || lines[0].Target.Name != "exemple.test" || lines[1].Result != "ok" {
		t.Errorf("audit : %+v", lines)
	}
}

// The rights on the domain are asked at the POST: the server's rights alone make nothing, nor rights that
// could not be read.
func TestMakeDKIMRights(t *testing.T) {
	h := newHarness(t).inFrench()
	report := goodReport()
	report.DKIM = mailcheck.Check{State: mailcheck.StateTodo, Code: mailcheck.CodeNoKey}
	a := withAgent(h, &stubACME{report: report, dkim: acmeadmin.DKIMKey{Selector: testSelector, Record: testRecord, Created: true}})
	h.signIn("domaine@filiale.test")
	const path = "/ngadmin/domaines/filiale.test"
	tok := h.csrf(path)
	for what, rg := range map[string]*admin.Rights{
		"une partie des attributs": {Known: true, Set: map[string]bool{"description": true}},
		"droits illisibles":        {},
	} {
		h.spy.mu.Lock()
		h.spy.rights = rg
		h.spy.mu.Unlock()
		if _, body := h.fragment(path + "/mail-check"); strings.Contains(body, `/dkim"`) || !strings.Contains(body, "administrateur du serveur") {
			t.Errorf("%s : un bouton", what)
		}
		if res, _ := h.post(path+"/dkim", url.Values{"csrf": {tok}}); res.StatusCode != http.StatusForbidden || len(a.dkimMade) != 0 {
			t.Errorf("%s : %d %v", what, res.StatusCode, a.dkimMade)
		}
	}
	h.spy.mu.Lock()
	h.spy.rights = nil
	h.spy.mu.Unlock()
	// Another domain is not theirs.
	if res, _ := h.post(domainPath+"/dkim", url.Values{"csrf": {tok}}); res.StatusCode < 400 || len(a.dkimMade) != 0 {
		t.Errorf("un autre domaine : %d", res.StatusCode)
	}
}

func TestMakeDKIMFailure(t *testing.T) {
	h := newHarness(t).inFrench()
	a := withAgent(h, &stubACME{dkimErr: &acmeadmin.Error{Status: 502, Reason: acmeadmin.ReasonGestures, Message: "It is not known whether the key was made."}})
	h.signIn("admin@exemple.test")
	res, body := h.post(domainPath+"/dkim", url.Values{"csrf": {h.csrf(domainPath)}})
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "regardez-la avant de recommencer") || len(a.dkimMade) != 1 {
		t.Errorf("%d %s", res.StatusCode, body)
	}
	if l := h.auditOf(acmeadmin.ActionDKIM); len(l) != 2 || l[1].Result == "ok" {
		t.Errorf("audit : %+v", l)
	}
}

// What the server does not show is not "no key": the line is not checked, and nothing is made.
func TestMailCheckKeyDenied(t *testing.T) {
	h := newHarness(t).inFrench()
	report := goodReport()
	report.DKIM = mailcheck.Check{State: mailcheck.StateTodo, Code: mailcheck.CodeNoKey}
	a := withAgent(h, &stubACME{report: report})
	h.spy.Directory = deniedKey{h.spy.Directory}
	h.signIn("admin@exemple.test")
	if _, body := h.fragment(domainPath + "/mail-check"); !strings.Contains(body, "ne vous est pas montrée") || !strings.Contains(body, "pas vérifié") ||
		strings.Contains(body, "/dkim\"") || strings.Contains(body, "pas de clé") {
		t.Errorf("clé non montrée : %s", body)
	}
	if res, _ := h.post(domainPath+"/dkim", url.Values{"csrf": {h.csrf(domainPath)}}); res.StatusCode != http.StatusConflict || len(a.dkimMade) != 0 {
		t.Errorf("%d %v", res.StatusCode, a.dkimMade)
	}
}

type deniedKey struct{ admin.Directory }

func (d deniedKey) Domain(ctx context.Context, name string) (*admin.Domain, error) {
	x, err := d.Directory.Domain(ctx, name)
	if err != nil {
		return nil, err
	}
	out := *x
	out.Denied = []string{"DKIMSelector"}
	return &out, nil
}

// The record proposed covers this server, whatever the MX names, and once published it is judged good.
func TestSPFProposed(t *testing.T) {
	two := []mailcheck.Check{{Address: "203.0.113.10"}, {Address: "2001:db8::25"}}
	if got := spfFor(two, ""); got != "v=spf1 mx ip4:203.0.113.10 ip6:2001:db8::25 ~all" {
		t.Error(got)
	}
	if got := spfFor(two, "relais.exemple.test:25"); got != "v=spf1 mx ~all" {
		t.Error(got)
	}
}

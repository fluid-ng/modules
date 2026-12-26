// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// pointAfter is the state of the first point after a mark of the page, and the words beside it.
func pointAfter(t *testing.T, body, mark string) (state, words string) {
	t.Helper()
	_, rest, ok := strings.Cut(body, mark)
	m := regexp.MustCompile(`<span class="point ([a-z]+)" aria-hidden="true"></span>([^<]*)`).FindStringSubmatch(rest)
	if !ok || m == nil {
		t.Fatalf("no point after %q", mark)
	}
	return m[1], m[2]
}

func linkOf(server string) string { return `href="/ngadmin/serveurs/` + server + `"` }

func TestPointOf(t *testing.T) {
	const host = mainServer
	fresh, old := at0.Add(-2*time.Minute), at0.Add(-12*time.Minute)
	enabled, installed := []string{"mailbox", "mta", "proxy"}, []string{"mailbox", "mta", "proxy", "antivirus"}
	join := func(rows ...[]admin.ServiceState) (out []admin.ServiceState) {
		for _, r := range rows {
			out = append(out, r...)
		}
		return out
	}
	for name, c := range map[string]struct {
		rows   []admin.ServiceState
		state  string
		text   string
		detail string
	}{
		"all running":              {readings(host, fresh, true, enabled...), pointUp, "tout tourne", ""},
		"one stopped":              {join(readings(host, fresh, true, "mailbox"), readings(host, fresh, false, "mta")), pointDown, "1 arrêté", "Services arrêtés : Envoi et réception (Postfix)"},
		"two stopped":              {join(readings(host, fresh, false, "proxy", "mta")), pointDown, "2 arrêtés", "Services arrêtés : Envoi et réception (Postfix), Proxy (nginx)"},
		"nothing read":             {nil, pointUnknown, "état inconnu", "Aucun relevé des services de ce serveur."},
		"no date":                  {readings(host, time.Time{}, true, "mailbox"), pointUnknown, "état inconnu", "Aucun relevé des services de ce serveur."},
		"old, running":             {readings(host, old, true, enabled...), pointUnknown, "état inconnu", "Le dernier relevé de ses services date de 12 min."},
		"old, stopped":             {readings(host, old, false, enabled...), pointUnknown, "état inconnu", "Le dernier relevé de ses services date de 12 min."},
		"old line of a disabled":   {join(readings(host, fresh, true, enabled...), readings(host, old, false, "antivirus")), pointUp, "tout tourne", ""},
		"just disabled":            {join(readings(host, fresh, true, enabled...), readings(host, fresh, false, "antivirus")), pointUp, "tout tourne", ""},
		"not in the directory":     {join(readings(host, fresh, true, enabled...), readings(host, fresh, false, "zmconfigd")), pointDown, "1 arrêté", "Services arrêtés : Configuration (zmconfigd)"},
		"old line of an enabled":   {join(readings(host, fresh, true, "mailbox", "mta"), readings(host, old, true, "proxy")), pointUnknown, "état inconnu", "Services dont le relevé est ancien : Proxy (nginx)"},
		"stopped wins over an old": {join(readings(host, fresh, false, "mailbox"), readings(host, old, true, "proxy")), pointDown, "1 arrêté", "Services arrêtés : Boîtes aux lettres (mailboxd)"},
		"a service without a name": {readings(host, fresh, false, "ldap_url"), pointDown, "1 arrêté", "Services arrêtés : ldap_url"},
	} {
		if got := pointOf(french, at0, c.rows, enabled, installed); got != (pointView{c.state, c.text, c.detail}) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// The list and the page of a server: a point with its words, the stopped service named, and no word of the server
// the console goes through.
func TestServerPoints(t *testing.T) {
	h := servicesFor(t, readings(mainServer, at0, true, "mailbox"), readings(mainServer, at0, false, "antivirus"))
	h.server.HostedOn(mainServer)
	const stopped = "Services arrêtés : Antivirus (ClamAV)"
	_, body := h.get("/ngadmin/serveurs")
	if state, words := pointAfter(t, body, linkOf(mainServer)); state != pointDown || words != "1 arrêté" {
		t.Errorf("main: %s, %q", state, words)
	}
	if !strings.Contains(body, `title="`+stopped+`"`) || !strings.Contains(body, `<span class="masque"> (`+stopped+`)</span>`) {
		t.Error("the stopped service is named on hover and for screen readers")
	}
	if state, words := pointAfter(t, body, linkOf(archiveServer)); state != pointUnknown || words != "état inconnu" {
		t.Errorf("archive: %s, %q", state, words)
	}
	_, page := h.get(serverPath(mainServer))
	if state, words := pointAfter(t, page, "<h1>"); state != pointDown || words != "1 arrêté" {
		t.Errorf("page: %s, %q", state, words)
	}
	if !strings.Contains(page, ">"+stopped+"</p>") {
		t.Error("the page names the stopped service in full")
	}
	for _, b := range []string{body, page} {
		if strings.Contains(b, "lui parle") {
			t.Error("the label is gone")
		}
	}
}

// Zimbra names the host of a reading by its service hostname too, whatever the case.
func TestServerPointsHostCase(t *testing.T) {
	h := servicesFor(t, readings(strings.ToUpper(mainServer), at0, true, "mailbox"))
	if state, words := pointAfter(t, func() string { _, b := h.get("/ngadmin/serveurs"); return b }(), linkOf(mainServer)); state != pointUp || words != "tout tourne" {
		t.Errorf("%s, %q", state, words)
	}
}

// A failed reading leaves the pages up, with orange points.
func TestServerPointsReadingFailed(t *testing.T) {
	h := servicesFor(t, live())
	h.spy.servicesErr = errors.New("zimbra : service.FAILURE (zimbraLogHostname is not configured)")
	for path, mark := range map[string]string{"/ngadmin/serveurs": linkOf(mainServer), serverPath(mainServer): "<h1>"} {
		res, body := h.get(path)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d", path, res.StatusCode)
		}
		if state, _ := pointAfter(t, body, mark); state != pointUnknown {
			t.Errorf("%s: %s", path, state)
		}
	}
}

// The help about the server that answers the console: absent with one server, with its name when there are several.
func TestHelpNamesTheServer(t *testing.T) {
	const sessions, certs = "/ngadmin/comptes/camille.bernard@exemple.test/sessions", "/ngadmin/certificats"
	const onlyHere, deploys = "Seules les sessions de " + mainServer, "Cette console ne déploie de certificats que sur " + mainServer
	for _, several := range []bool{true, false} {
		h := newHarness(t)
		h.server.HostedOn(mainServer)
		if !several {
			h.spy.unlisted = []string{archiveServer}
		}
		h.signIn("admin@exemple.test")
		_, s := h.get(sessions)
		_, c := h.get(certs)
		if strings.Contains(s, onlyHere) != several || strings.Contains(c, deploys) != several {
			t.Errorf("several servers %v: sessions %v, certificates %v", several, strings.Contains(s, onlyHere), strings.Contains(c, deploys))
		}
		if !strings.Contains(s, "Une session fermée peut rester listée") {
			t.Error("what holds for one server stays")
		}
		queue := "/ngadmin/files/" + mta + "/deferred"
		h.spy.mu.Lock()
		h.spy.scanning = true
		h.spy.mu.Unlock()
		h.get(queue)
		h.later(queueStuck + time.Minute)
		_, q := h.get(queue)
		_, after, ok := strings.Cut(q, "<code>zmmailboxdctl restart</code>)")
		if want := map[bool]string{true: " sur " + mainServer + ".</div>", false: ".</div>"}[several]; !ok || !strings.HasPrefix(after, want) {
			t.Errorf("several servers %v: queue %.60q", several, after)
		}
		for _, b := range []string{s, c, q} {
			if strings.Contains(b, "la console parle") || strings.Contains(b, "lui parle") {
				t.Errorf("several servers %v: the old wording", several)
			}
		}
	}
}

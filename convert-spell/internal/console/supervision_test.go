// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

func TestServicesPage(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/services")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("services : %d", res.StatusCode)
	}
	for _, want := range []string{"mail.exemple.test", "Antivirus (ClamAV)", ">arrêté<", ">en marche<", "1 arrêté", `aria-current="page">Services`} {
		if !strings.Contains(body, want) {
			t.Errorf("services : %s absent", want)
		}
	}
	// amavis comes before antivirus in the alphabet; the stopped antivirus comes first all the same.
	if i, j := strings.Index(body, ">antivirus</code>"), strings.Index(body, ">amavis</code>"); i < 0 || j < i {
		t.Error("les services arrêtés d'abord")
	}
	if strings.Contains(body, "relevé ancien") {
		t.Error("un relevé d'il y a une minute n'est pas ancien")
	}
	// Twenty minutes later without a new reading: the reading itself has stopped.
	h.later(20 * time.Minute)
	if _, body = h.get("/ngadmin/services"); !strings.Contains(body, "relevé ancien") {
		t.Error("un relevé de plus de 10 minutes doit être signalé")
	}
}

// The server leaves out the servers on which the administrator has no right: no refusal, an empty
// list, said as such.
func TestServicesDelegated(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	res, body := h.get("/ngadmin/services")
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "Aucun service visible") {
		t.Errorf("délégué : %d", res.StatusCode)
	}
	// No reading at all: no date of a reading (a zero time.Time is true for {{with}}).
	if strings.Contains(body, "dernier relevé") {
		t.Error("« dernier relevé » sans relevé")
	}
}

// zimbraLogHostname unset: the server's own words are shown.
func TestServicesServerFailure(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.servicesErr = errors.New("zimbra : service.FAILURE (zimbraLogHostname is not configured)")
	res, body := h.get("/ngadmin/services")
	if res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "pas pu lire l") || !strings.Contains(body, "zimbraLogHostname is not configured") ||
		strings.Contains(body, "Aucun service visible") {
		t.Errorf("panne : %d", res.StatusCode)
	}
}

var at0 = time.Date(2026, 12, 4, 21, 28, 0, 0, time.UTC)

// readings builds what the server answers for a host: the given services, all up or all down, read
// at the given time.
func readings(host string, at time.Time, up bool, services ...string) []admin.ServiceState {
	var out []admin.ServiceState
	for _, s := range services {
		out = append(out, admin.ServiceState{Server: host, Service: s, Up: up, At: at})
	}
	return out
}

// servicesFor signs in a global administrator and gives the page these readings.
func servicesFor(t *testing.T, rows ...[]admin.ServiceState) *harness {
	t.Helper()
	h := newHarnessAt(t, at0)
	h.signIn("admin@exemple.test")
	for _, r := range rows {
		h.spy.services = append(h.spy.services, r...)
	}
	return h
}

func servicesBody(t *testing.T, h *harness) string {
	t.Helper()
	res, body := h.get("/ngadmin/services")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("services : %d", res.StatusCode)
	}
	return body
}

func live() []admin.ServiceState {
	return readings("mail.exemple.test", at0.Add(-2*time.Minute), true, "amavis", "ldap", "mailbox", "mta", "proxy")
}

// A host that no server of the directory bears the name of, read 47 minutes ago, with sixteen
// lines stopped, one of them without a label (ldap_url): it is shown apart and nothing of it
// counts as stopped.
func TestServicesHostOutsideDirectory(t *testing.T) {
	h := servicesFor(t, live(), readings("localhost", at0.Add(-47*time.Minute), false, "amavis", "antispam", "antivirus", "ldap",
		"ldap_url", "logger", "mailbox", "memcached", "mta", "opendkim", "proxy", "snmp", "spell", "stats", "zmconfigd", "service"))
	body := servicesBody(t, h)
	if strings.Contains(body, "16 arrêtés") {
		t.Error("l'hôte hors de l'annuaire ne compte pas dans « arrêtés »")
	}
	for _, want := range []string{"tout tourne", "hôte absent de l&#39;annuaire", "1 hôte à part", "ldap_url", "relevé interrompu depuis 47 min"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	// In the banner it is not an interruption of the directory's own readings: the warning is on the host
	// that is set apart only.
	if n := strings.Count(body, "relevé interrompu depuis 47 min"); n != 1 {
		t.Errorf("l'avertissement d'un hôte à part reste sur lui, pas dans le bandeau : %d", n)
	}
	if i, j := strings.Index(body, "mail.exemple.test"), strings.Index(body, "localhost"); i < 0 || j < i {
		t.Error("l'hôte à part vient après les hôtes de l'annuaire")
	}
}

// Even read a minute ago and stopped, a host outside the directory counts in nothing: the banner
// keeps saying that everything runs.
func TestServicesRecentHostOutsideDirectoryCountsNothing(t *testing.T) {
	h := servicesFor(t, live(), readings("localhost", at0.Add(-time.Minute), false, "mta", "ldap"))
	body := servicesBody(t, h)
	if !strings.Contains(body, "tout tourne") {
		t.Error("un hôte hors de l'annuaire ne change pas le bandeau")
	}
	if strings.Contains(body, "2 arrêtés") || strings.Contains(body, "1 arrêté") {
		t.Error("rien n'est compté")
	}
}

// The date of the last reading is the one of a host of the directory, not of the host set apart.
func TestServicesLastReadingIsOfADirectoryHost(t *testing.T) {
	seen := at0.Add(-5 * time.Minute)
	h := servicesFor(t, readings("mail.exemple.test", seen, true, "mta"), readings("localhost", at0.Add(-time.Minute), true, "mta"))
	body := servicesBody(t, h)
	want := "dernier relevé le " + seen.Local().Format("02/01/2006 15:04")
	if !strings.Contains(body, want) {
		t.Errorf("%q absent", want)
	}
}

// A host of the directory whose reading stopped: "we do not know", not "stopped". It is warned
// of, on the host and in the banner, without being counted.
func TestServicesInterruptedReading(t *testing.T) {
	old := at0.Add(-20 * time.Minute)
	h := servicesFor(t, readings("mail.exemple.test", old, true, "ldap", "mailbox", "mta"), readings("mail.exemple.test", old, false, "antivirus"))
	body := servicesBody(t, h)
	if strings.Contains(body, "1 arrêté") || strings.Contains(body, "tout tourne") {
		t.Error("un relevé ancien ne dit ni « arrêté » ni « tout tourne »")
	}
	if n := strings.Count(body, "relevé interrompu depuis 20 min"); n != 2 {
		t.Errorf("l'avertissement doit paraître dans le bandeau et sur l'hôte : %d", n)
	}
	if strings.Contains(body, "absent de l&#39;annuaire") {
		t.Error("l'hôte est dans l'annuaire")
	}
}

// A stopped service read a minute ago is still a failure, and is counted.
func TestServicesFreshStoppedStillCounts(t *testing.T) {
	h := servicesFor(t, readings("mail.exemple.test", at0.Add(-time.Minute), true, "ldap", "mailbox"),
		readings("mail.exemple.test", at0.Add(-time.Minute), false, "mta"))
	body := servicesBody(t, h)
	if !strings.Contains(body, "1 arrêté") || strings.Contains(body, "relevé interrompu") {
		t.Error("un arrêté récent est une panne")
	}
}

// Without the right to list the servers the page cannot tell which hosts the directory has: only
// the age of a reading filters. The demo answers a lookup by name whatever the rights, as the server
// does for a name nobody bears: the page must not ask.
func TestServicesWithoutListServerRight(t *testing.T) {
	h := newHarnessAt(t, at0)
	h.spy.reach = &admin.Reach{Known: true, ServiceStatus: true}
	h.signIn("domaine@filiale.test")
	h.spy.services = append(readings("localhost", at0.Add(-time.Minute), false, "mta"), readings("autre.exemple.test", at0.Add(-30*time.Minute), false, "ldap")...)
	body := servicesBody(t, h)
	if !strings.Contains(body, "1 arrêté") {
		t.Error("sans le droit, l'hôte récent reste compté")
	}
	if strings.Contains(body, "absent de l&#39;annuaire") {
		t.Error("sans le droit, rien n'est dit de l'annuaire")
	}
	if !strings.Contains(body, "relevé interrompu depuis 30 min") {
		t.Error("l'ancienneté filtre encore")
	}
}

// The list of servers can fail or leave servers out (listServer is checked server by server); the
// page then asks for each host by its name: a server that exists stays counted, a name nobody
// bears is set apart.
func TestServicesDirectoryAskedByName(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(*spy)
	}{
		{"liste en erreur", func(s *spy) { s.serversErr = errors.New("zimbra : service.FAILURE") }},
		{"liste vide", func(s *spy) { s.unlisted = []string{"mail.exemple.test", "archive.exemple.test"} }},
		{"serveur non listé", func(s *spy) { s.unlisted = []string{"archive.exemple.test"} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := servicesFor(t, readings("archive.exemple.test", at0.Add(-time.Minute), false, "mta"),
				readings("localhost", at0.Add(-time.Minute), false, "mta", "ldap"))
			c.setup(h.spy)
			body := servicesBody(t, h)
			if !strings.Contains(body, "1 arrêté") || strings.Contains(body, "3 arrêtés") {
				t.Error("le serveur qui existe garde son arrêt récent, et lui seul")
			}
			if n := strings.Count(body, "hôte absent de l&#39;annuaire"); n != 1 {
				t.Errorf("seul le nom inconnu est mis à part : %d", n)
			}
		})
	}
}

// An answer to the lookup by name that is not "no such server" says nothing of the directory: the
// host stays and only the age of its reading filters.
func TestServicesLookupFails(t *testing.T) {
	h := servicesFor(t, readings("localhost", at0.Add(-time.Minute), false, "mta"))
	h.spy.serverErr = errors.New("zimbra : service.FAILURE")
	body := servicesBody(t, h)
	if !strings.Contains(body, "1 arrêté") || strings.Contains(body, "absent de l&#39;annuaire") {
		t.Error("une autre réponse laisse l'hôte où il est")
	}
}

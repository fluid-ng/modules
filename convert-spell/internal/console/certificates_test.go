// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"html"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the zones of TestCertificateDaysEveryZone, on a machine without them

	"github.com/fluid-ng/modules/front/internal/admin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

func TestCertificatesPage(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	res, body := h.get("/ngadmin/certificats")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("certificats : %d", res.StatusCode)
	}
	for _, want := range []string{"<h2>archive.exemple.test</h2>", "<h2>mail.exemple.test</h2>", "4 expirent d&#39;ici 20 jours",
		`<span class="etiquette locked">expire dans 12 jours</span>`, `<span class="etiquette locked">expire dans 3 jours</span>`,
		`<span class="etiquette actif">valable 300 jours</span>`, "mail.exemple.test, webmail.exemple.test, autodiscover.exemple.test",
		"Let&#39;s Encrypt", "l&#39;API de Zimbra ne la rend pas"} {
		if !strings.Contains(body, want) {
			t.Errorf("certificats : %q absent", want)
		}
	}
	if strings.Index(body, "archive.exemple.test</h2>") > strings.Index(body, "mail.exemple.test</h2>") {
		t.Error("serveurs dans l'ordre")
	}
}

// The states of a certificate, from expired to valid; 20 days and less is soon.
func TestCertificateStates(t *testing.T) {
	for _, c := range []struct {
		days         int
		badge, words string
	}{
		{-1, "closed", "expiré"}, {0, "locked", "expire aujourd'hui"}, {1, "locked", "expire demain"},
		{20, "locked", "expire dans 20 jours"}, {21, "actif", "valable 21 jours"},
	} {
		r := certRow{Days: c.days}
		if r.Badge() != c.badge || r.WordsIn(i18n.Choose("fr")) != c.words {
			t.Errorf("%d jours : %s, %s", c.days, r.Badge(), r.WordsIn(i18n.Choose("fr")))
		}
	}
	// Calendar days, in the console's zone: tonight is today, the day after tomorrow two days.
	now := time.Date(2026, 11, 8, 10, 0, 0, 0, time.Local)
	for _, c := range []struct {
		expiry time.Time
		days   int
	}{
		{now.Add(-time.Hour), -1}, {time.Date(2026, 11, 8, 23, 0, 0, 0, time.Local), 0},
		{time.Date(2026, 11, 9, 1, 0, 0, 0, time.Local), 1}, {time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local), 2},
	} {
		if got := daysLeft(now, c.expiry); got != c.days {
			t.Errorf("%s : %d jours, attendu %d", c.expiry, got, c.days)
		}
	}
	// Expired an hour ago: less than a day, still expired.
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	h.spy.mu.Lock()
	h.spy.certs = []admin.Certificate{{Server: "archive.exemple.test", Service: "mailboxd", Expiry: time.Now().Add(-time.Hour)}}
	h.spy.mu.Unlock()
	if _, body := h.get("/ngadmin/certificats"); !strings.Contains(body, "2 expirés") ||
		strings.Count(body, `<span class="etiquette closed">expiré</span>`) != 2 {
		t.Error("expiré depuis une heure")
	}
}

// A delegated administrator lists no server (listServer): said so, without a refusal.
// imapd's certificate is not read by GetCertRequest. zmcertmgr deploys one for imapd on every
// server, imapd enabled or not (zmcertmgr: deploycrt and viewdeployedcrt go over its fixed list,
// imapd included): every card says so, and the card of a server that runs imapd says it is the
// certificate of its IMAP. The sessions page says imapd's sessions are not listed.
func TestCertificatesSayImapd(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	cards := func(body string) map[string]string {
		out := map[string]string{}
		for _, name := range []string{"archive.exemple.test", "mail.exemple.test"} {
			i := strings.Index(body, "<h2>"+name+"</h2>")
			if i < 0 {
				t.Fatalf("pas de carte pour %s", name)
			}
			j := strings.Index(body[i+4:], "<h2>")
			if j < 0 {
				j = len(body) - i - 4
			}
			out[name] = body[i : i+4+j]
		}
		return out
	}
	_, body := h.get("/ngadmin/certificats")
	for name, card := range cards(body) {
		if !strings.Contains(card, "viewdeployedcrt imapd") {
			t.Errorf("%s : imapd non dit sans imapd activé", name)
		}
		if strings.Contains(card, "Ce serveur fait tourner imapd") {
			t.Errorf("%s : imapd dit activé sans l'être", name)
		}
	}
	h.spy.mu.Lock()
	h.spy.imapd = "mail.exemple.test"
	h.spy.mu.Unlock()
	_, body = h.get("/ngadmin/certificats")
	if strings.Count(body, "viewdeployedcrt imapd") != 2 {
		t.Errorf("imapd : %d mention(s) pour deux serveurs", strings.Count(body, "viewdeployedcrt imapd"))
	}
	c := cards(body)
	if !strings.Contains(c["mail.exemple.test"], "Ce serveur fait tourner imapd") {
		t.Error("mail : imapd activé non dit")
	}
	if strings.Contains(c["archive.exemple.test"], "Ce serveur fait tourner imapd") {
		t.Error("archive : imapd dit activé sans l'être")
	}
	if _, body := h.get("/ngadmin/comptes/camille.bernard@exemple.test/sessions"); !strings.Contains(body, "celles d&#39;imapd") {
		t.Error("sessions : imapd non dit")
	}
}

func TestCertificatesDelegated(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	if res, body := h.get("/ngadmin/certificats"); res.StatusCode != http.StatusOK || !strings.Contains(body, "Aucun serveur visible") {
		t.Errorf("délégué : %d", res.StatusCode)
	}
}

// childZone names the zone that a child process of TestCertificateDaysEveryZone checks.
const childZone = "CONSOLE_ESSAI_FUSEAU"

// dayZones: a summer time in the north and in the south, a change of half an hour, a zone off the hour without any
// change, none at all, and both ends of the date line.
var dayZones = []string{"UTC", "Europe/Paris", "America/New_York", "Australia/Sydney", "Australia/Lord_Howe",
	"Asia/Kathmandu", "Pacific/Kiritimati", "Pacific/Pago_Pago"}

// The days of a certificate read the same at any hour, in any zone the console runs in: the demo's 12, 3 and 300
// days on the page, and a chain checked for 90 days. The page counts calendar days in the zone it shows dates in,
// so each count matches the date shown beside it. time.Local is read once per process, from TZ, and setting it in
// place would race: each zone runs in this test binary again.
func TestCertificateDaysEveryZone(t *testing.T) {
	if zone := os.Getenv(childZone); zone != "" {
		certificateDaysIn(t, zone)
		return
	}
	for _, zone := range dayZones {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCertificateDaysEveryZone$", "-test.count=1")
		cmd.Env = append(os.Environ(), "TZ="+zone, childZone+"="+zone)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("TZ=%s : %v\n%s", zone, err, out)
		}
	}
}

// shownCert is a certificate as the page shows it: the date of its expiry, then its state in words.
var shownCert = regexp.MustCompile(
	`<td>(\d\d/\d\d/\d{4}) \d\d:\d\d<br><span class="etiquette [a-z]+">([^<]*)</span></td>`)

func certificateDaysIn(t *testing.T, zone string) {
	if time.Local.String() != zone {
		t.Fatalf("TZ=%s sans effet : le fuseau est %s", zone, time.Local)
	}
	date := func(s string) time.Time {
		d, err := time.Parse("02/01/2006", s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	want := []string{"expire dans 12 jours", "expire dans 12 jours", "expire dans 12 jours", "expire dans 3 jours",
		"valable 300 jours"}
	slices.Sort(want)
	p := newPKI(t)
	// Half an hour before and after midnight, on days whose 3, 12, 90 or 300 days cross a change of the clock, in one
	// hemisphere or the other, and on days whose do not.
	for _, day := range []string{"2026-06-30", "2026-09-25", "2026-10-20", "2026-11-30", "2027-01-15", "2027-03-20",
		"2027-03-30"} {
		d, err := time.Parse("2006-01-02", day)
		if err != nil {
			t.Fatal(err)
		}
		for _, hour := range []int{0, 23} {
			now := time.Date(d.Year(), d.Month(), d.Day(), hour, 30, 0, 0, time.Local)
			h := newHarnessAt(t, now)
			h.signIn("admin@exemple.test")
			_, body := h.get("/ngadmin/certificats")
			today := date(now.Format("02/01/2006"))
			var got []string
			for _, m := range shownCert.FindAllStringSubmatch(body, -1) {
				got = append(got, m[2])
				days := int(date(m[1]).Sub(today).Hours() / 24)
				if w := html.EscapeString(certRow{Days: days}.WordsIn(i18n.Choose("fr"))); m[2] != w {
					t.Errorf("%s, %s : « %s » à côté du %s, à %d jours", zone, now, m[2], m[1], days)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("%s, %s : %q", zone, now, got)
			}
			leaf := p.goodAt(t, now)
			chk, err := checkChain(p.root.pem()+"\n"+leaf.pem()+p.inter.pem(), p.csrPEM, "mail.essai.test", now)
			if err != nil || chk.Days != 90 {
				t.Errorf("%s, %s : chaîne de 90 jours, %v, %v", zone, now, chk, err)
			}
		}
	}
}

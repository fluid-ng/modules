// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"os"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestMisleading(t *testing.T) {
	cases := []struct {
		name, text, href, want string // want: the site shown in the alert, empty when there is none
	}{
		// The same site, under another name or not.
		{"même adresse", "www.exemple.fr", "https://www.exemple.fr/lettre", ""},
		{"sous-domaine", "exemple.fr", "https://news.exemple.fr/c/1", ""},
		{"schéma et casse", "HTTP://WWW.Exemple.FR/compte", "https://exemple.fr/compte", ""},
		{"nom international", "www.exämple.fr", "https://www.xn--exmple-cua.fr/", ""},
		{"domaine de second niveau", "www.exemple.co.uk", "https://shop.exemple.co.uk/", ""},
		// Another site.
		{"autre site", "https://www.exemple.fr/compte", "https://exemple-securite.net/connexion", "exemple-securite.net"},
		{"nom en préfixe", "www.banque.fr", "https://www.banque.fr.verification-compte.net/", "verification-compte.net"},
		{"adresse IP", "www.exemple.fr", "http://203.0.113.5/login", "203.0.113.5"},
		{"ponctuation autour", "(www.exemple.fr.)", "https://exemple-securite.net/", "exemple-securite.net"},
		{"espace de largeur nulle", "banque​.fr", "https://banque-fr.net/", "banque-fr.net"},
		{"homographe", "www.exemple.fr", "https://www.xn--exmple-cua.fr/", "xn--exmple-cua.fr"},
		{"fichier avec www", "www.notes.md", "https://depot.exemple.net/", "exemple.net"},
		// Not an address: no alert, whatever the link.
		{"phrase", "Lire la lettre en ligne", "https://exemple-securite.net/", ""},
		{"phrase avec adresse", "Rendez-vous sur www.exemple.fr", "https://exemple-securite.net/", ""},
		{"fichier", "rapport.pdf", "https://fichiers.exemple.net/r", ""},
		{"fichier dont l'extension est un domaine", "README.md", "https://depot.exemple.net/", ""},
		{"courriel", "contact@exemple.fr", "https://exemple-securite.net/", ""},
		{"courriel en lien", "www.exemple.fr", "mailto:contact@exemple-securite.net", ""},
		{"suffixe inconnu", "serveur.interne", "https://exemple.net/", ""},
		// Click counters of mailing services: newsletters.
		{"Mailchimp", "www.exemple.fr", "https://exemple.us1.list-manage.com/track/click?u=4f2a&id=91c", ""},
		{"Mailjet", "www.exemple.fr", "https://x3k2.mjt.lu/lnk/AV8AAF/1", ""},
		{"SendGrid", "https://www.exemple.fr", "https://u1234.ct.sendgrid.net/ls/click?upn=abc", ""},
		{"Amazon SES", "exemple.fr", "https://abc.r.eu-west-1.awstrack.me/L0/https:%2F%2Fexemple.fr/1/0102", ""},
		{"HubSpot", "www.exemple.fr", "https://d2v8tf04.na1.hubspotlinks.com/Ctc/RI+113/d2v8", ""},
		{"Brevo", "www.exemple.fr", "https://4yr0p.r.sp1-brevo.net/mk/cl/f/sh/1t6Af", ""},
		{"Salesforce", "www.exemple.fr", "https://click.exct.net/?qs=abc", ""},
		// Redirectors that name their target are read through.
		{"Safe Links, même site", "www.exemple.fr", "https://eur01.safelinks.protection.outlook.com/?url=https%3A%2F%2Fwww.exemple.fr%2Flettre&data=05", ""},
		{"Safe Links, autre site", "www.exemple.fr", "https://eur01.safelinks.protection.outlook.com/?url=https%3A%2F%2Fexemple-securite.net%2F&data=05", "exemple-securite.net"},
		{"Google, autre site", "www.exemple.fr", "https://www.google.com/url?q=https://exemple-securite.net/&sa=D", "exemple-securite.net"},
		{"URL Defense, même site", "www.exemple.fr", "https://urldefense.com/v3/__https://www.exemple.fr/lettre__;!!AbC!xyz$", ""},
		{"URL Defense, autre site", "www.exemple.fr", "https://urldefense.com/v3/__https://exemple-securite.net/__;!!AbC!xyz$", "exemple-securite.net"},
	}
	for _, c := range cases {
		_, got, ok := lecture.Misleading(c.text, c.href)
		if !ok {
			got = ""
		}
		if got != c.want {
			t.Errorf("%s : %q vers %q : alerte %q, attendue %q", c.name, c.text, c.href, got, c.want)
		}
	}
}

// The alert goes on the link, with the site it leads to and a title that replaces the mail's own:
// text in elements counts as a whole, and the quote still folds.
func TestForReadingMarksLinks(t *testing.T) {
	propre := `<p>Bonjour, <a href="https://verification-compte.net/x" title="Votre banque"><span>www.</span><b>banque.fr</b></a></p>` +
		`<p><a href="https://www.banque.fr/">www.banque.fr</a></p>` +
		`<div class="gmail_quote"><div class="gmail_attr">Le 3 nov., Banque a écrit :</div><blockquote><a href="https://autre.net/">www.banque.fr</a></blockquote></div>`
	got := lecture.ForReading(inFrench(), propre, mail.Highlight{}, nil)
	for _, want := range []string{
		`<a href="https://verification-compte.net/x" data-ailleurs="verification-compte.net" title="Ce lien mène à verification-compte.net, pas à banque.fr.">`,
		`<a href="https://www.banque.fr/">www.banque.fr</a>`,
		`<details class="cite">`,
		`<a href="https://autre.net/" data-ailleurs="autre.net"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("manque %s dans %s", want, got)
		}
	}
	if strings.Contains(got, "Votre banque") {
		t.Error("le titre du mail reste")
	}
	plain := `<p><a href="https://www.banque.fr/">www.banque.fr</a></p>`
	if lecture.ForReading(inFrench(), plain, mail.Highlight{}, nil) != plain {
		t.Error("un corps sans lien trompeur ni citation doit rester tel quel")
	}
}

// In the demo, the letter's link to another site is marked, and the one that goes through the
// click counter of its mailing service is not. The body carries the layer that shows the alert.
func TestBodyShowsMisleadingLinks(t *testing.T) {
	_, body := get(t, server(t), "/ng/d/2/m/7/msg/7/corps", nil)
	if strings.Count(body, "data-ailleurs=") != 1 || !strings.Contains(body, `data-ailleurs="exemple-adhesion.net"`) {
		t.Errorf("liens marqués : %s", body)
	}
	if !strings.Contains(body, "@layer alerte") {
		t.Error("le corps n'a pas le style de l'alerte")
	}
}

// The hostile corpus goes through the reading pass without harm, and none of its links reads as an
// address: no alert.
func TestHostileCorpusLinks(t *testing.T) {
	raw, err := os.ReadFile("testdata/hostile-mail.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		propre, _ := lecture.Clean(line, false)
		if got := lecture.ForReading(inFrench(), propre, mail.Highlight{}, nil); strings.Contains(got, "data-ailleurs") {
			t.Errorf("alerte sur %q : %s", line, got)
		}
	}
}

// A body nested past what the parser reads is read flattened: a misleading link near the top is
// still marked, one below the cut loses its tag and keeps its text, and the body is shown as it
// was read, never as it came.
func TestDeepBodyStillMarksLinks(t *testing.T) {
	trap := `<a href="https://verification-compte.net/x">www.banque.fr</a>`
	deep := strings.Repeat("<div>", 600) + "<p>fond " + trap + "</p>" + strings.Repeat("</div>", 600)
	tables := strings.Repeat("<table><td>", 300) + "x" + strings.Repeat("</td></table>", 300)
	for name, propre := range map[string]string{
		"en haut":                  "<p>haut " + trap + "</p>" + deep,
		"tables":                   "<p>haut " + trap + "</p>" + tables,
		"après des paragraphes":    strings.Repeat("<p>x</p>", 300) + "<p>haut " + trap + "</p>" + deep,
		"après des sauts de ligne": strings.Repeat("<br>", 300) + "<p>haut " + trap + "</p>" + deep,
	} {
		if lecture.ParseBody(propre) == nil {
			t.Fatalf("%s: unread", name)
		}
		got := lecture.ForReading(inFrench(), propre, mail.Highlight{}, nil)
		if strings.Count(got, `data-ailleurs="verification-compte.net"`) != 1 || strings.Count(got, "verification-compte.net/x") != 1 {
			t.Errorf("%s: %d marked, %d links", name, strings.Count(got, `data-ailleurs="verification-compte.net"`), strings.Count(got, "verification-compte.net/x"))
		}
		if strings.Count(got, "<div>") > lecture.MaxBodyDepth {
			t.Errorf("%s: %d levels kept", name, strings.Count(got, "<div>"))
		}
	}
	got := lecture.ForReading(inFrench(), deep+"<p>après</p>", mail.Highlight{}, nil)
	if !strings.HasSuffix(got, "</div><p>après</p>") {
		t.Errorf("what follows the cut stays outside it: %q", got[max(len(got)-60, 0):])
	}
	if strings.Contains(got, "verification-compte.net") || !strings.Contains(got, "fond www.banque.fr") {
		t.Errorf("below the cut: %d bytes, link %v", len(got), strings.Contains(got, "verification-compte.net"))
	}
	if !strings.Contains(lecture.Flattened(`<p>a<br>b<img src="x">c</p>`), `<p>a<br>b<img src="x">c</p>`) {
		t.Error("an element without content opens nothing")
	}
}

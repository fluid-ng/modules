// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/lecture"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// detectionAt reads as a message of folder 2, conversation 3, dated ref.
func detectionAt(ref time.Time) *lecture.Detection {
	return &lecture.Detection{L: french, Ref: ref, Text: maxDetectedText, Links: maxDetected, Event: func(day, hour string) string {
		if hour != "" {
			return "rdv " + day + " " + hour
		}
		return "rdv " + day
	}}
}

var paris, _ = time.LoadLocation("Europe/Paris")

// What the text says, what its links lead to: a number calls through tel:, a date opens a new
// event at that date, and what only looks like either stays text.
func TestDetected(t *testing.T) {
	november := time.Date(2026, 11, 10, 10, 0, 0, 0, paris)
	december := time.Date(2026, 12, 20, 10, 0, 0, 0, paris)
	january := time.Date(2027, 1, 5, 10, 0, 0, 0, paris)
	for _, c := range []struct {
		ref        time.Time
		text, want string
	}{
		{november, "Appelez le 06 12 34 56 78.", "06 12 34 56 78=tel:0612345678"},
		{november, "Tél. 01.23.45.67.89", "01.23.45.67.89=tel:0123456789"},
		{november, "Standard : 0123456789", "0123456789=tel:0123456789"},
		{november, "+33 6 12 34 56 78", "+33 6 12 34 56 78=tel:+33612345678"},
		{november, "+33 (0)1 23 45 67 89", "+33 (0)1 23 45 67 89=tel:+33123456789"},
		{november, "+44 20 7946 0958", "+44 20 7946 0958=tel:+442079460958"},
		{november, "le 12/11/2026", "12/11/2026=rdv 2026-11-12"},
		{november, "le 12.11.2026 à 14 h", "12.11.2026 à 14 h=rdv 2026-11-12 14:00"},
		{november, "12-11-2026, 9:15", "12-11-2026, 9:15=rdv 2026-11-12 09:15"},
		{november, "2026-11-12", "2026-11-12=rdv 2026-11-12"},
		{november, "jeudi 12 novembre à 14h30.", "jeudi 12 novembre à 14h30=rdv 2026-11-12 14:30"},
		{november, "le 12 novembre à 9 heures", "12 novembre à 9 heures=rdv 2026-11-12 09:00"},
		{november, "le 12 novembre à 14 heures 30", "12 novembre à 14 heures 30=rdv 2026-11-12 14:30"},
		{november, "le 12 novembre à 14 h et", "12 novembre à 14 h=rdv 2026-11-12 14:00"},
		{november, "Le 1er décembre", "1er décembre=rdv 2026-12-01"},
		{november, "le 12 Février 2027", "12 Février 2027=rdv 2027-02-12"},
		{november, "3 novembre", "3 novembre=rdv 2026-11-03"},
		{november, "on Thursday 12 November at 14:30.", "Thursday 12 November at 14:30=rdv 2026-11-12 14:30"},
		{november, "on 3 May 2027", "3 May 2027=rdv 2027-05-03"},
		{november, "the 5 mayor", ""},
		{december, "5 janvier", "5 janvier=rdv 2027-01-05"},
		{january, "28 décembre", "28 décembre=rdv 2026-12-28"},
		// Both a number and a date: the date, longer.
		{november, "le 06-12-2026 12 h", "06-12-2026 12 h=rdv 2026-12-06 12:00"},
		{november, "le 12 novembre à 14 heures, au 06 12 34 56 78", "12 novembre à 14 heures=rdv 2026-11-12 14:00 | 06 12 34 56 78=tel:0612345678"},
		// Neither.
		{november, "commande 10612345678", ""},
		{november, "06 12 34 56 78 90", ""},
		{november, "réf. A0612345678", ""},
		{november, "+33 12", ""},
		{november, "+33 1234 5678 9012 3456", ""},
		{november, "1 234 567 €", ""},
		{november, "le 31/02/2026", ""},
		{november, "12/11-2026", ""},
		{november, "1/12/11/2026", ""},
		{november, "le 12 novembre 1850", ""},
		{november, "12/11/2026 14:30:00", ""},
		{november, "le 112 novembre", ""},
		{november, "maison, 3 maisons", ""},
		{november, "le 12 novembre 3 fois", ""},
		{november, "version 2.0612345678", ""},
		{november, "code AB-0612345678", ""},
		{november, "lot 12/06 12 34 56 78", ""},
		{november, "code 0612345678AB", ""},
	} {
		var got []string
		for _, f := range detectionAt(c.ref).Find(c.text) {
			got = append(got, c.text[f.Start:f.End]+"="+f.Href)
		}
		if g := strings.Join(got, " | "); g != c.want {
			t.Errorf("%q : %q, attendu %q", c.text, g, c.want)
		}
	}
	// Without an agenda, dates stay text.
	d := detectionAt(november)
	d.Event = nil
	if f := d.Find("le 12/11/2026 au 06 12 34 56 78"); len(f) != 1 || f[0].Href != "tel:0612345678" {
		t.Errorf("sans agenda : %v", f)
	}
}

// In an HTML body: the text alone, never a link of the mail nor an attribute; a date opens the
// agenda elsewhere, the mail staying open.
func TestLinkDetectedHTML(t *testing.T) {
	propre := `<p title="06 12 34 56 78">Tél. 06 12 34 56 78</p><p><a href="https://exemple.fr/rappel" rel="nofollow noreferrer noopener">06 98 76 54 32</a></p>` +
		`<p>Rendez-vous le <b>12/11/2026</b> à 14 h.</p>`
	got := lecture.ForReading(inFrench(), propre, mail.Highlight{}, detectionAt(time.Date(2026, 11, 10, 10, 0, 0, 0, paris)))
	for _, want := range []string{
		`<p title="06 12 34 56 78">Tél. <a href="tel:0612345678" data-tel="" title="Appeler ce numéro">06 12 34 56 78</a></p>`,
		`<a href="https://exemple.fr/rappel" rel="nofollow noreferrer noopener">06 98 76 54 32</a>`,
		`<b><a href="rdv 2026-11-12" target="_blank" rel="noopener" data-date="" title="Créer un rendez-vous à cette date">12/11/2026</a></b> à 14 h.`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("manque %q dans %s", want, got)
		}
	}
	if strings.Count(got, "<a ") != 3 {
		t.Errorf("trois liens : %s", got)
	}
	// The search's words, marked in a link made here too.
	if got := lecture.ForReading(inFrench(), `<p>Tél. 06 12 34 56 78</p>`, mail.HighlightOf("34"), detectionAt(time.Now())); !strings.Contains(got,
		`<a href="tel:0612345678" data-tel="" title="Appeler ce numéro">06 12 <mark class="trouve">34</mark> 56 78</a>`) {
		t.Errorf("recherche : %s", got)
	}
	// Nothing found: the body as it came.
	if plain := `<p>Bonjour.</p>`; lecture.ForReading(inFrench(), plain, mail.Highlight{}, detectionAt(time.Now())) != plain {
		t.Error("rien de trouvé : le corps tel quel")
	}
}

// A calling link written by the mail is kept in its strict form; in any other, its text stays
// without a link, and a number there is then called through the tel: of the detection.
func TestMailCallLinks(t *testing.T) {
	for href, kept := range map[string]bool{
		"tel:+33187654321": true, "TEL:+33-1.87(65)43-21": true, "tel:3949": true,
		"tel:*21*0612345678#": false, "tel:%2A31%23": false, "tel:0612345678;ext=1": false, "tel:3949;phone-context=+33": false,
		"tel:+33 1 87 65 43 21": false, "tel:": false, "tel:+": false, "tel:()": false, "tel:33+1": false, "tel:0612345678,123": false,
		"callto:0612345678": false, "skype:x?call": false, "sip:x@exemple.fr": false,
	} {
		propre, _ := lecture.Clean(`<p><a href="`+href+`">Rappel</a></p>`, false)
		if got := strings.Contains(propre, "<a href="); got != kept {
			t.Errorf("%s : lien gardé %v, attendu %v (%s)", href, got, kept, propre)
		}
		if !kept && propre != `<p>Rappel</p>` {
			t.Errorf("%s : le texte seul, reçu %s", href, propre)
		}
	}
	propre, _ := lecture.Clean(`<p><a href="callto:0612345678">06 12 34 56 78</a></p>`, false)
	got := lecture.ForReading(inFrench(), propre, mail.Highlight{}, detectionAt(time.Now()))
	if want := `<p><a href="tel:0612345678" data-tel="" title="Appeler ce numéro">06 12 34 56 78</a></p>`; got != want {
		t.Errorf("%s\nattendu %s", got, want)
	}
	// The reply's quote keeps them too.
	if got := sanitize(lecture.PolicyCompose, `<a href="tel:+33187654321">Rappel</a>`); !strings.Contains(got, `href="tel:+33187654321"`) {
		t.Errorf("citation : %s", got)
	}
}

// A calling link that shows one number and dials another says so.
func TestPhoneMisleading(t *testing.T) {
	for _, c := range []struct{ text, href, shown string }{
		{"06 12 34 56 78", "tel:0899000000", "06 12 34 56 78"},
		{"Appelez le 01 23 45 67 89", "tel:+33899000000", "01 23 45 67 89"},
		{"+33 1 23 45 67 89", "tel:+44123456789", "+33 1 23 45 67 89"},
		{"3949", "tel:0899000000", "3949"},
		{"０６ １２ ３４ ５６ ７８", "tel:0899000000", "06 12 34 56 78"},
		{"06​ 12 34 56 78", "tel:0899000000", "06 12 34 56 78"},
		{"06 12 34 56 78", "tel:0612345679", "06 12 34 56 78"},
		// Honest.
		{"06 12 34 56 78", "tel:0612345678", ""},
		{"06 12 34 56 78", "tel:+33612345678", ""},
		{"06.12.34.56.78", "tel:0033612345678", ""},
		{"+33 (0)1 23 45 67 89", "tel:+33123456789", ""},
		{"+33 1 23 45 67 89", "tel:0123456789", ""},
		{"00 33 1 23 45 67 89", "tel:+33123456789", ""},
		{"(555) 123-4567", "tel:+1-555-123-4567", ""},
		{"Standard 01 23 45 67 89 ou 06 12 34 56 78", "tel:0612345678", ""},
		{"Appelez-nous", "tel:0899000000", ""},
		{"Ouvert en 2026, appelez", "tel:0899000000", ""},
		{"Le 12/11/2026 par téléphone", "tel:0899000000", ""},
		{"06 12 34 56 78", "https://exemple.fr", ""},
	} {
		shown, _, ok := lecture.PhoneMisleading(c.text, c.href)
		if ok != (c.shown != "") || shown != c.shown {
			t.Errorf("%q vers %s : %v %q, attendu %q", c.text, c.href, ok, shown, c.shown)
		}
	}
	propre, _ := lecture.Clean(`<p><a href="tel:+33899000000">01 23 45 67 89</a></p>`, false)
	got := lecture.ForReading(inFrench(), propre, mail.Highlight{}, detectionAt(time.Now()))
	for _, want := range []string{`data-ailleurs="+33899000000"`, `title="Ce lien appelle le +33899000000, et non le 01 23 45 67 89."`} {
		if !strings.Contains(got, want) {
			t.Errorf("manque %q dans %s", want, got)
		}
	}
}

// In a plain text body: escaped, the links in it, the search's words marked.
func TestLinkText(t *testing.T) {
	got := linkText(detectionAt(time.Date(2026, 11, 10, 10, 0, 0, 0, paris)), mail.HighlightOf("Claire"),
		"<b>Claire</b> : 06 12 34 56 78, le 12/11/2026 & toi")
	want := `&lt;b&gt;<mark class="trouve">Claire</mark>&lt;/b&gt; : <a href="tel:0612345678" data-tel title="Appeler ce numéro">06 12 34 56 78</a>, le ` +
		`<a href="rdv 2026-11-12" target="_blank" rel="noopener" data-date title="Créer un rendez-vous à cette date">12/11/2026</a> &amp; toi`
	if string(got) != want {
		t.Errorf("%s\nattendu %s", got, want)
	}
	if got := linkText(detectionAt(time.Now()), mail.HighlightOf("34"), "06 12 34 56 78"); string(got) !=
		`<a href="tel:0612345678" data-tel title="Appeler ce numéro">06 12 <mark class="trouve">34</mark> 56 78</a>` {
		t.Errorf("recherche dans le lien : %s", got)
	}
	if got := linkText(nil, mail.HighlightOf("Claire"), "Claire 06 12 34 56 78"); string(got) != `<mark class="trouve">Claire</mark> 06 12 34 56 78` {
		t.Errorf("sans détection : %s", got)
	}
}

// The reading pane: in a plain text message, a date opens the agenda's form for its thread, at
// its day and hour; in an HTML one too, through the body's frame.
func TestDetectedInReading(t *testing.T) {
	_, h := serverAccount(t)
	res, body := get(t, h, "/ng/d/2/m/3", nil)
	if res.StatusCode != 200 || !strings.Contains(body, `<a href="/ng/agenda?conv=3&amp;d=2026-11-04&amp;debut=2026-11-04T17%3A40&amp;fil=2" target="_blank" rel="noopener" data-date title="Créer un rendez-vous à cette date">4 novembre à 17:40</a>`) {
		t.Errorf("texte : %d %s", res.StatusCode, body)
	}
	res, body = get(t, h, "/ng/d/2/m/7/msg/7/corps", nil)
	for _, want := range []string{`<a href="tel:0123456789" data-tel="" title="Appeler ce numéro">01 23 45 67 89</a>`,
		`<a href="/ng/agenda?conv=7&amp;d=2026-11-28&amp;debut=2026-11-28T18%3A00&amp;fil=2" target="_blank" rel="noopener" data-date="" title="Créer un rendez-vous à cette date">28 novembre à 18 h</a>`} {
		if res.StatusCode != 200 || !strings.Contains(body, want) {
			t.Errorf("HTML : manque %s dans %d %s", want, res.StatusCode, body)
		}
	}
}

// The agenda opened from a date: its form starts at that day and hour, and is filled from the mail.
func TestEventFromDetectedDate(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/agenda/nouveau?conv=3&d=2026-11-04&debut=2026-11-04T17%3A40&fil=2", nil)
	for _, want := range []string{`value="2026-11-04"`, `value="17:40"`, "Formation sécurité au travail"} {
		if !strings.Contains(body, want) {
			t.Errorf("manque %q", want)
		}
	}
}

// The cost of a very long mail is bounded: past maxDetectedText bytes of text, or maxDetected
// links, the rest stays text.
func TestDetectionBounded(t *testing.T) {
	d := detectionAt(time.Now())
	many := strings.Repeat("<p>06 12 34 56 78</p>", maxDetected+50)
	if got := lecture.ForReading(inFrench(), many, mail.Highlight{}, d); strings.Count(got, `data-tel`) != maxDetected {
		t.Errorf("%d liens", strings.Count(got, `data-tel`))
	}
	for _, far := range []string{"<p>" + strings.Repeat("x", maxDetectedText) + "</p><p>06 12 34 56 78</p>",
		"<p>" + strings.Repeat("x", maxDetectedText) + " 06 12 34 56 78</p>"} {
		if got := lecture.ForReading(inFrench(), far, mail.Highlight{}, detectionAt(time.Now())); strings.Contains(got, "data-tel") {
			t.Error("au-delà de la borne : du texte")
		}
	}
	within(t, "8 Mo de chiffres", 3*time.Second, func() {
		lecture.ForReading(inFrench(), "<p>"+strings.Repeat("0 1 2 3 4 5 6 7 8 9 12/11/", maxOriginalBody/26)+"</p>", mail.Highlight{}, detectionAt(time.Now()))
	})
}

// BenchmarkDetection measures what the detection adds to the reading of an 8 Mo body full of
// numbers and dates: without it, with its bounds, and without bounds.
func BenchmarkDetection(b *testing.B) {
	line := "<p>Appelez le 06 12 34 56 78 avant le 12/11/2026 à 14 h, ou le 1er décembre au +33 1 23 45 67 89.</p>\n"
	body := strings.Repeat(line, maxOriginalBody/len(line))
	for _, c := range []struct {
		name string
		d    func() *lecture.Detection
	}{
		{"sans", func() *lecture.Detection { return nil }},
		{"bornee", func() *lecture.Detection { return detectionAt(time.Now()) }},
		{"sans-borne", func() *lecture.Detection { d := detectionAt(time.Now()); d.Text, d.Links = 1<<40, 1<<40; return d }},
	} {
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				lecture.ForReading(inFrench(), body, mail.Highlight{}, c.d())
			}
		})
	}
}

package eas

import (
	"bytes"
	"fmt"
	"io"
	"mime/quotedprintable"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// TestQuotationLine: the line above a quoted original is in the writer's language, English by default,
// with the date's layout of that language.
func TestQuotationLine(t *testing.T) {
	m := &mail.Message{Date: time.Date(2026, 12, 9, 14, 5, 0, 0, time.UTC), From: "Claire", Email: "claire@example.org",
		Paragraphs: []string{"Hello"}}
	cases := map[string]string{
		"":      "On 2026-12-09 14:05, Claire wrote:\r\n> Hello\r\n",
		"en_US": "On 2026-12-09 14:05, Claire wrote:\r\n> Hello\r\n",
		"de":    "On 2026-12-09 14:05, Claire wrote:\r\n> Hello\r\n", // not one of ours: English
		"fr":    "Le 09/12/2026 14:05, Claire a écrit :\r\n> Hello\r\n",
		"fr_FR": "Le 09/12/2026 14:05, Claire a écrit :\r\n> Hello\r\n",
	}
	for locale, want := range cases {
		if got := quotation(i18n.Choose(locale), m); got != want {
			t.Errorf("%q: %q, want %q", locale, got, want)
		}
	}
	if got := quotation(nil, m); got != cases[""] {
		t.Errorf("nil: %q", got)
	}
}

// TestQuotationInFrenchAsBefore: the French line is, byte for byte, the one eas wrote before English
// became the source (smart.go up to 7ebca353), names and dates with characters of their own included.
func TestQuotationInFrenchAsBefore(t *testing.T) {
	before := func(m *mail.Message) string { // the former quotation, word for word
		var b strings.Builder
		fmt.Fprintf(&b, "Le %s, %s a écrit :\r\n", m.Date.Format("02/01/2006 15:04"), mail.Address{Name: m.From, Email: m.Email}.Label())
		for l := range strings.SplitSeq(strings.ReplaceAll(messageText(m), "\r\n", "\n"), "\n") {
			b.WriteString("> " + l + "\r\n")
		}
		return b.String()
	}
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		paris = time.FixedZone("CET", 3600)
	}
	fr := i18n.Choose("fr")
	for _, m := range []*mail.Message{
		{Date: time.Date(2026, 1, 2, 3, 4, 0, 0, paris), From: "Zoé Lefèvre-Dupont", Email: "zoe@example.org",
			Paragraphs: []string{"Première ligne\r\nseconde", "Un autre paragraphe"}},
		{Date: time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), Email: "no.name@example.org"},
		{Date: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC), From: "100% « sûr », 50 %s", Email: "x@example.org"},
	} {
		got := quotation(fr, m)
		if want := before(m); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// TestSmartReplyInTheAccountsLanguage: the account's zimbraPrefLocale is read with the session and kept
// for it, as the zone is for a request: a change shows with the next session, not in the middle of one.
func TestSmartReplyInTheAccountsLanguage(t *testing.T) {
	a, src, _ := bench(t)
	src.Locale = "fr"
	french := regexp.MustCompile(`^Le \d\d/\d\d/\d{4} \d\d:\d\d, Claire a écrit :\r\n> Texte d'origine`)
	for i, locale := range []string{"fr", "en"} {
		src.Locale = locale // after the first reply, the session keeps French
		id := src.Add("2", "Claire", "claire@example.org", "Planning", "Texte d'origine")
		a.command("SmartReply", smart("SmartReply", id))
		if len(src.Sent) != i+1 {
			t.Fatalf("reply %d not sent", i+1)
		}
		_, _, cs := mimeParts(t, src.Sent[i])
		if len(cs) != 2 || !french.Match(unQP(t, cs[1])) {
			t.Fatalf("reply %d: quotation %q", i+1, cs[len(cs)-1])
		}
	}
}

// TestSmartReplyInEnglishByDefault: an account without a language gets the English line.
func TestSmartReplyInEnglishByDefault(t *testing.T) {
	a, src, _ := bench(t)
	id := src.Add("2", "Claire", "claire@example.org", "Planning", "Original text")
	a.command("SmartReply", smart("SmartReply", id))
	if len(src.Sent) != 1 {
		t.Fatal("nothing sent")
	}
	_, _, cs := mimeParts(t, src.Sent[0])
	english := regexp.MustCompile(`^On \d{4}-\d\d-\d\d \d\d:\d\d, Claire wrote:\r\n> Original text`)
	if len(cs) != 2 || !english.Match(unQP(t, cs[1])) {
		t.Fatalf("quotation %q", cs[len(cs)-1])
	}
}

// unQP decodes a part as mimeParts gives it, raw (NextRawPart): the quotation is quoted-printable.
func unQP(t *testing.T, b []byte) []byte {
	t.Helper()
	d, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(b)))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

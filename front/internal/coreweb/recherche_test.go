// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func sized(e map[string]any, n int) map[string]any { e["size"] = n; return e }

func TestSearchReadsTheFrontsLineAsConditions(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 4, 1), box("u-trash", "Trash", nil, "trash", 2, 1, 0),
		box("u-work", "Work", nil, "", 3, 1, 0)}
	inv := email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z", "$seen")
	inv["subject"], inv["preview"] = "Invoice of November", "the total"
	hello := email("m2", "t2", "u-inbox", "2026-12-05T10:00:00Z")
	hello["subject"] = "Hello"
	hello["hasAttachment"] = true
	big := email("m3", "t3", "u-work", "2026-11-10T10:00:00Z", "$seen", "$flagged")
	big["subject"] = "Invoice, the big one"
	bin := email("m4", "t4", "u-trash", "2026-12-06T10:00:00Z")
	bin["subject"] = "Invoice in the trash"
	f.Emails = []map[string]any{sized(inv, 1000), sized(hello, 10), sized(big, 5<<20), sized(bin, 10)}
	ids := func(q string) string {
		cs, err := s.Search(ctx, q, 25)
		if err != nil {
			t.Fatalf("%q : %v", q, err)
		}
		var out string
		for _, c := range cs {
			out += c.ID + " "
		}
		return out
	}
	for q, want := range map[string]string{
		"invoice":                 "t1 t3 ",    // the words; the trash is left out
		"invoice dans:trash":      "t4 ",       // unless it is named
		"objet:hello":             "t2 ",       //
		"body:total":              "t1 ",       // the text of the body (RFC 8621, 4.4.1)
		"corps:total":             "t1 ",       //
		"est:nonlu":               "t2 ",       //
		"est:suivi":               "t3 ",       //
		"a:pj":                    "t2 ",       //
		"de:bob":                  "t2 t1 t3 ", // newest first
		"invoice -objet:big":      "t1 ",       //
		"invoice NOT dans:work":   "t1 ",       //
		"taille:>1Mo":             "t3 ",       //
		"taille:<2Ko":             "t2 t1 ",    //
		"après:2026-12-02":        "t2 ",       //
		"avant:2026-12-02":        "t1 t3 ",    //
		"dans:Work":               "t3 ",       //
		"dans:corbeille":          "t4 ",       //
		"dans:no-such-folder":     "",          //
		"":                        "",          // nothing to search
		"est:lu après:2026-11-01": "t1 t3 ",    //
		`objet:"the big one"`:     "t3 ",       //
		"zzz":                     "",          //
	} {
		if got := ids(q); got != want {
			t.Errorf("search %q found %q, want %q", q, got, want)
		}
	}
	// What the core has no condition for is told, not left out in silence.
	for _, q := range []string{"etiquette:rouge", "pj:pdf", "est:invitation", "is:unread", "taille:enorme", "avant:jamais"} {
		if _, err := s.Search(ctx, q, 25); !errors.Is(err, mail.ErrNotOffered) {
			t.Errorf("search %q = %v, want not offered", q, err)
		}
	}
	// The conditions the core is sent.
	m := &folderMap{toCore: map[string]coreMailbox{"3": {ID: "u-trash"}}}
	filter, err := (&Store{}).searchFilter(m, "invoice avant:2026-12-02", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(filter)
	if want := `{"conditions":[{"text":"invoice"},{"before":"2026-12-01T23:00:00Z"},{"inMailboxOtherThan":["u-trash"]}],"operator":"AND"}`; string(b) != want && string(b) != `{"conditions":[{"text":"invoice"},{"before":"2026-12-02T00:00:00Z"},{"inMailboxOtherThan":["u-trash"]}],"operator":"AND"}` {
		t.Errorf("filter = %s", b)
	}
}

func TestSearchLimitsAndFolders(t *testing.T) {
	s, f, ctx := loggedIn(t)
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 1, 0), box("u-proj", "Projets", nil, "", 2, 0, 0),
		box("u-p26", "2026", ptr("u-proj"), "", 1, 0, 0), box("u-arch", "Archives", nil, "", 3, 0, 0), box("u-a26", "2026", ptr("u-arch"), "", 1, 0, 0),
		box("u-twin1", "Jumeau", nil, "", 4, 0, 0), box("u-twin2", "Jumeau", nil, "", 5, 0, 0)}
	in26 := email("m1", "t1", "u-p26", "2026-12-01T10:00:00Z")
	in26["cc"] = person("Carol", "carol@example.org")
	other := email("m2", "t2", "u-a26", "2026-12-02T10:00:00Z")
	f.Emails = []map[string]any{in26, other}
	found := func(q string) string {
		cs, err := s.Search(ctx, q, 25)
		if err != nil {
			t.Fatalf("%q : %v", q, err)
		}
		var out string
		for _, c := range cs {
			out += c.ID + " "
		}
		return out
	}
	// A path is one folder; a name that two share is not given to either.
	if got := found("dans:Projets/2026"); got != "t1 " {
		t.Errorf("by path: %q", got)
	}
	if got := found("dans:/archives/2026"); got != "t2 " {
		t.Errorf("by path from the root: %q", got)
	}
	for _, q := range []string{"dans:2026", "dans:Jumeau"} {
		if _, err := s.Search(ctx, q, 25); !errors.Is(err, mail.ErrNotOffered) {
			t.Errorf("%q, a name two folders share = %v", q, err)
		}
	}
	if got := found("cc:carol"); got != "t1 " {
		t.Errorf("cc: %q", got)
	}
	// OR and the parentheses have no filter: said, not read as text.
	for _, q := range []string{"de:jean OR de:paul", "(a b)", "a OR b"} {
		if _, err := s.Search(ctx, q, 25); !errors.Is(err, mail.ErrNotOffered) {
			t.Errorf("%q = %v", q, err)
		}
	}
	if _, err := s.Search(ctx, `"a (b)"`, 25); err != nil {
		t.Errorf("a quoted phrase with parentheses is text: %v", err)
	}
	// A line beyond the bounds of the core is not a failure of the core.
	long := strings.Repeat("mot ", 40)
	if _, err := s.Search(ctx, long, 25); !errors.Is(err, ErrSearchRefused) || errors.Is(err, ErrMethod) {
		t.Errorf("a line of 40 words = %v", err)
	}
	// Another bound, the same word for it: a text of more than 1024 bytes (unsupportedFilter at the core).
	if _, err := s.Search(ctx, strings.Repeat("x", 2000), 25); !errors.Is(err, ErrSearchRefused) {
		t.Errorf("a word of 2000 bytes = %v", err)
	}
	// Parentheses inside quotes are text, as the line was read before OR and the parentheses were refused.
	for _, q := range []string{`objet:"(urgent)"`, `de:"Jean (pro)"`, `dans:"Archives (2025)"`, "or", "bien or argent"} {
		if _, err := s.Search(ctx, q, 25); err != nil {
			t.Errorf("%q = %v", q, err)
		}
	}
	if _, err := s.Search(ctx, "objet:(urgent", 25); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a parenthesis outside the quotes = %v", err)
	}
}

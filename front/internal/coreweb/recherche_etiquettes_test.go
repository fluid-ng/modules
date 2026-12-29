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

// A map with labels, as the folders read leaves it.
func tagMap(tags ...coreTag) *folderMap {
	return &folderMap{toCore: map[string]coreMailbox{"3": {ID: "u-trash"}}, hasTags: true, tags: tags}
}

func listedTag(keyword, name string) coreTag {
	return coreTag{ID: keyword, Keyword: keyword, Name: name, IsListed: true}
}

func searchJSON(t *testing.T, m *folderMap, line string) string {
	t.Helper()
	filter, err := (&Store{}).searchFilter(m, line, time.Now())
	if err != nil {
		t.Fatalf("%q : %v", line, err)
	}
	b, _ := json.Marshal(filter)
	return string(b)
}

// A label in a line is the keyword the core keeps for it, and what leaves it out is notKeyword (RFC 8621, 4.4.1), not a NOT around it.
func TestSearchByLabelIsAKeyword(t *testing.T) {
	m := tagMap(listedTag("planning", "Planning"), listedTag("finance", "finance"), listedTag("plan-ning", "Plan ning"))
	// The search leaves out the trash (the only folder of this map) unless it names one: that condition ends the list.
	for line, want := range map[string]string{
		"tag:planning":              `{"hasKeyword":"planning"}`,
		"tag:Planning":              `{"hasKeyword":"planning"}`,
		`tag:"Plan ning"`:           `{"hasKeyword":"plan-ning"}`, // a name of two words, in quotes
		`-tag:"plan NING"`:          `{"notKeyword":"plan-ning"}`,
		`étiquette:"finance"`:       `{"hasKeyword":"finance"}`,
		"etiquette:FINANCE":         `{"hasKeyword":"finance"}`,
		"-tag:planning":             `{"notKeyword":"planning"}`,
		"not tag:planning":          `{"notKeyword":"planning"}`,
		"-est:lu":                   `{"notKeyword":"$seen"}`,
		"tag:planning est:nonlu":    `{"hasKeyword":"planning"},{"notKeyword":"$seen"}`,
		"tag:planning -tag:finance": `{"hasKeyword":"planning"},{"notKeyword":"finance"}`,
	} {
		if got, w := searchJSON(t, m, line), `{"conditions":[`+want+`,{"inMailboxOtherThan":["u-trash"]}],"operator":"AND"}`; got != w {
			t.Errorf("%q gave %s, want %s", line, got, w)
		}
	}
}

// The core tells two labels apart by their names in lower case only: « Ete » and « Été » are two. The name as written comes first, then the
// name without its accents when one label only has it; two that have it are ambiguous, and neither is taken.
func TestSearchByLabelNamesTheRightOne(t *testing.T) {
	both := tagMap(listedTag("ete", "Ete"), listedTag("ete-accent", "Été"))
	for line, want := range map[string]string{
		"tag:Été": "ete-accent", "tag:été": "ete-accent", "tag:ete": "ete", "tag:ETE": "ete", "tag:Ete": "ete",
	} {
		if got := searchJSON(t, both, line); !strings.Contains(got, `"hasKeyword":"`+want+`"`) {
			t.Errorf("%q gave %s, want the keyword %s", line, got, want)
		}
	}
	alone := tagMap(listedTag("ete-accent", "Été"))
	if got := searchJSON(t, alone, "tag:ete"); !strings.Contains(got, `"hasKeyword":"ete-accent"`) {
		t.Errorf("« Été » alone, tag:ete gave %s", got)
	}
	twins := tagMap(listedTag("k1", "Été"), listedTag("k2", "Éte"))
	if _, err := (&Store{}).searchFilter(twins, "tag:ete", time.Now()); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("two labels without their accents the same: %v, want the ambiguous one refused", err)
	}
}

// A label the account does not have is said, in words that tell it is unknown: neither « not offered » nor an empty answer. A label the
// core does not list has no name for the front. Without the core's labels, the word stays not offered.
func TestSearchByLabelUnknown(t *testing.T) {
	m := tagMap(listedTag("planning", "Planning"), coreTag{ID: "imap", Keyword: "imap", Name: "imap-flag"})
	for _, line := range []string{"tag:nope", "tag:imap-flag", `étiquette:"Plan ning"`} {
		_, err := (&Store{}).searchFilter(m, line, time.Now())
		var said *mail.Said
		if err == nil || errors.Is(err, mail.ErrNotOffered) || !errors.As(err, &said) || !strings.Contains(err.Error(), "does not exist") {
			t.Errorf("%q : %v, want an unknown label said", line, err)
		}
	}
	for line, name := range map[string]string{"tag:nope": "nope", `tag:"Plan nong"`: "Plan nong"} {
		_, err := (&Store{}).searchFilter(m, line, time.Now())
		if err == nil || !strings.Contains(err.Error(), "“"+name+"”") {
			t.Errorf("%q: the refusal does not name the whole label: %v", line, err)
		}
	}
	none := &folderMap{toCore: map[string]coreMailbox{}}
	if _, err := (&Store{}).searchFilter(none, "tag:planning", time.Now()); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("without the core's labels: %v, want not offered", err)
	}
}

// Through the whole search, on the fake core: the messages that wear the label, and the others for its negation.
func TestSearchByLabelFindsTheMessages(t *testing.T) {
	s, f, ctx := loggedIn(t)
	tagsWorld(f)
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
		"tag:planning":            "t1 ", // m1 and m3 wear it, and m5 in the trash, which the search leaves out
		"tag:finance":             "t2 ",
		"-tag:planning":           "t2 t1 ", // m6, then m2 and the draft: the messages that do not wear it
		"tag:Planning dans:trash": "t1 ",
	} {
		if got := ids(q); got != want {
			t.Errorf("search %q found %q, want %q", q, got, want)
		}
	}
	if _, err := s.Search(ctx, "tag:nope", 25); err == nil || errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("an unknown label: %v", err)
	}
}

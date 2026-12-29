// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	markXPriority  = "header:X-Priority:asText"
	markImportance = "header:Importance:asText"
)

// withMarksOf gives an Email the two header fields the core keeps of it (a value as the core says it: the field as the sender wrote it).
func withMarksOf(e map[string]any, fields ...string) map[string]any {
	for i := 0; i+1 < len(fields); i += 2 {
		e["header:"+fields[i]+":asText"] = fields[i+1]
	}
	return e
}

func importanceWorld(f *fakeCore) {
	f.Mailboxes = []map[string]any{box("u-inbox", "Inbox", nil, "inbox", 1, 8, 0)}
	f.Emails = []map[string]any{
		email("m1", "t1", "u-inbox", "2026-12-01T10:00:00Z", "$seen"),
		withMarksOf(email("m2", "t1", "u-inbox", "2026-12-03T10:00:00Z", "$seen"), "X-Priority", "1 (Highest)"), // one message of t1 is urgent
		withMarksOf(email("m3", "t2", "u-inbox", "2026-12-02T10:00:00Z", "$seen"), "Importance", "Low"),
		email("m4", "t3", "u-inbox", "2026-12-01T09:00:00Z", "$seen"),
		withMarksOf(email("m5", "t4", "u-inbox", "2026-11-30T10:00:00Z", "$seen"), "X-Priority", "3 (Normal)", "Importance", "high"),
		withMarksOf(email("m6", "t5", "u-inbox", "2026-11-29T10:00:00Z", "$seen"), "X-Priority", "5", "Importance", "high"),
		withMarksOf(email("m7", "t6", "u-inbox", "2026-11-20T10:00:00Z", "$seen"), "X-Priority", "2 (High)"), // the older one is urgent, the newest is not
		email("m8", "t6", "u-inbox", "2026-11-28T10:00:00Z", "$seen"),
		withMarksOf(email("m9", "t7", "u-inbox", "2026-11-27T10:00:00Z", "$seen"), "X-Priority", "", "Importance", ""), // present and empty: normal
	}
}

func importanceOf(t *testing.T, cs []mail.Conversation) map[string]mail.Importance {
	t.Helper()
	got := map[string]mail.Importance{}
	for _, c := range cs {
		got[c.ID] = c.Importance
	}
	return got
}

// The list says a conversation's importance from the header fields the core keeps: high if one of its messages is, else low if one is; X-Priority
// wins over Importance when it can be read; a field that is absent or empty says nothing.
func TestTheListSaysEachConversationsImportance(t *testing.T) {
	s, f, ctx := loggedIn(t)
	importanceWorld(f)
	cs, err := s.List(ctx, "2", mail.Filter(""), 0, 25)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]mail.Importance{"t1": mail.ImportanceHigh, "t2": mail.ImportanceLow, "t3": mail.ImportanceNormal,
		"t4": mail.ImportanceNormal, "t5": mail.ImportanceLow, "t6": mail.ImportanceHigh, "t7": mail.ImportanceNormal}
	got := importanceOf(t, cs)
	if len(got) != len(want) {
		t.Fatalf("List = %+v", cs)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("conversation %s: importance %q, want %q", id, got[id], w)
		}
	}
	// Listed by message, each row says its own.
	cs, err = s.List(mail.WithMessages(ctx, true), "2", mail.Filter(""), 0, 25)
	if err != nil {
		t.Fatal(err)
	}
	byMsg := importanceOf(t, cs)
	if byMsg["m2"] != mail.ImportanceHigh || byMsg["m1"] != mail.ImportanceNormal || byMsg["m3"] != mail.ImportanceLow {
		t.Errorf("by message: %+v", byMsg)
	}
}

// The two fields come with the other properties of the list, in the same calls: no call of their own, no other header field and no property of the
// body (the core then opens no file), whatever the list.
func TestTheImportanceIsAskedWithTheListAndNothingThatOpensAFile(t *testing.T) {
	s, f, ctx := loggedIn(t)
	importanceWorld(f)
	if _, err := s.List(ctx, "2", mail.Filter(""), 0, 25); err != nil {
		t.Fatal(err)
	}
	if len(f.GetProps) == 0 {
		t.Fatal("no Email/get")
	}
	for _, props := range f.GetProps {
		if !slices.Contains(props, markXPriority) || !slices.Contains(props, markImportance) {
			t.Errorf("a call of the list without the importance: %v", props)
		}
		for _, p := range props {
			if strings.HasPrefix(p, "header:") && p != markXPriority && p != markImportance || slices.Contains([]string{"bodyStructure", "bodyValues", "textBody", "htmlBody", "attachments", "headers"}, p) {
				t.Errorf("%q in a call of the list: the core would open the file of every message", p)
			}
		}
	}
	if n := f.Called["Email/get"]; n > 2 {
		t.Errorf("%d Email/get for a page: the importance has no call of its own", n)
	}
}

// A core that cannot read a file for them (serverFail; serverUnavailable when the room of the raw messages is taken) fails the call whole: the page is
// read again without the two fields, whole, with no mark and no error.
func TestACoreThatCannotGiveTheImportanceLeavesTheListWholeWithoutMarks(t *testing.T) {
	for _, typ := range []string{"serverFail", "serverUnavailable", "requestTooLarge", "invalidArguments"} {
		t.Run(typ, func(t *testing.T) {
			s, f, ctx := loggedIn(t)
			importanceWorld(f)
			f.KeptFails = typ
			cs, err := s.List(ctx, "2", mail.Filter(""), 0, 25)
			if err != nil {
				t.Fatalf("the list: %v", err)
			}
			if len(cs) != 7 {
				t.Fatalf("the list is whole: %d rows", len(cs))
			}
			for id, p := range importanceOf(t, cs) {
				if p != mail.ImportanceNormal {
					t.Errorf("conversation %s has a mark (%q) the core did not give", id, p)
				}
			}
			last := f.GetProps[len(f.GetProps)-1]
			if slices.Contains(last, markXPriority) || slices.Contains(last, markImportance) {
				t.Errorf("the page was not read again without the importance: %v", last)
			}
		})
	}
}

// Another failure of the core is not that: it is said, as any list fails.
func TestAnotherFailureOfTheListIsSaid(t *testing.T) {
	s, f, ctx := loggedIn(t)
	importanceWorld(f)
	f.KeptFails = "forbidden"
	if _, err := s.List(ctx, "2", mail.Filter(""), 0, 25); err == nil {
		t.Error("a core that refuses the list is not a core that cannot give the importance: the list says it")
	}
}

type countingHandler struct {
	slog.Handler
	n *int
}

func (h countingHandler) Handle(_ context.Context, r slog.Record) error {
	if strings.Contains(r.Message, "refuses the header fields") {
		*h.n++
	}
	return nil
}

func (h countingHandler) Enabled(context.Context, slog.Level) bool { return true }

// A core that refuses the header fields of a list (one from before it gave them) is said once for the connection, not at each list.
func TestACoreThatRefusesTheHeaderFieldsIsSaidOncePerConnection(t *testing.T) {
	var said int
	old := slog.Default()
	slog.SetDefault(slog.New(countingHandler{Handler: old.Handler(), n: &said}))
	defer slog.SetDefault(old)
	s, f, ctx := loggedIn(t)
	importanceWorld(f)
	f.KeptFails = "invalidArguments"
	for range 3 {
		if _, err := s.List(ctx, "2", mail.Filter(""), 0, 25); err != nil {
			t.Fatal(err)
		}
	}
	if said != 1 {
		t.Errorf("said %d times for one connection, want once", said)
	}
	// Another connection (the same account, another cookie): said again.
	tok := wrap(raw(mail.Token(ctx)), time.Now().Add(2*time.Hour))
	if _, err := s.List(mail.WithToken(ctx, tok), "2", mail.Filter(""), 0, 25); err != nil {
		t.Fatal(err)
	}
	if said != 2 {
		t.Errorf("said %d times for two connections, want twice", said)
	}
}

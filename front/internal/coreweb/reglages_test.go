// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// prefsStore is a core that has Preferences (the fake plays them with the calendars).
func prefsStore(t *testing.T, prefs map[string]any) (*Store, *fakeCore, context.Context) {
	t.Helper()
	s, f, ctx := loggedIn(t)
	withCalendars(f)
	f.Prefs = prefs
	forgetSession(s, ctx)
	return s, f, ctx
}

// Info tells the format of a new message and of a reply, read with the rest of what the login asks.
func TestInfoReadsTheFormats(t *testing.T) {
	s, f, ctx := prefsStore(t, map[string]any{"id": "singleton", "composeFormat": "text", "replyInOriginalFormat": false, "trustedSenders": []any{}})
	before := len(f.Seen)
	info, err := s.Info(ctx)
	if err != nil || !info.ComposeText || info.ReplyInOriginalFormat {
		t.Fatalf("%+v %v", info, err)
	}
	api := 0
	for _, x := range f.Seen[before:] {
		if _, ok := x.Body["methodCalls"]; ok {
			api++
		}
	}
	if api != 1 {
		t.Errorf("%d requests: the preferences are read with the rest", api)
	}
	// Defaults of the core: html, and a reply in the format of the message.
	s, _, ctx = prefsStore(t, map[string]any{"id": "singleton", "composeFormat": "html"})
	if info, err := s.Info(ctx); err != nil || info.ComposeText || !info.ReplyInOriginalFormat {
		t.Errorf("%+v %v", info, err)
	}
}

// A core without Preferences is not asked for them; one whose method fails leaves the defaults, and the login stays.
func TestInfoWithoutPreferencesOrWhenTheyFail(t *testing.T) {
	s, f, ctx := loggedIn(t)
	if _, err := s.Info(ctx); err != nil {
		t.Fatal(err)
	}
	if n := f.Called["Preferences/get"]; n != 0 {
		t.Errorf("not offered, and asked %d times", n)
	}
	s, f, ctx = prefsStore(t, map[string]any{"id": "singleton", "composeFormat": "text"})
	f.PrefsFail = true
	info, err := s.Info(ctx)
	if err != nil || info.ComposeText {
		t.Errorf("a get that fails leaves the defaults: %+v %v", info, err)
	}
}

func TestComposeFormatIsWrittenToThePreferences(t *testing.T) {
	s, f, ctx := prefsStore(t, map[string]any{"id": "singleton", "composeFormat": "html", "timeZone": "Europe/Paris"})
	if err := s.WriteComposeFormat(ctx, true); err != nil {
		t.Fatal(err)
	}
	if f.Prefs["composeFormat"] != "text" || f.Prefs["timeZone"] != "Europe/Paris" {
		t.Errorf("only the format changes: %v", f.Prefs)
	}
	if info, _ := s.Info(ctx); !info.ComposeText {
		t.Error("read again")
	}
	if err := s.WriteComposeFormat(ctx, false); err != nil || f.Prefs["composeFormat"] != "html" {
		t.Errorf("%v %v", err, f.Prefs)
	}
	// Nothing is sent when nothing changes.
	n := f.Called["Preferences/set"]
	if err := s.WriteComposeFormat(ctx, false); err != nil || f.Called["Preferences/set"] != n {
		t.Errorf("same format: %v, %d sets", err, f.Called["Preferences/set"]-n)
	}
	f.PrefsSetFails = true
	if err := s.WriteComposeFormat(ctx, true); !errors.Is(err, errNotSaved) {
		t.Errorf("a refusal of the core: %v", err)
	}
	s2, _, ctx2 := loggedIn(t)
	if err := s2.WriteComposeFormat(ctx2, true); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a core without preferences: %v", err)
	}
}

func TestOnlyTheFormatCardIsOffered(t *testing.T) {
	s, _, ctx := prefsStore(t, map[string]any{"id": "singleton"})
	for _, c := range mail.Cards {
		if got, want := s.SettingOffered(ctx, c), c == mail.CardCompose; got != want {
			t.Errorf("card %q offered = %v", c, got)
		}
	}
	s2, _, ctx2 := loggedIn(t)
	if s2.SettingOffered(ctx2, mail.CardCompose) {
		t.Error("without preferences, no card")
	}
}

func TestTrustedSendersAreTheCores(t *testing.T) {
	s, f, ctx := prefsStore(t, map[string]any{"id": "singleton", "trustedSenders": []any{"a@x.example", "y.example"}})
	l, err := s.TrustedSenders(ctx)
	if err != nil || !slices.Equal(l, []string{"a@x.example", "y.example"}) {
		t.Fatalf("%v %v", l, err)
	}
	p, err := s.ImagePolicy(ctx)
	if err != nil || p.Always || !slices.Equal(p.Trusted, l) {
		t.Fatalf("%+v %v", p, err)
	}
	// The session keeps the list: a second read asks nothing.
	n := f.Called["Preferences/get"]
	if _, err := s.ImagePolicy(ctx); err != nil || f.Called["Preferences/get"] != n {
		t.Errorf("read again: %v, %d → %d requests", err, n, f.Called["Preferences/get"])
	}
	if err := s.AddTrustedSender(ctx, "b@z.example"); err != nil {
		t.Fatal(err)
	}
	if got := f.Prefs["trustedSenders"]; !slices.Equal(toStrings(got), []string{"a@x.example", "y.example", "b@z.example"}) {
		t.Errorf("written whole: %v", got)
	}
	l, _ = s.TrustedSenders(ctx)
	if len(l) != 3 {
		t.Errorf("the write forgets the kept list: %v", l)
	}
	if err := s.RemoveTrustedSender(ctx, "y.example"); err != nil {
		t.Fatal(err)
	}
	if got := toStrings(f.Prefs["trustedSenders"]); !slices.Equal(got, []string{"a@x.example", "b@z.example"}) {
		t.Errorf("removed: %v", got)
	}
	// Another client changed the list: the session sees it once the kept list is old.
	f.Prefs["trustedSenders"] = []any{"c@w.example"}
	j, _, _ := s.jmapSession(ctx)
	j.trustedAt = j.trustedAt.Add(-trustedFor)
	if l, _ := s.TrustedSenders(ctx); !slices.Equal(l, []string{"c@w.example"}) {
		t.Errorf("an old list is read again: %v", l)
	}
	f.Prefs["trustedSenders"] = make([]any, 0)
	f.PrefsSetFails = true
	if err := s.AddTrustedSender(ctx, "d@v.example"); !errors.Is(err, errNotSaved) {
		t.Errorf("%v", err)
	}
	f.PrefsSetFails = false
	full := make([]any, 500)
	for i := range full {
		full[i] = "x" + strconv.Itoa(i) + ".example"
	}
	f.Prefs["trustedSenders"] = full
	if err := s.AddTrustedSender(ctx, "one-too-many.example"); !errors.Is(err, errTrustedFull) {
		t.Errorf("the 501st entry: %v", err)
	}
	if prefsRefusal(setRefusal{Type: "invalidProperties", Properties: []string{"trustedSenders"}}) != errTrustedInvalid ||
		prefsRefusal(setRefusal{Type: "forbidden"}) != mail.ErrRefused {
		t.Error("the type of the refusal says what to tell")
	}
	s2, _, ctx2 := loggedIn(t)
	if _, err := s2.TrustedSenders(ctx2); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("%v", err)
	}
}

func toStrings(v any) []string {
	var out []string
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		for _, e := range l {
			out = append(out, e.(string))
		}
	}
	return out
}

// A session that is gone is not « not offered »: the call to the store says it.
func TestSettingOfferedLeavesTheSessionToTheStore(t *testing.T) {
	s, _ := newStore(t)
	if !s.SettingOffered(context.Background(), mail.CardCompose) {
		t.Error("no session: offered, and the write finds the session missing")
	}
}

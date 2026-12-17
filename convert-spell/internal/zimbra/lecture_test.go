// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestMarkReadDelay(t *testing.T) {
	for in, want := range map[string]int{"": 0, "0": 0, "5": 5, " 12 ": 12, "-1": mail.MarkReadNever, "-7": mail.MarkReadNever,
		"99999": mail.MarkReadMax, "bientôt": 0} {
		s, f := mount(t, map[string]func(map[string]any) any{
			"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{prefMarkRead: in}}),
		})
		if n, err := s.MarkReadDelay(ctxSession); err != nil || n != want {
			t.Errorf("%q : %d %v", in, n, err)
		}
		if asked := f.last("GetPrefs").Body["pref"].([]any); len(asked) != 3 || asked[2].(map[string]any)["name"] != prefMarkRead {
			t.Errorf("préférences demandées : %v", asked)
		}
	}
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{})})
	if err := s.WriteMarkReadDelay(ctxSession, mail.MarkReadNever); err != nil {
		t.Fatal(err)
	}
	if got := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)[prefMarkRead]; got != "-1" {
		t.Errorf("écrit : %v", got)
	}
}

// What the reading pane asks at each conversation is read once a minute per session: the images,
// the trusted senders and the delay before read, in one GetPrefs. The front's own changes forget
// it, as does the end of the session; another session has its own.
func TestReadingPrefsKept(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetPrefs":    fixed(map[string]any{"_attrs": map[string]any{prefMarkRead: "5", prefTrustedSenders: "exemple.fr"}}),
		"ModifyPrefs": fixed(map[string]any{}), "EndSession": fixed(map[string]any{}),
	})
	asked := func() int {
		n := 0
		for _, name := range f.names() {
			if name == "GetPrefs" {
				n++
			}
		}
		return n
	}
	p, _ := s.ImagePolicy(ctxSession)
	p.Trusted[0] = "changé.invalid" // the caller's copy, not the one kept
	if n, _ := s.MarkReadDelay(ctxSession); n != 5 || asked() != 1 {
		t.Fatalf("délai %d, %d GetPrefs", n, asked())
	}
	if p, _ = s.ImagePolicy(ctxSession); p.Trusted[0] != "exemple.fr" || asked() != 1 {
		t.Errorf("gardé : %v, %d GetPrefs", p.Trusted, asked())
	}
	other := mail.WithToken(t.Context(), "autre-session")
	if _, _ = s.MarkReadDelay(other); asked() != 2 {
		t.Errorf("une autre session : %d GetPrefs", asked())
	}
	for i, write := range []func() error{
		func() error { return s.WriteMarkReadDelay(ctxSession, 0) },
		func() error { return s.WriteDisplayImages(ctxSession, true) },
		func() error { return s.AddTrustedSender(ctxSession, "a@exemple.fr") },
		func() error { return s.RemoveTrustedSender(ctxSession, "a@exemple.fr") },
		func() error { return s.Logout(t.Context(), mail.Token(ctxSession)) },
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
		before := asked()
		if _, _ = s.MarkReadDelay(ctxSession); asked() != before+1 {
			t.Errorf("écriture %d : rien n'est relu", i)
		}
	}
}

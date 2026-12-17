// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"
)

// The choice is kept in the mailbox metadata, section zwc:zcsng: read back, never written blank
// nor unknown; a section never written is no choice.
func TestClientChoice(t *testing.T) {
	for _, c := range []struct {
		answer any
		want   string
	}{
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng", "_attrs": map[string]any{"client": "classique"}}}}, "classique"},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng", "_attrs": map[string]any{"client": "ng"}}}}, "ng"},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng", "_attrs": map[string]any{"client": "autre"}}}}, ""},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:autre", "_attrs": map[string]any{"client": "ng"}}}}, ""},
		{map[string]any{}, ""},
		{newFault("mail.NO_SUCH_METADATA"), ""},
	} {
		s, f := mount(t, map[string]func(map[string]any) any{"GetMailboxMetadata": fixed(c.answer)})
		got, err := s.ClientChoice(ctxSession)
		if err != nil || got != c.want {
			t.Errorf("%v : %q %v", c.answer, got, err)
		}
		if asked := mustJSON(t, f.last("GetMailboxMetadata").Body["meta"]); asked != `{"section":"zwc:zcsng"}` {
			t.Errorf("demandé : %s", asked)
		}
	}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetMailboxMetadata": fixed(newFault("service.FAILURE"))})
	if _, err := s.ClientChoice(ctxSession); err == nil {
		t.Error("une autre panne se dit")
	}
	s, f := mount(t, map[string]func(map[string]any) any{"SetMailboxMetadata": fixed(map[string]any{})})
	if err := s.WriteClientChoice(ctxSession, "classique"); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("SetMailboxMetadata").Body["meta"]); got != `{"_attrs":{"client":"classique"},"section":"zwc:zcsng"}` {
		t.Errorf("écrit : %s", got)
	}
	before := len(f.names())
	for _, bad := range []string{"", "standard"} {
		if s.WriteClientChoice(ctxSession, bad) == nil {
			t.Errorf("%q écrit", bad)
		}
	}
	if len(f.names()) != before {
		t.Error("un choix inconnu ne part pas")
	}
}

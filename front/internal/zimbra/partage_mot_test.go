// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The account's note goes into the server's message, as Classic's « Ajouter une note au mail
// standard » (SendShareNotification notes); without one, the message is the server's alone.
func TestShareNote(t *testing.T) {
	notes := func(f *falseZimbra) (string, bool) {
		n, ok := f.last("SendShareNotification").Body["notes"].(map[string]any)
		if !ok {
			return "", false
		}
		v, _ := n["_content"].(string)
		return v, true
	}
	s, f := mount(t, map[string]func(map[string]any) any{"FolderAction": fixed(accessGranted), "SendShareNotification": fixed(map[string]any{})})
	if err := s.NotifyShare(ctxSession, "2", "rh@exemple.test", mail.ShareNew, "Bonjour,\nvoici l'agenda."); err != nil {
		t.Fatal(err)
	}
	if n := f.last("SendShareNotification").Body; n["item"].(map[string]any)["id"] != "2" || n["e"].([]any)[0].(map[string]any)["a"] != "rh@exemple.test" ||
		n["action"] != nil {
		t.Errorf("avis : %v", n)
	}
	if v, ok := notes(f); !ok || v != "Bonjour,\nvoici l'agenda." {
		t.Errorf("partage : %q %v", v, ok)
	}
	if err := s.NotifyShare(ctxSession, "2", "rh@exemple.test", mail.ShareNew, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := notes(f); ok {
		t.Error("sans note, aucun champ notes")
	}
	s, f = mount(t, map[string]func(map[string]any) any{"FolderAction": fixed(map[string]any{"action": map[string]any{"zid": "x@ailleurs.test"}}),
		"SendShareNotification": fixed(map[string]any{})})
	if err := s.ShareExternal(ctxSession, "257", "x@ailleurs.test", "Pour le projet."); err != nil {
		t.Fatal(err)
	}
	if v, ok := notes(f); !ok || v != "Pour le projet." {
		t.Errorf("extérieur : %q %v", v, ok)
	}
}

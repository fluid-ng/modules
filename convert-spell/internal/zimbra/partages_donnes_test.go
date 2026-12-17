// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"reflect"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The whole tree in one GetFolder, with the grantees' names; each folder's grants, typed; a
// grant whose account is gone has no name left; a mounted share's grants are not the account's.
func TestSharesGiven(t *testing.T) {
	grant := func(gt, d, zid, perm string) map[string]any {
		g := map[string]any{"gt": gt, "zid": zid, "perm": perm}
		if d != "" {
			g["d"] = d
		}
		return g
	}
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT", "folder": []any{
			map[string]any{"id": "2", "name": "Inbox", "acl": map[string]any{"grant": []any{grant("usr", "a@exemple.fr", "zid-a", "rwidx"), grant("grp", "", "zid-parti", "r")}},
				"folder": []any{map[string]any{"id": "260", "name": "Clients", "acl": map[string]any{"grant": []any{grant("guest", "b@ailleurs.invalid", "b@ailleurs.invalid", "r")}}}}},
			map[string]any{"id": "10", "name": "Calendar", "acl": map[string]any{"grant": []any{grant("pub", "", "99999999-9999-9999-9999-999999999999", "r")}}},
			map[string]any{"id": "7", "name": "Contacts"},
		}, "link": []any{map[string]any{"id": "300", "name": "Partagé", "acl": map[string]any{"grant": []any{grant("usr", "c@exemple.fr", "zid-c", "r")}}}}}}}),
		"SendShareNotification": fixed(map[string]any{}),
	})
	got, err := s.SharesGiven(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]mail.Access{
		"2":   {{Name: "a@exemple.fr", ID: "zid-a", Rights: "rwidx", Type: "usr"}, {Name: "zid-parti", ID: "zid-parti", Rights: "r", Type: "grp", Gone: true}},
		"260": {{Name: "b@ailleurs.invalid", ID: "b@ailleurs.invalid", Rights: "r", External: true, Type: "guest"}},
		"10":  {{Name: "99999999-9999-9999-9999-999999999999", ID: "99999999-9999-9999-9999-999999999999", Rights: "r", Type: "pub"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	if q := f.last("GetFolder"); q.Body["needGranteeName"] != float64(1) || q.Body["folder"] != nil || q.Body["view"] != nil {
		t.Errorf("demande : %v", q.Body)
	}
	// The revoke notice: the server writes it, the grant gone; the word goes with it.
	if err := s.NotifyShare(ctxSession, "2", "a@exemple.fr", mail.ShareRevoke, "Fini."); err != nil {
		t.Fatal(err)
	}
	q := f.last("SendShareNotification").Body
	if q["action"] != "revoke" || q["item"].(map[string]any)["id"] != "2" || q["e"].([]any)[0].(map[string]any)["a"] != "a@exemple.fr" || q["notes"].(map[string]any)["_content"] != "Fini." {
		t.Errorf("retrait : %v", q)
	}
	// Sent again: the share's own message, no action, no word.
	_ = s.NotifyShare(ctxSession, "260", "b@ailleurs.invalid", mail.ShareNew, "")
	if q = f.last("SendShareNotification").Body; q["action"] != nil || q["notes"] != nil || q["item"].(map[string]any)["id"] != "260" {
		t.Errorf("renvoi : %v", q)
	}
	// Edited: the action says so; the rights, given again to the same grantee.
	_ = s.NotifyShare(ctxSession, "2", "a@exemple.fr", mail.ShareEdit, "")
	if q = f.last("SendShareNotification").Body; q["action"] != "edit" {
		t.Errorf("modification : %v", q)
	}
	f.responses["FolderAction"] = fixed(map[string]any{"action": map[string]any{"id": "2", "op": "grant"}})
	if err := s.ChangeRights(ctxSession, "2", mail.Access{Name: "a@exemple.fr", ID: "zid-a", Type: "usr"}, "rwidxa"); err != nil {
		t.Fatal(err)
	}
	g := f.last("FolderAction").Body["action"].(map[string]any)
	if g["op"] != "grant" || g["id"] != "2" || !reflect.DeepEqual(g["grant"], map[string]any{"gt": "usr", "zid": "zid-a", "d": "a@exemple.fr", "perm": "rwidxa"}) {
		t.Errorf("droits : %v", g)
	}
	// Access, for one folder, reads the same way.
	f.responses["GetFolder"] = fixed(map[string]any{"folder": []any{map[string]any{"id": "2", "acl": map[string]any{"grant": []any{grant("grp", "", "zid-parti", "r")}}}}})
	if l, err := s.Access(ctxSession, "2"); err != nil || len(l) != 1 || !l[0].Gone || l[0].Type != "grp" {
		t.Errorf("accès : %+v %v", l, err)
	}
	f.responses["GetFolder"] = fixed(newFault("service.FAILURE"))
	if _, err := s.SharesGiven(ctxSession); err == nil {
		t.Error("le refus du serveur se perd")
	}
}

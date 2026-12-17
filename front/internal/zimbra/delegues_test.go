// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// As Classic: GetRights gives one ace per right and grantee, grouped by address; GrantRights and
// RevokeRights carry a user ace per right; an unknown grantee is named.
func TestDelegates(t *testing.T) {
	var asked map[string]any
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetRights": func(body map[string]any) any {
			asked = body
			return map[string]any{"ace": []any{
				map[string]any{"gt": "usr", "zid": "z2", "d": "zoe@exemple.fr", "right": "sendOnBehalfOf"},
				map[string]any{"gt": "usr", "zid": "z1", "d": "marc@exemple.fr", "right": "sendAs"},
				map[string]any{"gt": "usr", "zid": "z1", "d": "Marc@exemple.fr", "right": "sendOnBehalfOf"},
				map[string]any{"gt": "usr", "right": "sendAs"},
			}}
		},
	})
	l, err := s.Delegates(ctxSession)
	want := []mail.Delegate{{Address: "marc@exemple.fr", As: true, OnBehalf: true}, {Address: "zoe@exemple.fr", OnBehalf: true}}
	if err != nil || !slices.Equal(l, want) {
		t.Errorf("liste : %+v %v", l, err)
	}
	if aces := asked["ace"].([]any); len(aces) != 2 || aces[0].(map[string]any)["right"] != "sendAs" || aces[1].(map[string]any)["right"] != "sendOnBehalfOf" {
		t.Errorf("demande : %v", asked)
	}
	var granted, revoked map[string]any
	f.responses["GrantRights"] = func(body map[string]any) any { granted = body; return map[string]any{} }
	f.responses["RevokeRights"] = func(body map[string]any) any { revoked = body; return map[string]any{} }
	if err := s.GrantSend(ctxSession, mail.Delegate{Address: "marc@exemple.fr", As: true, OnBehalf: true}); err != nil {
		t.Fatal(err)
	}
	if aces := granted["ace"].([]any); len(aces) != 2 || aces[0].(map[string]any)["gt"] != "usr" || aces[0].(map[string]any)["d"] != "marc@exemple.fr" ||
		aces[0].(map[string]any)["right"] != "sendAs" || aces[1].(map[string]any)["right"] != "sendOnBehalfOf" || granted["_jsns"] != "urn:zimbraAccount" {
		t.Errorf("don : %v", granted)
	}
	if err := s.RevokeSend(ctxSession, mail.Delegate{Address: "marc@exemple.fr", OnBehalf: true}); err != nil {
		t.Fatal(err)
	}
	if aces := revoked["ace"].([]any); len(aces) != 1 || aces[0].(map[string]any)["right"] != "sendOnBehalfOf" {
		t.Errorf("retrait : %v", revoked)
	}
	f.responses["GrantRights"] = fixed(newFault("account.NO_SUCH_ACCOUNT"))
	if err := s.GrantSend(ctxSession, mail.Delegate{Address: "x@ailleurs.invalid", As: true}); !errors.Is(err, mail.ErrNoSuchAccount) {
		t.Errorf("inconnu : %v", err)
	}
	f.responses["RevokeRights"] = fixed(newFault("service.FAILURE"))
	if err := s.RevokeSend(ctxSession, mail.Delegate{Address: "x@exemple.fr", As: true}); err == nil || errors.Is(err, mail.ErrNoSuchAccount) {
		t.Errorf("autre panne : %v", err)
	}
}

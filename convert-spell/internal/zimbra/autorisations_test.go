// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// As Classic's ZmAccessControlList: GetRights for both rights, an ace per right and grantee; then
// GrantRights before RevokeRights, those two rights only; an unknown grantee named as such.
func TestCalendarRightsZimbra(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetRights": fixed(map[string]any{"ace": []any{
			map[string]any{"right": "viewFreeBusy", "gt": "dom", "d": "exemple.test", "zid": "d1"},
			map[string]any{"right": "viewFreeBusy", "gt": "pub", "deny": true},
			map[string]any{"right": "invite", "gt": "usr", "d": "a@exemple.test", "zid": "u1"},
			map[string]any{"right": "sendAs", "gt": "usr", "d": "b@exemple.test"}}}),
		"GrantRights": fixed(map[string]any{}), "RevokeRights": fixed(map[string]any{})})
	got, err := s.CalendarRights(ctxSession)
	want := []mail.ACE{{Right: "viewFreeBusy", Type: "dom", Grantee: "exemple.test"}, {Right: "viewFreeBusy", Type: "pub", Deny: true},
		{Right: "invite", Type: "usr", Grantee: "a@exemple.test"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	if asked := mustJSON(t, f.last("GetRights").Body["ace"]); asked != `[{"right":"viewFreeBusy"},{"right":"invite"}]` {
		t.Errorf("demandés : %s", asked)
	}
	before := len(f.names())
	grant := []mail.ACE{{Right: "viewFreeBusy", Type: "usr", Grantee: "c@exemple.test"}, {Right: "invite", Type: "all", Deny: true}}
	revoke := []mail.ACE{{Right: "viewFreeBusy", Type: "dom", Grantee: "exemple.test"}}
	if err := s.WriteRights(ctxSession, grant, revoke); err != nil {
		t.Fatal(err)
	}
	if calls := f.names()[before:]; !slices.Equal(calls, []string{"GrantRights", "RevokeRights"}) {
		t.Errorf("ordre : %v", calls)
	}
	if g := mustJSON(t, f.last("GrantRights").Body["ace"]); g != `[{"d":"c@exemple.test","gt":"usr","right":"viewFreeBusy"},{"deny":1,"gt":"all","right":"invite"}]` {
		t.Errorf("accordés : %s", g)
	}
	if r := mustJSON(t, f.last("RevokeRights").Body["ace"]); r != `[{"d":"exemple.test","gt":"dom","right":"viewFreeBusy"}]` {
		t.Errorf("retirés : %s", r)
	}
	// Nothing to write, nothing sent; another right, refused before anything.
	before = len(f.names())
	if err := s.WriteRights(ctxSession, nil, nil); err != nil || len(f.names()) != before {
		t.Errorf("rien : %v %v", err, f.names()[before:])
	}
	for _, l := range [][]mail.ACE{{{Right: "sendAs", Type: "usr", Grantee: "x@exemple.test"}}, {{Right: "loginAs", Type: "pub"}}} {
		if err := s.WriteRights(ctxSession, nil, l); err == nil {
			t.Errorf("%+v accepté", l)
		}
		if err := s.WriteRights(ctxSession, l, nil); err == nil {
			t.Errorf("%+v accepté", l)
		}
	}
	if len(f.names()) != before {
		t.Errorf("un refus a écrit : %v", f.names()[before:])
	}
}

// A list named, written as an account: refused as such, it is granted as a list (grp), each one
// named alone, then the rest; an address that is neither is no account, nothing granted after it.
func TestCalendarRightsList(t *testing.T) {
	lists := map[string]bool{"liste@exemple.test": true}
	s, f := mount(t, map[string]func(map[string]any) any{"GrantRights": func(body map[string]any) any {
		for _, a := range body["ace"].([]any) {
			ace := a.(map[string]any)
			d, _ := ace["d"].(string)
			switch {
			case ace["gt"] == "usr" && (lists[d] || strings.HasPrefix(d, "inconnu")):
				return newFault("account.NO_SUCH_ACCOUNT")
			case ace["gt"] == "grp" && !lists[d]:
				return newFault("account.NO_SUCH_DISTRIBUTION_LIST")
			}
		}
		return map[string]any{}
	}})
	grant := []mail.ACE{{Right: "viewFreeBusy", Type: "usr", Grantee: "a@exemple.test"}, {Right: "viewFreeBusy", Type: "usr", Grantee: "liste@exemple.test"},
		{Right: "viewFreeBusy", Type: "pub", Deny: true}, {Right: "invite", Type: "pub", Deny: true}}
	if err := s.WriteRights(ctxSession, grant, nil); err != nil {
		t.Fatal(err)
	}
	var sent []string
	for _, q := range f.queries {
		sent = append(sent, mustJSON(t, q.Body["ace"]))
	}
	want := []string{`[{"d":"a@exemple.test","gt":"usr","right":"viewFreeBusy"},{"d":"liste@exemple.test","gt":"usr","right":"viewFreeBusy"},{"deny":1,"gt":"pub","right":"viewFreeBusy"},{"deny":1,"gt":"pub","right":"invite"}]`,
		`[{"d":"a@exemple.test","gt":"usr","right":"viewFreeBusy"}]`, `[{"d":"liste@exemple.test","gt":"usr","right":"viewFreeBusy"}]`,
		`[{"d":"liste@exemple.test","gt":"grp","right":"viewFreeBusy"}]`, `[{"deny":1,"gt":"pub","right":"viewFreeBusy"},{"deny":1,"gt":"pub","right":"invite"}]`}
	if !slices.Equal(sent, want) {
		t.Errorf("envoyés :\n%s", strings.Join(sent, "\n"))
	}
	if grant[1].Type != "usr" {
		t.Error("la demande changée")
	}
	before := len(f.queries)
	err := s.WriteRights(ctxSession, []mail.ACE{{Right: "viewFreeBusy", Type: "usr", Grantee: "inconnu@exemple.test"}, {Right: "viewFreeBusy", Type: "pub", Deny: true}}, nil)
	if !errors.Is(err, mail.ErrNoSuchAccount) || len(f.queries)-before != 3 {
		t.Errorf("inconnue : %v, %d requêtes", err, len(f.queries)-before)
	}
	before = len(f.queries)
	if err := s.WriteRights(ctxSession, grant[1:2], nil); err != nil || len(f.queries)-before != 3 {
		t.Errorf("une liste seule : %v, %d requêtes", err, len(f.queries)-before)
	}
	// Another refusal stops there, said as such.
	s, _ = mount(t, map[string]func(map[string]any) any{"GrantRights": func(body map[string]any) any {
		l := body["ace"].([]any)
		usr := l[0].(map[string]any)["gt"] == "usr"
		switch {
		case usr && len(l) > 1:
			return newFault("account.NO_SUCH_ACCOUNT")
		case usr:
			return newFault("service.PERM_DENIED")
		}
		return map[string]any{}
	}})
	if err := s.WriteRights(ctxSession, grant, nil); err == nil || errors.Is(err, mail.ErrNoSuchAccount) {
		t.Errorf("refus : %v", err)
	}
}

// The server's « no such account » on a grantee named.
func TestCalendarRightsUnknown(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GrantRights": func(map[string]any) any { return newFault("account.NO_SUCH_ACCOUNT") }})
	err := s.WriteRights(ctxSession, []mail.ACE{{Right: "viewFreeBusy", Type: "usr", Grantee: "x@ailleurs.invalid"}}, []mail.ACE{{Right: "viewFreeBusy", Type: "all"}})
	if !errors.Is(err, mail.ErrNoSuchAccount) {
		t.Errorf("%v", err)
	}
	// On a revoke, nothing was typed: a failure like another.
	s, _ = mount(t, map[string]func(map[string]any) any{"GrantRights": fixed(map[string]any{}), "RevokeRights": func(map[string]any) any { return newFault("account.NO_SUCH_ACCOUNT") }})
	err = s.WriteRights(ctxSession, []mail.ACE{{Right: "viewFreeBusy", Type: "all"}}, []mail.ACE{{Right: "viewFreeBusy", Type: "usr", Grantee: "parti@exemple.test"}})
	if err == nil || errors.Is(err, mail.ErrNoSuchAccount) {
		t.Errorf("retrait : %v", err)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The four preferences in one GetPrefs, the values the account gets; nothing set is added by
// itself and refused inside only, as the class of service's defaults; the mail's forwarding with.
func TestInvitationsRead(t *testing.T) {
	info := fixed(map[string]any{"name": "moi@exemple.fr", "attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureMailForwardingEnabled": "TRUE"}}})
	for _, c := range []struct {
		prefs   map[string]any
		autoAdd bool
		denied  bool
		targets string
		forward []string
	}{
		{map[string]any{}, true, false, mail.DeniedInternal, nil},
		{map[string]any{prefAutoAddInvites: "FALSE", prefDeniedReply: "TRUE", prefDeniedTargets: "sameDomain", prefForwardInvites: "a@exemple.fr"},
			false, true, mail.DeniedSameDomain, []string{"a@exemple.fr"}},
		{map[string]any{prefAutoAddInvites: "TRUE", prefDeniedTargets: "all", prefForwardInvites: []any{"a@exemple.fr", "b@ailleurs.invalid"}},
			true, false, mail.DeniedAll, []string{"a@exemple.fr", "b@ailleurs.invalid"}},
		{map[string]any{prefDeniedTargets: "partout"}, true, false, mail.DeniedInternal, nil},
	} {
		s, f := mount(t, map[string]func(map[string]any) any{"GetInfo": info, "GetPrefs": fixed(map[string]any{"_attrs": c.prefs})})
		i, err := s.Invitations(ctxSession)
		if err != nil || i.AutoAdd != c.autoAdd || i.DeniedReply != c.denied || i.DeniedTargets != c.targets || !slices.Equal(i.ForwardTo, c.forward) ||
			!i.Forwarding.Enabled || !slices.Equal(i.Forwarding.Own, []string{"moi@exemple.fr"}) {
			t.Errorf("%v : %+v %v", c.prefs, i, err)
		}
		if asked := mustJSON(t, f.last("GetPrefs").Body["pref"]); asked != `[{"name":"zimbraPrefCalendarAutoAddInvites"},{"name":"zimbraPrefCalendarSendInviteDeniedAutoReply"},`+
			`{"name":"zimbraPrefCalendarAllowedTargetsForInviteDeniedAutoReply"},{"name":"zimbraPrefCalendarForwardInvitesTo"}]` {
			t.Errorf("demandées : %s", asked)
		}
	}
}

// Written: the three the account chooses, never whom the refusal may go to; the copies as several
// values, none as an empty one.
func TestInvitationsWrite(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{})})
	i := mail.Invitations{AutoAdd: false, DeniedReply: true, DeniedTargets: mail.DeniedAll, ForwardTo: []string{"a@exemple.fr", "b@exemple.fr"}}
	if err := s.WriteInvitations(ctxSession, i); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("ModifyPrefs").Body["_attrs"]); got != `{"zimbraPrefCalendarAutoAddInvites":"FALSE","zimbraPrefCalendarForwardInvitesTo":["a@exemple.fr","b@exemple.fr"],`+
		`"zimbraPrefCalendarSendInviteDeniedAutoReply":"TRUE"}` {
		t.Errorf("écrit : %s", got)
	}
	i.AutoAdd, i.DeniedReply, i.ForwardTo = true, false, nil
	if err := s.WriteInvitations(ctxSession, i); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("ModifyPrefs").Body["_attrs"]); got != `{"zimbraPrefCalendarAutoAddInvites":"TRUE","zimbraPrefCalendarForwardInvitesTo":"",`+
		`"zimbraPrefCalendarSendInviteDeniedAutoReply":"FALSE"}` {
		t.Errorf("vidé : %s", got)
	}
}

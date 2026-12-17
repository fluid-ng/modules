// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's requests for distribution lists, and their answers read back.
func TestDistributionLists(t *testing.T) {
	var actions []map[string]any
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetAccountDistributionLists": fixed(map[string]any{"dl": []any{
			map[string]any{"name": "remplacements@exemple.fr", "d": "Remplacements", "isOwner": true, "isMember": "1",
				"_attrs": map[string]any{"zimbraDistributionListSubscriptionPolicy": "APPROVAL", "zimbraDistributionListUnsubscriptionPolicy": "accept", "description": "Les remplaçants."}},
			map[string]any{"name": "direction@exemple.fr", "isMember": true, "_attrs": map[string]any{"zimbraHideInGal": "TRUE", "displayName": "Direction"}},
			map[string]any{"name": "sans-nom@exemple.fr"},
		}}),
		"GetDistributionList":        fixed(map[string]any{"dl": []any{map[string]any{"name": "direction@exemple.fr", "isMember": 1, "_attrs": map[string]any{"zimbraDistributionListSubscriptionPolicy": "REJECT"}}}}),
		"GetDistributionListMembers": fixed(map[string]any{"dlm": []any{map[string]any{"_content": "a@exemple.fr"}, map[string]any{"_content": "b@exemple.fr"}}, "more": true}),
		"SubscribeDistributionList":  fixed(map[string]any{"status": "awaiting_approval"}),
		"DistributionListAction": func(b map[string]any) any {
			actions = append(actions, b)
			return map[string]any{}
		},
	})
	got, err := s.DistributionLists(ctxSession)
	want := []mail.DistributionList{
		{Address: "remplacements@exemple.fr", Name: "Remplacements", Description: "Les remplaçants.", Owner: true, Member: true, Subscribe: "APPROVAL", Unsubscribe: "ACCEPT"},
		{Address: "direction@exemple.fr", Name: "Direction", Member: true, HiddenInGal: true},
		{Address: "sans-nom@exemple.fr", Name: "sans-nom@exemple.fr"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	if q := f.last("GetAccountDistributionLists").Body; q["_jsns"] != "urn:zimbraAccount" || q["ownerOf"] != float64(1) || q["memberOf"] != "directOnly" || q["attrs"] != attrsList {
		t.Errorf("demande : %v", q)
	}
	l, err := s.DistributionList(ctxSession, "direction@exemple.fr")
	if err != nil || l.Subscribe != mail.PolicyReject || !l.Member {
		t.Errorf("liste : %+v %v", l, err)
	}
	if q := f.last("GetDistributionList").Body; !reflect.DeepEqual(q["dl"], map[string]any{"by": "name", "_content": "direction@exemple.fr"}) {
		t.Errorf("demande de la liste : %v", q)
	}
	members, more, err := s.ListMembers(ctxSession, "direction@exemple.fr", 0, 200)
	if err != nil || !slices.Equal(members, []string{"a@exemple.fr", "b@exemple.fr"}) || !more {
		t.Errorf("membres : %v %v %v", members, more, err)
	}
	if q := f.last("GetDistributionListMembers").Body; q["limit"] != float64(200) || q["offset"] != float64(0) || q["dl"].(map[string]any)["_content"] != "direction@exemple.fr" {
		t.Errorf("demande des membres : %v", q)
	}
	if status, err := s.Subscribe(ctxSession, "direction@exemple.fr", true); err != nil || status != mail.AwaitingApproval || f.last("SubscribeDistributionList").Body["op"] != "subscribe" {
		t.Errorf("abonnement : %q %v", status, err)
	}
	_, _ = s.Subscribe(ctxSession, "direction@exemple.fr", false)
	if f.last("SubscribeDistributionList").Body["op"] != "unsubscribe" {
		t.Error("désabonnement")
	}
	if err := s.ChangeMembers(ctxSession, "remplacements@exemple.fr", []string{"c@exemple.fr", "d@exemple.fr"}, []string{"a@exemple.fr"}); err != nil || len(actions) != 2 {
		t.Fatalf("membres changés : %v %d", err, len(actions))
	}
	add, del := actions[0]["action"].(map[string]any), actions[1]["action"].(map[string]any)
	if add["op"] != "addMembers" || len(add["dlm"].([]any)) != 2 || del["op"] != "removeMembers" || del["dlm"].([]any)[0].(map[string]any)["_content"] != "a@exemple.fr" {
		t.Errorf("actions : %v", actions)
	}
	if err := s.ChangeMembers(ctxSession, "remplacements@exemple.fr", nil, []string{"a@exemple.fr"}); err != nil || len(actions) != 3 {
		t.Errorf("retrait seul : %v %d", err, len(actions))
	}
	// The server's refusals.
	f.responses["GetDistributionList"] = fixed(namedFault{"account.NO_SUCH_DISTRIBUTION_LIST", "no such list"})
	if _, err := s.DistributionList(ctxSession, "x@exemple.fr"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("liste inconnue : %v", err)
	}
	f.responses["GetDistributionList"] = fixed(map[string]any{})
	if _, err := s.DistributionList(ctxSession, "x@exemple.fr"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("réponse vide : %v", err)
	}
	f.responses["GetDistributionListMembers"] = fixed(newFault("service.PERM_DENIED"))
	if _, _, err := s.ListMembers(ctxSession, "x@exemple.fr", 0, 10); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("membres cachés : %v", err)
	}
	f.responses["SubscribeDistributionList"] = fixed(newFault("service.PERM_DENIED"))
	if _, err := s.Subscribe(ctxSession, "x@exemple.fr", true); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("abonnement refusé : %v", err)
	}
	f.responses["DistributionListAction"] = fixed(namedFault{"account.NO_SUCH_ACCOUNT", "no such account"})
	if err := s.ChangeMembers(ctxSession, "x@exemple.fr", []string{"y@exemple.fr"}, nil); !errors.Is(err, mail.ErrUnknown) {
		t.Errorf("adresse inconnue : %v", err)
	}
	f.responses["GetAccountDistributionLists"] = fixed(newFault("service.FAILURE"))
	if _, err := s.DistributionLists(ctxSession); err == nil {
		t.Error("le refus se perd")
	}
}

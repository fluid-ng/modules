// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"
)

// One GetInfo: the feature, a bound given and one missing (the server's default), the account and
// its aliases, the addresses apart by commas.
func TestForwardingRead(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetInfo": fixed(map[string]any{"name": "moi@exemple.fr",
			"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureMailForwardingEnabled": "TRUE", "zimbraMailForwardingAddressMaxNumAddrs": "3",
				"zimbraMailAlias": []any{"alias@exemple.fr"}}},
			"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefMailForwardingAddress": "a@x.fr, b@x.fr", "zimbraPrefMailLocalDeliveryDisabled": "TRUE"}}}),
	})
	f, err := s.Forwarding(ctxSession)
	if err != nil || !f.Enabled || !f.NoLocalCopy || f.MaxAddrs != 3 || f.MaxLength != 4096 || !slices.Equal(f.Addresses, []string{"a@x.fr", "b@x.fr"}) ||
		!slices.Equal(f.Own, []string{"moi@exemple.fr", "alias@exemple.fr"}) {
		t.Errorf("%+v %v", f, err)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"name": "moi@exemple.fr"})})
	if f, err := s.Forwarding(ctxSession); err != nil || f.Enabled || len(f.Addresses) != 0 {
		t.Errorf("sans la fonction : %+v %v", f, err)
	}
}

func TestForwardingWrite(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{}), "GetInfo": fixed(map[string]any{})})
	if err := s.WriteForwarding(ctxSession, []string{"a@x.fr", "b@x.fr"}, true); err != nil {
		t.Fatal(err)
	}
	attrs := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
	if attrs["zimbraPrefMailForwardingAddress"] != "a@x.fr,b@x.fr" || attrs["zimbraPrefMailLocalDeliveryDisabled"] != "TRUE" {
		t.Errorf("%v", attrs)
	}
	if err := s.WriteForwarding(ctxSession, nil, false); err != nil {
		t.Fatal(err)
	}
	if attrs = f.last("ModifyPrefs").Body["_attrs"].(map[string]any); attrs["zimbraPrefMailForwardingAddress"] != "" || attrs["zimbraPrefMailLocalDeliveryDisabled"] != "FALSE" {
		t.Errorf("arrêt : %v", attrs)
	}
	// The copy kept here alone: the address is not written.
	if err := s.KeepLocalCopy(ctxSession); err != nil {
		t.Fatal(err)
	}
	if attrs = f.last("ModifyPrefs").Body["_attrs"].(map[string]any); len(attrs) != 1 || attrs["zimbraPrefMailLocalDeliveryDisabled"] != "FALSE" {
		t.Errorf("copie seule : %v", attrs)
	}
}

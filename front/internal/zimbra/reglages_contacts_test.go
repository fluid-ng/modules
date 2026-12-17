// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestContactPrefs(t *testing.T) {
	features := map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureGalEnabled": "TRUE",
		"zimbraFeatureGalAutoCompleteEnabled": "TRUE", "zimbraFeatureSharingEnabled": "TRUE"}}}
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetInfo": fixed(features),
		"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefAutoAddAddressEnabled": "TRUE",
			"zimbraPrefGalAutoCompleteEnabled": "TRUE", "zimbraPrefSharedAddrBookAutoCompleteEnabled": "TRUE"}}),
		"ModifyPrefs": fixed(map[string]any{}),
	})
	p, err := s.ContactPrefs(ctxSession)
	if err != nil || p != (mail.ContactPrefs{AutoAdd: true, Gal: true, GalOffered: true, Shared: true, SharedOffered: true}) {
		t.Errorf("%v %+v", err, p)
	}
	var names []any
	for _, n := range f.last("GetPrefs").Body["pref"].([]any) {
		names = append(names, n.(map[string]any)["name"])
	}
	if len(names) != 3 || names[0] != "zimbraPrefAutoAddAddressEnabled" || names[1] != "zimbraPrefGalAutoCompleteEnabled" ||
		names[2] != "zimbraPrefSharedAddrBookAutoCompleteEnabled" {
		t.Errorf("%v", names)
	}
	if b := f.last("GetInfo").Body; b["sections"] != "attrs" {
		t.Errorf("%v", b)
	}
	for _, v := range []bool{false, true} {
		if err := s.WriteContactPrefs(ctxSession, mail.ContactPrefs{AutoAdd: v, Gal: !v, GalOffered: true, Shared: v, SharedOffered: true}); err != nil {
			t.Fatal(err)
		}
		yes := map[bool]string{true: "TRUE", false: "FALSE"}
		if a := f.last("ModifyPrefs").Body["_attrs"].(map[string]any); len(a) != 3 || a["zimbraPrefAutoAddAddressEnabled"] != yes[v] ||
			a["zimbraPrefGalAutoCompleteEnabled"] != yes[!v] || a["zimbraPrefSharedAddrBookAutoCompleteEnabled"] != yes[v] {
			t.Errorf("%v : %v", v, a)
		}
	}
	// Not offered, never written: the server keeps what it holds.
	for _, p := range []mail.ContactPrefs{{Gal: true, Shared: true, SharedOffered: true}, {Gal: true, GalOffered: true, Shared: true}} {
		if err := s.WriteContactPrefs(ctxSession, p); err != nil {
			t.Fatal(err)
		}
		a := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
		if _, ok := a["zimbraPrefGalAutoCompleteEnabled"]; ok != p.GalOffered || len(a) != 2 {
			t.Errorf("%+v : %v", p, a)
		}
		if _, ok := a["zimbraPrefSharedAddrBookAutoCompleteEnabled"]; ok != p.SharedOffered {
			t.Errorf("%+v : %v", p, a)
		}
	}
	// Each read from its own name.
	for _, c := range []mail.ContactPrefs{{Gal: true}, {Shared: true}, {AutoAdd: true}} {
		yes := map[bool]string{true: "TRUE", false: "FALSE"}
		s, _ = mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(features), "GetPrefs": fixed(map[string]any{"_attrs": map[string]any{
			"zimbraPrefAutoAddAddressEnabled": yes[c.AutoAdd], "zimbraPrefGalAutoCompleteEnabled": yes[c.Gal], "zimbraPrefSharedAddrBookAutoCompleteEnabled": yes[c.Shared]}})})
		c.GalOffered, c.SharedOffered = true, true
		if p, err := s.ContactPrefs(ctxSession); err != nil || p != c {
			t.Errorf("%+v : %v %+v", c, err, p)
		}
	}
	// FALSE, or unset as the server may leave it: off, Classic's default.
	for _, attrs := range []map[string]any{{"zimbraPrefAutoAddAddressEnabled": "FALSE", "zimbraPrefGalAutoCompleteEnabled": "FALSE",
		"zimbraPrefSharedAddrBookAutoCompleteEnabled": "FALSE"}, {}} {
		s, _ = mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(features), "GetPrefs": fixed(map[string]any{"_attrs": attrs})})
		if p, err := s.ContactPrefs(ctxSession); err != nil || p.AutoAdd || p.Gal || p.Shared {
			t.Errorf("%v : %v %+v", attrs, err, p)
		}
	}
	// What the class of service offers, unset taking Classic's defaults (ZmSettings.js): the
	// directory and sharing on, the directory's completion off.
	for _, c := range []struct {
		attrs       map[string]any
		gal, shared bool
	}{
		{map[string]any{"zimbraFeatureGalEnabled": "TRUE", "zimbraFeatureGalAutoCompleteEnabled": "TRUE", "zimbraFeatureSharingEnabled": "TRUE"}, true, true},
		{map[string]any{"zimbraFeatureGalAutoCompleteEnabled": "TRUE"}, true, true},
		{map[string]any{"zimbraFeatureGalEnabled": "FALSE", "zimbraFeatureGalAutoCompleteEnabled": "TRUE"}, false, true},
		{map[string]any{"zimbraFeatureGalEnabled": "TRUE", "zimbraFeatureGalAutoCompleteEnabled": "FALSE"}, false, true},
		{map[string]any{"zimbraFeatureGalEnabled": "TRUE"}, false, true},
		{map[string]any{"zimbraFeatureGalAutoCompleteEnabled": "TRUE", "zimbraFeatureSharingEnabled": "FALSE"}, true, false},
	} {
		s, _ = mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": c.attrs}}),
			"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{}})})
		if p, err := s.ContactPrefs(ctxSession); err != nil || p.GalOffered != c.gal || p.SharedOffered != c.shared {
			t.Errorf("%v : %v %+v", c.attrs, err, p)
		}
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"
)

// The reminder is Classic's zimlet: on without its property, off when the property says false or
// when the zimlet is disabled in the preferences.
func TestAttachmentReminderRead(t *testing.T) {
	prop := func(v string) map[string]any {
		return map[string]any{"prop": []any{
			map[string]any{"zimlet": "com_zimbra_other", "name": propAttachmentAlertOn, "_content": "false"},
			map[string]any{"zimlet": zimletAttachmentAlert, "name": propAttachmentAlertOn, "_content": v}}}
	}
	for _, c := range []struct {
		props    any
		disabled any
		on       bool
	}{
		{map[string]any{}, nil, true},
		{prop("true"), nil, true},
		{prop("false"), nil, false},
		{prop("FALSE"), nil, false},
		{prop("true"), zimletAttachmentAlert, false},
		{prop("true"), []any{"com_zimbra_date", zimletAttachmentAlert}, false},
		{map[string]any{}, "com_zimbra_date", true},
	} {
		prefs := map[string]any{}
		if c.disabled != nil {
			prefs[prefDisabledZimlets] = c.disabled
		}
		s, f := mount(t, map[string]func(map[string]any) any{
			"GetInfo": fixed(map[string]any{"prefs": map[string]any{"_attrs": prefs}, "props": c.props}),
		})
		info, err := s.Info(ctxSession)
		if err != nil || info.AttachmentReminder != c.on {
			t.Errorf("%v %v : %v %v", c.props, c.disabled, info.AttachmentReminder, err)
		}
		if sections := f.last("GetInfo").Body["sections"]; sections != "mbox,attrs,prefs,props" {
			t.Errorf("sections : %v", sections)
		}
	}
}

// Off: the property alone. On: the property, and the zimlet enabled again when it was disabled,
// without touching the other disabled zimlets.
func TestAttachmentReminderWrite(t *testing.T) {
	for _, c := range []struct {
		on       bool
		disabled any
		modify   bool
	}{
		{false, zimletAttachmentAlert, false},
		{true, nil, false},
		{true, []any{"com_zimbra_date", zimletAttachmentAlert}, true},
	} {
		prefs := map[string]any{}
		if c.disabled != nil {
			prefs[prefDisabledZimlets] = c.disabled
		}
		s, f := mount(t, map[string]func(map[string]any) any{
			"ModifyProperties": fixed(map[string]any{}),
			"GetPrefs":         fixed(map[string]any{"_attrs": prefs}),
			"ModifyPrefs":      fixed(map[string]any{}),
		})
		if err := s.WriteAttachmentReminder(ctxSession, c.on); err != nil {
			t.Fatal(err)
		}
		p := f.last("ModifyProperties").Body["prop"].([]any)[0].(map[string]any)
		want := map[bool]string{true: "true", false: "false"}[c.on]
		if p["zimlet"] != zimletAttachmentAlert || p["name"] != propAttachmentAlertOn || p["_content"] != want {
			t.Errorf("propriété : %v", p)
		}
		if modified := slices.Contains(f.names(), "ModifyPrefs"); modified != c.modify {
			t.Errorf("%v %v : ModifyPrefs %v", c.on, c.disabled, modified)
		} else if modified {
			a := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
			if len(a) != 1 || a["-"+prefDisabledZimlets] != zimletAttachmentAlert {
				t.Errorf("préférences : %v", a)
			}
		}
	}
}

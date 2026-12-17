// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"slices"
	"strings"
)

// The reminder of a forgotten attachment is Classic's « Alerte de pièce jointe » zimlet: its user
// property, which the zimlet's description sets to true, and the zimlet itself, which the account
// may disable among its preferences. The front reads and writes the same ones.
const (
	zimletAttachmentAlert = "com_zimbra_attachmentalert"
	propAttachmentAlertOn = "turnONAttachmentAlertZimletNew"
	prefDisabledZimlets   = "zimbraPrefDisabledZimlets"
)

// zimletProps is the props section of GetInfo: the zimlets' user properties.
type zimletProps struct {
	Prop []struct {
		Zimlet  string `json:"zimlet"`
		Name    string `json:"name"`
		Content string `json:"_content"`
	} `json:"prop"`
}

// attachmentReminder: on unless the property says false, or the zimlet is disabled.
func attachmentReminder(props zimletProps, disabled []string) bool {
	if slices.Contains(disabled, zimletAttachmentAlert) {
		return false
	}
	for _, p := range props.Prop {
		if p.Zimlet == zimletAttachmentAlert && p.Name == propAttachmentAlertOn {
			return !strings.EqualFold(strings.TrimSpace(p.Content), "false")
		}
	}
	return true
}

// WriteAttachmentReminder writes the property (ModifyProperties), as the zimlet's preferences
// dialog does. Turned on, the zimlet disabled in Classic's preferences is enabled again: it would
// keep the reminder off there, and here.
func (s *Store) WriteAttachmentReminder(ctx context.Context, on bool) error {
	value := "false"
	if on {
		value = "true"
	}
	err := s.call(ctx, "ModifyProperties", map[string]any{"_jsns": "urn:zimbraAccount", "prop": []any{
		map[string]any{"zimlet": zimletAttachmentAlert, "name": propAttachmentAlertOn, "_content": value}}}, nil)
	if err != nil || !on {
		return err
	}
	var rep struct {
		Attrs struct {
			Disabled valuesPref `json:"zimbraPrefDisabledZimlets"`
		} `json:"_attrs"`
	}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": []any{
		map[string]any{"name": prefDisabledZimlets}}}, &rep); err != nil {
		return err
	}
	if !slices.Contains(rep.Attrs.Disabled, zimletAttachmentAlert) {
		return nil
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		"-" + prefDisabledZimlets: zimletAttachmentAlert}}, nil)
}

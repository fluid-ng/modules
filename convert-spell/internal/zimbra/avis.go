// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The preferences of the notices of new mail, as Classic names them (section MAIL of ZmMailApp.js).
const (
	prefToaster    = "zimbraPrefMailToasterEnabled"
	prefFlashTitle = "zimbraPrefMailFlashTitle"
	prefSounds     = "zimbraPrefMailSoundsEnabled"
	prefAllFolders = "zimbraPrefShowAllNewMailNotifications"
)

// NoticePrefs reads them (GetPrefs, these four only).
func (s *Store) NoticePrefs(ctx context.Context) (mail.NoticePrefs, error) {
	var rep struct {
		Attrs map[string]any `json:"_attrs"`
	}
	names := []any{}
	for _, n := range []string{prefToaster, prefFlashTitle, prefSounds, prefAllFolders} {
		names = append(names, map[string]any{"name": n})
	}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": names}, &rep); err != nil {
		return mail.NoticePrefs{}, err
	}
	on := func(n string) bool { v, _ := rep.Attrs[n].(string); return strings.EqualFold(v, "TRUE") }
	return mail.NoticePrefs{Desktop: on(prefToaster), Title: on(prefFlashTitle), Sound: on(prefSounds), AllFolders: on(prefAllFolders)}, nil
}

// WriteNoticePrefs writes them, for Classic too.
func (s *Store) WriteNoticePrefs(ctx context.Context, p mail.NoticePrefs) error {
	b := func(v bool) string {
		if v {
			return "TRUE"
		}
		return "FALSE"
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		prefToaster: b(p.Desktop), prefFlashTitle: b(p.Title), prefSounds: b(p.Sound), prefAllFolders: b(p.AllFolders)}}, nil)
}

// InboxUnread reads the inbox alone (GetFolder at depth 0): its unread count, absent when none.
func (s *Store) InboxUnread(ctx context.Context) (int, error) {
	var rep struct {
		Folder []struct {
			U whole `json:"u"`
		} `json:"folder"`
	}
	if err := s.call(ctx, "GetFolder", map[string]any{"_jsns": nsMail, "depth": 0, "folder": map[string]any{"l": mail.FolderInbox}}, &rep); err != nil {
		return 0, err
	}
	if len(rep.Folder) == 0 {
		return 0, mail.ErrNotFound
	}
	return int(rep.Folder[0].U), nil
}

const (
	prefMailNotice        = "zimbraPrefNewMailNotificationEnabled"
	prefMailNoticeAddress = "zimbraPrefNewMailNotificationAddress"
)

// MailNotice reads, in one GetInfo, the class of service's feature, both preferences, and the
// account's name and aliases.
func (s *Store) MailNotice(ctx context.Context) (mail.MailNotice, error) {
	var info struct {
		Name  string `json:"name"`
		Attrs struct {
			Attrs struct {
				Feature string     `json:"zimbraFeatureNewMailNotificationEnabled"`
				Aliases valuesPref `json:"zimbraMailAlias"`
			} `json:"_attrs"`
		} `json:"attrs"`
		Prefs struct {
			Attrs struct {
				Enabled string `json:"zimbraPrefNewMailNotificationEnabled"`
				Address string `json:"zimbraPrefNewMailNotificationAddress"`
			} `json:"_attrs"`
		} `json:"prefs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs,prefs", "rights": ""}, &info); err != nil {
		return mail.MailNotice{}, err
	}
	a, p := info.Attrs.Attrs, info.Prefs.Attrs
	return mail.MailNotice{Offered: strings.EqualFold(a.Feature, "TRUE"), Enabled: strings.EqualFold(p.Enabled, "TRUE"),
		Address: strings.TrimSpace(p.Address), Own: append([]string{info.Name}, a.Aliases...)}, nil
}

// WriteMailNotice writes both preferences (ModifyPrefs).
func (s *Store) WriteMailNotice(ctx context.Context, enabled bool, address string) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": nsAccount, "_attrs": map[string]string{
		prefMailNotice: map[bool]string{true: "TRUE", false: "FALSE"}[enabled], prefMailNoticeAddress: address}}, nil)
}

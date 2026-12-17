// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ExternalAccess reads, in one GetInfo, the class of service's POP feature (accountInfo) and the
// preferences; the IMAP preference is offered when the server gives it, as in Classic.
func (s *Store) ExternalAccess(ctx context.Context) (mail.ExternalAccess, error) {
	var info struct {
		Attrs struct {
			Attrs struct {
				Pop string `json:"zimbraPop3Enabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
		Prefs struct {
			Attrs struct {
				Pop    string  `json:"zimbraPrefPop3Enabled"`
				Since  string  `json:"zimbraPrefPop3DownloadSince"`
				Delete string  `json:"zimbraPrefPop3DeleteOption"`
				Spam   string  `json:"zimbraPrefPop3IncludeSpam"`
				Imap   *string `json:"zimbraPrefImapEnabled"`
			} `json:"_attrs"`
		} `json:"prefs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs,prefs", "rights": ""}, &info); err != nil {
		return mail.ExternalAccess{}, err
	}
	p := info.Prefs.Attrs
	a := mail.ExternalAccess{PopOffered: strings.EqualFold(info.Attrs.Attrs.Pop, "TRUE"), Pop: strings.EqualFold(p.Pop, "TRUE"),
		PopDelete: mail.ReadPopDelete(p.Delete), PopSpam: strings.EqualFold(p.Spam, "TRUE"), ImapOffered: p.Imap != nil}
	a.PopSince, _ = time.Parse(dateLDAP, p.Since) // unreadable or absent: everything, as in Classic
	if p.Imap != nil {
		a.Imap = strings.EqualFold(*p.Imap, "TRUE")
	}
	return a, nil
}

// WriteExternalAccess writes what is offered, in one ModifyPrefs; nothing offered, nothing is sent.
func (s *Store) WriteExternalAccess(ctx context.Context, a mail.ExternalAccess) error {
	b := func(v bool) string { return map[bool]string{true: "TRUE", false: "FALSE"}[v] }
	attrs := map[string]string{}
	if a.PopOffered {
		attrs["zimbraPrefPop3Enabled"], attrs["zimbraPrefPop3DownloadSince"] = b(a.Pop), inLDAP(a.PopSince)
		attrs["zimbraPrefPop3DeleteOption"], attrs["zimbraPrefPop3IncludeSpam"] = mail.ReadPopDelete(a.PopDelete), b(a.PopSpam)
	}
	if a.ImapOffered {
		attrs["zimbraPrefImapEnabled"] = b(a.Imap)
	}
	if len(attrs) == 0 {
		return nil
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": nsAccount, "_attrs": attrs}, nil)
}

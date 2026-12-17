// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's AUTO_ADD_ADDRESS, GAL_AUTOCOMPLETE and AUTOCOMPLETE_SHARED_ADDR_BOOKS (ZmContactsApp.js).
const (
	prefAutoAdd    = "zimbraPrefAutoAddAddressEnabled"
	prefGalAuto    = "zimbraPrefGalAutoCompleteEnabled"
	prefSharedAuto = "zimbraPrefSharedAddrBookAutoCompleteEnabled"
)

// ContactPrefs reads them (GetPrefs, these only), and what the class of service offers (GetInfo,
// attrs). Unset, each takes Classic's default (ZmContactsApp.js, ZmSettings.js): the preferences
// off; the directory and sharing offered, the directory's completion not.
func (s *Store) ContactPrefs(ctx context.Context) (mail.ContactPrefs, error) {
	var info struct {
		Attrs struct {
			Attrs struct {
				Gal     string `json:"zimbraFeatureGalEnabled"`
				GalAuto string `json:"zimbraFeatureGalAutoCompleteEnabled"`
				Sharing string `json:"zimbraFeatureSharingEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs"}, &info); err != nil {
		return mail.ContactPrefs{}, err
	}
	var rep struct {
		Attrs map[string]any `json:"_attrs"`
	}
	names := []any{map[string]any{"name": prefAutoAdd}, map[string]any{"name": prefGalAuto}, map[string]any{"name": prefSharedAuto}}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": nsAccount, "pref": names}, &rep); err != nil {
		return mail.ContactPrefs{}, err
	}
	on := func(name string) bool {
		v, _ := rep.Attrs[name].(string)
		return strings.EqualFold(v, "TRUE")
	}
	a := info.Attrs.Attrs
	return mail.ContactPrefs{AutoAdd: on(prefAutoAdd), Gal: on(prefGalAuto), Shared: on(prefSharedAuto),
		GalOffered:    !strings.EqualFold(a.Gal, "FALSE") && strings.EqualFold(a.GalAuto, "TRUE"),
		SharedOffered: !strings.EqualFold(a.Sharing, "FALSE")}, nil
}

// WriteContactPrefs writes them, for Classic too; a completion preference only where offered.
func (s *Store) WriteContactPrefs(ctx context.Context, p mail.ContactPrefs) error {
	attrs := map[string]string{prefAutoAdd: yesNo(p.AutoAdd)}
	if p.GalOffered {
		attrs[prefGalAuto] = yesNo(p.Gal)
	}
	if p.SharedOffered {
		attrs[prefSharedAuto] = yesNo(p.Shared)
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": nsAccount, "_attrs": attrs}, nil)
}

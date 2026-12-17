// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	prefForwarding     = "zimbraPrefMailForwardingAddress"
	prefNoLocalCopy    = "zimbraPrefMailLocalDeliveryDisabled"
	featureForwarding  = "zimbraFeatureMailForwardingEnabled"
	limitForwardAddrs  = "zimbraMailForwardingAddressMaxNumAddrs"
	limitForwardLength = "zimbraMailForwardingAddressMaxLength"
)

// Forwarding reads it in one GetInfo: the preferences, the feature and the bounds (accountInfo),
// the account's name and aliases.
func (s *Store) Forwarding(ctx context.Context) (mail.Forwarding, error) {
	var info struct {
		Name  string `json:"name"`
		Attrs struct {
			Attrs struct {
				Feature string     `json:"zimbraFeatureMailForwardingEnabled"`
				Addrs   *whole     `json:"zimbraMailForwardingAddressMaxNumAddrs"`
				Length  *whole     `json:"zimbraMailForwardingAddressMaxLength"`
				Aliases valuesPref `json:"zimbraMailAlias"`
			} `json:"_attrs"`
		} `json:"attrs"`
		Prefs struct {
			Attrs struct {
				Address     string `json:"zimbraPrefMailForwardingAddress"`
				NoLocalCopy string `json:"zimbraPrefMailLocalDeliveryDisabled"`
			} `json:"_attrs"`
		} `json:"prefs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs,prefs", "rights": ""}, &info); err != nil {
		return mail.Forwarding{}, err
	}
	a, p := info.Attrs.Attrs, info.Prefs.Attrs
	bound := func(w *whole, d int) int {
		if w == nil {
			return d
		}
		return int(*w)
	}
	f := mail.Forwarding{Enabled: strings.EqualFold(a.Feature, "TRUE"), NoLocalCopy: strings.EqualFold(p.NoLocalCopy, "TRUE"),
		MaxAddrs: bound(a.Addrs, mail.ForwardingMaxAddrs), MaxLength: bound(a.Length, mail.ForwardingMaxLength),
		Own: slices.Concat([]string{info.Name}, a.Aliases)}
	for _, x := range strings.Split(p.Address, ",") {
		if x = strings.TrimSpace(x); x != "" {
			f.Addresses = append(f.Addresses, x)
		}
	}
	return f, nil
}

// KeepLocalCopy writes the local copy alone (ModifyPrefs): with forwarding off for the account,
// the server refuses the address, not the copy kept here.
func (s *Store) KeepLocalCopy(ctx context.Context) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": nsAccount, "_attrs": map[string]string{prefNoLocalCopy: "FALSE"}}, nil)
}

// WriteForwarding writes both preferences (ModifyPrefs); no address unsets the forwarding.
func (s *Store) WriteForwarding(ctx context.Context, addresses []string, noLocalCopy bool) error {
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": nsAccount, "_attrs": map[string]string{
		prefForwarding: mail.ForwardingValue(addresses), prefNoLocalCopy: map[bool]string{true: "TRUE", false: "FALSE"}[noLocalCopy]}}, nil)
}

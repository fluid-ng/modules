// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic's SEARCH_INCLUDES_SPAM, SEARCH_INCLUDES_TRASH and SEARCH_INCLUDES_SHARED (ZmSettings.js).
const (
	prefSearchJunk   = "zimbraPrefIncludeSpamInSearch"
	prefSearchTrash  = "zimbraPrefIncludeTrashInSearch"
	prefSearchShared = "zimbraPrefIncludeSharedItemsInSearch"
)

// SearchPrefs reads them (GetPrefs, these only), and what the class of service offers (GetInfo,
// attrs). Unset, each takes Classic's default (ZmSettings.js): the preferences off, the antispam
// and sharing offered.
func (s *Store) SearchPrefs(ctx context.Context) (mail.SearchPrefs, error) {
	var info struct {
		Attrs struct {
			Attrs struct {
				Antispam string `json:"zimbraFeatureAntispamEnabled"`
				Sharing  string `json:"zimbraFeatureSharingEnabled"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs"}, &info); err != nil {
		return mail.SearchPrefs{}, err
	}
	var rep struct {
		Attrs map[string]any `json:"_attrs"`
	}
	names := []any{map[string]any{"name": prefSearchJunk}, map[string]any{"name": prefSearchTrash}, map[string]any{"name": prefSearchShared}}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": nsAccount, "pref": names}, &rep); err != nil {
		return mail.SearchPrefs{}, err
	}
	on := func(name string) bool {
		v, _ := rep.Attrs[name].(string)
		return strings.EqualFold(v, "TRUE")
	}
	a := info.Attrs.Attrs
	return mail.SearchPrefs{Junk: on(prefSearchJunk), Trash: on(prefSearchTrash), Shared: on(prefSearchShared),
		JunkOffered: !strings.EqualFold(a.Antispam, "FALSE"), SharedOffered: !strings.EqualFold(a.Sharing, "FALSE")}, nil
}

// WriteSearchPrefs writes them, for Classic too; a preference only where offered.
func (s *Store) WriteSearchPrefs(ctx context.Context, p mail.SearchPrefs) error {
	defer s.shared.forget(mail.Token(ctx))
	attrs := map[string]string{prefSearchTrash: yesNo(p.Trash)}
	if p.JunkOffered {
		attrs[prefSearchJunk] = yesNo(p.Junk)
	}
	if p.SharedOffered {
		attrs[prefSearchShared] = yesNo(p.Shared)
	}
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": nsAccount, "_attrs": attrs}, nil)
}

// sharedHint is what a search of the account adds when the account asks for the shared folders:
// each mail folder of the shares it mounted, and its own, as Classic's
// ZmSearchController.generateQueryForShares writes it (« inid:… OR is:local »). Empty when it does
// not ask, when the class of service does not allow sharing (Classic then has no « Éléments
// partagés »), or when it has no such folder. Kept a minute per session: a search as one types
// asks nothing.
func (s *Store) sharedHint(ctx context.Context) (string, error) {
	token, now := mail.Token(ctx), time.Now()
	if h, ok := s.shared.get(token, now); ok {
		return h, nil
	}
	var rep struct {
		Attrs map[string]any `json:"_attrs"`
	}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": nsAccount, "pref": []any{map[string]any{"name": prefSearchShared}}}, &rep); err != nil {
		return "", err
	}
	hint := ""
	if v, _ := rep.Attrs[prefSearchShared].(string); strings.EqualFold(v, "TRUE") {
		var info struct {
			Attrs struct {
				Attrs struct {
					Sharing string `json:"zimbraFeatureSharingEnabled"`
				} `json:"_attrs"`
			} `json:"attrs"`
		}
		if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs"}, &info); err != nil {
			return "", err
		}
		if strings.EqualFold(info.Attrs.Attrs.Sharing, "FALSE") {
			s.shared.put(token, "", now)
			return "", nil
		}
		root, err := s.tree(ctx)
		if err != nil {
			return "", err
		}
		mounted, err := s.mailMounted(ctx, root)
		if err != nil {
			return "", err
		}
		var terms []string
		for _, f := range sharesMounted(nil, mounted, isMailItem) {
			if _, err := strconv.Atoi(f.ID); err == nil {
				terms = append(terms, "inid:"+f.ID)
			} else {
				terms = append(terms, "inid:"+quotationMarks(f.ID))
			}
		}
		if len(terms) > 0 {
			hint = strings.Join(append(terms, "is:local"), " OR ")
		}
	}
	s.shared.put(token, hint, now)
	return hint, nil
}

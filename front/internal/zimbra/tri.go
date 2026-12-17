// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Classic keeps the order of each folder's list in zimbraPrefSortOrder: pairs key:order joined by
// commas, the key a folder's identifier or a view's (CLV, TV-main…), keys sorted
// (ZmSetting.serialize). It reads a pair as its first two fields (ZmSettings.setUserSettings).
const prefSortOrder = "zimbraPrefSortOrder"

// sortPairs reads the preference as its pairs, untouched.
func (s *Store) sortPairs(ctx context.Context) ([]string, error) {
	var rep struct {
		Attrs struct {
			Order string `json:"zimbraPrefSortOrder"`
		} `json:"_attrs"`
	}
	if err := s.call(ctx, "GetPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "pref": []any{
		map[string]any{"name": prefSortOrder}}}, &rep); err != nil {
		return nil, err
	}
	var pairs []string
	for _, p := range strings.Split(rep.Attrs.Order, ",") {
		if p = strings.TrimSpace(p); p != "" {
			pairs = append(pairs, p)
		}
	}
	return pairs, nil
}

// pairKey is a pair's key, as Classic reads it.
func pairKey(pair string) string {
	k, _, _ := strings.Cut(pair, ":")
	return k
}

// FolderOrder reads the order Classic keeps for the folder; the usual one when none is.
func (s *Store) FolderOrder(ctx context.Context, folderID string) (mail.Order, error) {
	if !mail.KeepsOrder(folderID) {
		return mail.OrderUsual, nil
	}
	pairs, err := s.sortPairs(ctx)
	if err != nil {
		return mail.OrderUsual, err
	}
	for _, p := range pairs {
		if fields := strings.Split(p, ":"); len(fields) > 1 && fields[0] == folderID {
			return mail.ReadOrder(fields[1]), nil
		}
	}
	return mail.OrderUsual, nil
}

// WriteFolderOrder keeps the folder's order among the others, which stay as they were.
func (s *Store) WriteFolderOrder(ctx context.Context, folderID string, o mail.Order) error {
	if !mail.KeepsOrder(folderID) {
		return mail.ErrNotFound
	}
	pairs, err := s.sortPairs(ctx)
	if err != nil {
		return err
	}
	pairs = slices.DeleteFunc(pairs, func(p string) bool { return pairKey(p) == folderID })
	pairs = append(pairs, folderID+":"+string(o))
	slices.SortStableFunc(pairs, func(a, b string) int { return strings.Compare(pairKey(a), pairKey(b)) })
	return s.call(ctx, "ModifyPrefs", map[string]any{"_jsns": "urn:zimbraAccount", "_attrs": map[string]string{
		prefSortOrder: strings.Join(pairs, ",")}}, nil)
}

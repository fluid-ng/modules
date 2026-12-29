// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
)

var _ mail.FolderReorderer = (*Store)(nil)

// ReorderFolder moves a personal folder one place up (delta -1) or down (delta 1) among the folders of its parent, by their sortOrder.
// Two neighbours with the same value (the core's default) do not change places by swapping it: the folders of the parent are numbered
// again, 0, 1, 2… in the order the front shows them, those whose number changes in one Mailbox/set that holds only if the folders have
// not changed since they were read (ifInState). If they have, they are read again, once, and the move is judged on what they are now.
func (s *Store) ReorderFolder(ctx context.Context, id string, delta int) (mail.Placement, error) {
	if delta != -1 && delta != 1 {
		return mail.Placement{}, mail.ErrRefused
	}
	j, _, b, err := s.folderOf(ctx, id)
	if err != nil {
		return mail.Placement{}, err
	}
	if b.shared || b.Role != nil || b.account != j.mailAccount() {
		return mail.Placement{}, mail.ErrRefused
	}
	for try := 0; ; try++ {
		_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Mailbox/get", map[string]any{"accountId": j.mailAccount(),
			"properties": []string{"name", "parentId", "role", "sortOrder"}}, "g"))
		if err != nil {
			return mail.Placement{}, err
		}
		var read struct {
			State string        `json:"state"`
			List  []coreMailbox `json:"list"`
		}
		if err := decode(rs[0], "Mailbox/get", &read); err != nil {
			return mail.Placement{}, setError(err)
		}
		var group []coreMailbox
		for _, g := range personalChildren(read.List) {
			if slices.ContainsFunc(g, func(c coreMailbox) bool { return c.ID == b.ID }) {
				group = g
			}
		}
		at := slices.IndexFunc(group, func(c coreMailbox) bool { return c.ID == b.ID })
		if at < 0 {
			return mail.Placement{}, mail.ErrNotFound
		}
		to := at + delta
		if to < 0 || to >= len(group) {
			return mail.Placement{}, mail.ErrRefused
		}
		moved := slices.Clone(group)
		moved[at], moved[to] = moved[to], moved[at]
		update := map[string]any{}
		first := firstOrder(read.List)
		for place, c := range moved {
			if c.SortOrder != first+place {
				update[c.ID] = map[string]any{"sortOrder": first + place}
			}
		}
		_, rs, err = s.api(ctx, []string{capCore, capMail}, call("Mailbox/set", map[string]any{"accountId": j.mailAccount(),
			"ifInState": read.State, "update": update}, "s"))
		j.staleFolders()
		if err != nil {
			return mail.Placement{}, err
		}
		var set struct {
			NotUpdated map[string]setRefusal `json:"notUpdated"`
		}
		switch err := decode(rs[0], "Mailbox/set", &set); {
		case isStale(err) && try == 0:
			continue
		case err != nil:
			return mail.Placement{}, setError(err)
		}
		for _, c := range moved {
			if r, refused := set.NotUpdated[c.ID]; refused {
				return mail.Placement{}, r.folder()
			}
		}
		return mail.Placement{Name: b.Name, Position: to + 1, Total: len(group)}, nil
	}
}

// defaultOrder is the sortOrder the core gives to a folder made without one; the folders of the system have lower ones (the inbox 1, the
// drafts 2, the sent mail 3…), so that they come first in the order a client that follows RFC 8621 (2) shows.
const defaultOrder = 10

// firstOrder is the number the first of the personal folders of a group takes when they are numbered again: the default, or above every
// folder of the system if one has gone beyond it, so that none of them ever comes before the inbox.
func firstOrder(boxes []coreMailbox) int {
	first := defaultOrder
	for _, b := range boxes {
		if b.Role != nil && b.SortOrder >= first {
			first = b.SortOrder + 1
		}
	}
	return first
}

// orderAfter is the sortOrder for a folder made in the group of folders with this parent ("" the roots) when its neighbours have been
// ordered: one more than the greatest of them, which puts it last. 0 when none has gone beyond the default: the core's default does the
// same, and nothing is written.
func orderAfter(boxes []coreMailbox, parent string) int {
	last := 0
	for _, b := range personalChildren(boxes)[parent] {
		last = max(last, b.SortOrder)
	}
	if last > defaultOrder {
		return last + 1
	}
	return 0
}

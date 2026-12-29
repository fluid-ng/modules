// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "context"

// Placement says where a personal folder stands among those that share its parent, once it has moved: the place counts from 1.
type Placement struct {
	Name     string
	Position int
	Total    int
}

// FolderReorderer is a source that keeps an order of its own for the folders of an account (Folder.CanMoveUp and CanMoveDown
// say where a folder can go). A source that sorts them by name, as Zimbra does, has none: the front offers nothing.
type FolderReorderer interface {
	// ReorderFolder moves a personal folder one place up (delta -1) or down (delta 1) among the folders of its parent, and says
	// where it stands. ErrRefused: it has no place there, or it is not one the account orders.
	ReorderFolder(ctx context.Context, id string, delta int) (Placement, error)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "context"

// SearchPrefs are Classic's « Dossiers à explorer » (ZmPreferencesApp, GENERAL; prefs.Pages#General,
// « Rechercher »), read from the server each time: Classic shares them. They apply to a search of
// the whole account, not to a folder's list.
type SearchPrefs struct {
	// Junk is zimbraPrefIncludeSpamInSearch: a search also looks into Indésirables. Offered
	// (JunkOffered) only when the class of service has the antispam (zimbraFeatureAntispamEnabled),
	// as in Classic.
	Junk, JunkOffered bool
	// Trash is zimbraPrefIncludeTrashInSearch: a search also looks into the trash. Always offered.
	Trash bool
	// Shared is zimbraPrefIncludeSharedItemsInSearch: a search also looks into the mail folders
	// others share with the account and it added to its list. Offered (SharedOffered) only when
	// the class of service allows sharing (zimbraFeatureSharingEnabled), as in Classic.
	//
	// The server applies Junk and Trash itself to a search that names no folder (ZimbraQuery); the
	// front adds the shared folders to the query, as Classic does (generateQueryForShares).
	Shared, SharedOffered bool
}

// SearchSettings read and write them. A preference the class of service does not offer is never
// written: it keeps what the server holds.
type SearchSettings interface {
	SearchPrefs(ctx context.Context) (SearchPrefs, error)
	WriteSearchPrefs(ctx context.Context, p SearchPrefs) error
}

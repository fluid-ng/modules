// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "context"

// ContactPrefs are Classic's address book preferences (ZmContactsApp, section CONTACTS), read from
// the server each time: Classic shares them.
type ContactPrefs struct {
	// AutoAdd is zimbraPrefAutoAddAddressEnabled: the server itself adds each new address the
	// account writes to into « Contacts émis ». Off unless the account turned it on.
	AutoAdd bool
	// Gal is zimbraPrefGalAutoCompleteEnabled: the server completes an address from the directory
	// too. Offered (GalOffered) only when the class of service gives the directory and its
	// completion (zimbraFeatureGalEnabled, zimbraFeatureGalAutoCompleteEnabled), as in Classic.
	Gal, GalOffered bool
	// Shared is zimbraPrefSharedAddrBookAutoCompleteEnabled: the server completes from the address
	// books others share with the account too. Offered (SharedOffered) only when the class of
	// service allows sharing (zimbraFeatureSharingEnabled), as in Classic.
	//
	// The server applies both to AutoComplete when the request names neither the directory
	// (includeGal) nor the folders, which the front never does.
	Shared, SharedOffered bool
}

// ContactSettings read and write them. A completion preference the class of service does not
// offer is never written: it keeps what the server holds.
type ContactSettings interface {
	ContactPrefs(ctx context.Context) (ContactPrefs, error)
	WriteContactPrefs(ctx context.Context, p ContactPrefs) error
}

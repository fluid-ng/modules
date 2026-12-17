// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// ContactByAddress finds whose an address is, as Classic's tooltip over a person does
// (ZmToolTipMgr.getPersonToolTip, ZmContactsApp.getContactByEmail): a record of the account's
// address books that carries it, not a group nor a record in the trash, else the directory's entry
// of that very address. The address enters the search quoted.
func (s *Store) ContactByAddress(ctx context.Context, address string) (*mail.Contact, error) {
	same := func(e string) bool { return strings.EqualFold(e, address) }
	var rep struct {
		CN []contactZ `json:"cn"`
	}
	if err := s.call(ctx, "Search", map[string]any{"_jsns": nsMail, "types": "contact", "sortBy": "nameAsc",
		"query": "contact:" + quotationMarks(address), "limit": 20}, &rep); err != nil {
		return nil, err
	}
	for i := range rep.CN {
		c := rep.CN[i].toFront()
		if !c.Group && c.AddressBookID != mail.AddressBookTrash && slices.ContainsFunc(c.Emails, same) {
			return &c, nil
		}
	}
	var gal struct {
		CN []contactZ `json:"cn"`
	}
	if err := s.call(ctx, "SearchGal", map[string]any{"_jsns": "urn:zimbraAccount", "name": address, "type": "account", "limit": 10}, &gal); err != nil {
		return nil, err
	}
	for _, c := range cardGal(gal.CN) {
		if slices.ContainsFunc(c.Emails, same) {
			return &c, nil
		}
	}
	return nil, mail.ErrNotFound
}

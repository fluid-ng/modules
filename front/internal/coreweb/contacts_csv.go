// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"io"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The CSV files of the address books: the core has none, the front converts (mail.ExportCSV, mail.ParseCSV) between the file and the records it
// already reads and writes, and goes through the same cards as any creation.

// exportCards is the most cards an export reads: the bound of a vCard file.
const exportCards = maxParseCards

// FormatsCSV are the formats the front converts, when the account has contacts.
func (s *Store) FormatsCSV(ctx context.Context) ([]string, error) {
	if _, err := s.contactsSession(ctx); err != nil {
		return nil, err
	}
	return mail.FormatsCSVConverted(), nil
}

// ExportAddressBookCSV writes an address book of the account, or one shared with it that it reads, in a format: its records (the groups are not
// written). The directory and what is not an address book of the core are not exported.
func (s *Store) ExportAddressBookCSV(ctx context.Context, addressBook, format string) (*mail.AttachmentBlob, error) {
	language := i18n.From(ctx).Code()
	if _, err := mail.ExportCSV(format, language, nil); err != nil {
		return nil, err
	}
	j, book, err := s.bookOf(ctx, addressBook)
	if err != nil {
		return nil, err
	}
	var all []mail.Contact
	for offset := 0; ; {
		limit := j.maxGet()
		page, err := s.readCards(ctx, j, book, addressBook, offset, limit)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(all) > exportCards {
			return nil, errExportTooLong
		}
		if len(page) == 0 {
			break // the core caps a page at what it says, not at what was asked: only an empty one is the last
		}
		offset += len(page)
	}
	text, err := mail.ExportCSV(format, language, all)
	if err != nil {
		return nil, err
	}
	return &mail.AttachmentBlob{Name: "contacts.csv", Type: "text/csv; charset=utf-8", Body: io.NopCloser(strings.NewReader(text))}, nil
}

// readCards reads a page of whole cards of a book: every property, as Contact reads one.
func (s *Store) readCards(ctx context.Context, j *jmapSession, book coreBook, front string, offset, limit int) ([]mail.Contact, error) {
	_, rs, err := s.api(ctx, []string{capCore, capContacts},
		call("ContactCard/query", map[string]any{"accountId": book.acct, "filter": map[string]any{"inAddressBook": book.ID}, "position": offset, "limit": limit,
			"sort": []any{map[string]any{"property": "name/surname"}, map[string]any{"property": "name/given"}}}, "q"),
		call("ContactCard/get", map[string]any{"accountId": book.acct,
			"#ids": map[string]any{"resultOf": "q", "name": "ContactCard/query", "path": "/ids"}}, "g"))
	if err != nil {
		return nil, err
	}
	cards, err := cardsOf(rs[1])
	if err != nil {
		return nil, err
	}
	own := book.acct == j.contactsAccount()
	out := make([]mail.Contact, 0, len(cards))
	for _, c := range cards {
		out = append(out, contactOf(c, book.acct, front, own))
	}
	return out, nil
}

// ImportCSV adds the records of a CSV text to an address book, and says how many it made; ImportCSVRecords says the rest.
func (s *Store) ImportCSV(ctx context.Context, addressBook, text string) (int, error) {
	res, err := s.ImportCSVRecords(ctx, addressBook, text)
	return res.Created, err
}

// ImportCSVRecords reads the text (mail.ParseCSV: the format is the one its first line names) and creates the records as a vCard file's cards are:
// so many at a time as a request holds, each refused one counted and not fatal. The address book is the account's, or one shared with it
// that it may write. mail.ErrUnreadable: nothing in the text is a record of a format the front reads.
func (s *Store) ImportCSVRecords(ctx context.Context, addressBook, text string) (mail.ImportResult, error) {
	var res mail.ImportResult
	j, book, err := s.bookOf(ctx, addressBook)
	if err != nil {
		return res, err
	}
	if !strings.Contains(bookRights(book.MyRights), "w") && book.acct != j.contactsAccount() {
		return res, mail.ErrRefused // an address book of a share that is read, not written
	}
	read, err := mail.ParseCSV(text)
	if err != nil {
		return res, err
	}
	res.Refused = read.Skipped // a line that says nothing the format knows makes no card: it is said, not dropped
	res.Ignored, res.IgnoredNames = mail.IgnoredColumns(read)
	cards := make([]map[string]any, 0, len(read.Contacts))
	for _, c := range read.Contacts {
		card := cardPatchOf(coreCard{}, mail.Contact{}, c).done()
		card["@type"], card["version"], card["kind"] = "Card", "1.0", "individual"
		cards = append(cards, card)
	}
	err = s.createParsed(ctx, j, book, cards, &res)
	return res, err
}

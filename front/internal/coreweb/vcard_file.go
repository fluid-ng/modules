// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The vCard files of the core: ContactCard/parse reads a file as cards and writes nothing, ContactCard/export writes the cards of an
// address book as a file, a blob of the user's own upload; both under the core's own capability. The front uploads, parses, then makes
// its cards by ContactCard/set, which judges their rights, uid and bounds as for any creation.

// capVCard is the core's capability for them.
const capVCard = "https://fluid-ng.com/ns/jmap/vcard"

// The bounds of the core's ContactCard/parse: cards in a file, and what a card of it may make.
const (
	maxParseCards = 10000
	// importPiece is how many cards go in one blob when the whole file is refused: the core refuses a whole blob for one card it
	// would refuse to create (a photo too large), and a smaller blob keeps the others.
	importPiece = 100
	// importSingles is how many single cards an import tries, all pieces together, after the core refused the pieces that hold them.
	importSingles = 200
)

var (
	errTooManyCards  = mail.Say(i18n.New("A vCard file holds 10,000 cards at most: split it."))
	errExportTooLong = mail.Say(i18n.New("This address book is too large to be exported in one file."))
	errCardRefused   = mail.Say(i18n.New("This card cannot be imported: it is too large, or it is not one the server reads."))
	errCardThere     = mail.Say(i18n.New("This card is already in the account."))
	errCardVersion   = mail.Say(i18n.New("This vCard version is not read: export the file in 3.0 or 4.0."))
)

// cardVersion is the VERSION of a vCard: "" when it says none.
var cardVersion = regexp.MustCompile(`(?im)^VERSION:[ \t]*(\S*)`)

// readable says whether a card is of a version the core reads, 3.0 or 4.0 (RFC 2426, RFC 6350): the core refuses any other, and refuses
// the whole file for one. A card that says no version is sent, for the core to judge.
func readable(card string) bool {
	m := cardVersion.FindStringSubmatch(card)
	return m == nil || m[1] == "3.0" || m[1] == "4.0" || m[1] == ""
}

// importUploads is the most uploads an import makes: the file, its pieces, and so many single cards. Beyond it the cards left are
// counted untried, which the cascade of tries would otherwise run on for as many requests as there are cards.
func importUploads(cards int) int { return 1 + (cards+importPiece-1)/importPiece + importSingles }

// vcards says whether the core gives the vCard files, with the contacts.
func (j *jmapSession) vcards() bool {
	_, ok := j.Capabilities[capVCard]
	return ok && j.contactsOffered()
}

// ExportAddressBook writes an address book of the account, or one shared with it that it reads, as a vCard file, 3.0 as CardDAV serves
// it and as Classic exports it: the core's own export keeps each card as it was written otherwise, and would mix the versions. The
// directory and what is not an address book of the core are not exported.
func (s *Store) ExportAddressBook(ctx context.Context, addressBook string) (*mail.AttachmentBlob, error) {
	j, book, err := s.bookOf(ctx, addressBook)
	if err != nil {
		return nil, err
	}
	if !j.vcards() {
		return nil, mail.ErrNotOffered
	}
	_, rs, err := s.api(ctx, []string{capCore, capContacts, capVCard},
		call("ContactCard/export", map[string]any{"accountId": book.acct, "addressBookId": book.ID, "version": "3.0"}, "x"))
	if err != nil {
		return nil, err
	}
	var got struct {
		BlobID string `json:"blobId"`
	}
	if err := decode(rs[0], "ContactCard/export", &got); err != nil {
		var me *MethodError
		if errors.As(err, &me) {
			switch me.Type {
			case "overQuota":
				return nil, errExportTooBig
			case "requestTooLarge":
				return nil, errExportTooLong
			case "invalidArguments":
				return nil, mail.ErrNotFound // a book the user does not read says the words of one that does not exist
			}
		}
		return nil, setError(err)
	}
	if got.BlobID == "" {
		return nil, ErrBadAnswer
	}
	// The file is an upload of the user's own account, whatever the book's.
	return s.download(ctx, "", got.BlobID, "contacts.vcf", "text/vcard")
}

// ImportVCard adds a card of a vCard file to an address book: a file of one card.
func (s *Store) ImportVCard(ctx context.Context, addressBook, card string) error {
	r, err := s.ImportVCards(ctx, addressBook, card)
	switch {
	case err != nil:
		return err
	case r.Created > 0:
		return nil
	case r.Existing > 0:
		return errCardThere
	case r.Version > 0:
		return errCardVersion
	}
	return errCardRefused
}

// ImportVCards adds the cards of a vCard file to an address book: the account's, or one shared with it that it may write. The file is
// uploaded, read by the core, and the cards it gives are created, so many at a time as a request holds. A card the account has (its
// uid) is not made again: it is counted. The core refuses a whole file for one card it would refuse to make (a photo too large): the
// file is then tried again in pieces of a hundred cards, and a piece in single cards, so that one card does not take the others. Not
// atomic: an error comes with what was done before it.
func (s *Store) ImportVCards(ctx context.Context, addressBook, text string) (mail.ImportResult, error) {
	var res mail.ImportResult
	j, book, err := s.bookOf(ctx, addressBook)
	if err != nil {
		return res, err
	}
	if !j.vcards() {
		return res, mail.ErrNotOffered
	}
	if !strings.Contains(bookRights(book.MyRights), "w") && book.acct != j.contactsAccount() {
		return res, mail.ErrRefused // an address book of a share that is read, not written
	}
	cards := mail.SplitVCard(text)
	switch {
	case len(cards) == 0:
		return res, mail.ErrUnreadable
	case len(cards) > maxParseCards:
		return res, errTooManyCards
	}
	// A card of a version the core does not read is not sent: it would refuse the whole file, and each piece, and each card.
	sendable := cards[:0:0]
	for _, c := range cards {
		if readable(c) {
			sendable = append(sendable, c)
		} else {
			res.Version++
		}
	}
	if len(sendable) == 0 {
		return res, nil
	}
	// Each group of cards goes to the core as one blob; if the core refuses it whole and it holds more than one card, it is cut: the
	// file in pieces, a piece in single cards. The file and every piece are always tried; only the single cards share a budget, so that
	// refused pieces do not take the later ones. Past it, the cards of a refused piece are left untried: a piece that holds one card is
	// sent as any piece, only a card born of the cutting of a piece counts.
	singles := 0
	var try func(group []string, cut bool) error
	try = func(group []string, cut bool) error {
		if cut {
			if singles >= importSingles {
				res.Untried++
				return nil
			}
			singles++
		}
		parsed, err := s.parseCards(ctx, j, book, strings.Join(group, "\r\n"))
		switch {
		case err != nil:
			return err
		case parsed == nil && len(group) > 1:
			next := importPiece
			if len(group) <= importPiece {
				next = 1
			}
			for i := 0; i < len(group); i += next {
				if err := try(group[i:min(i+next, len(group))], next == 1); err != nil {
					return err
				}
			}
			return nil
		case parsed == nil:
			res.Refused++
			return nil
		}
		return s.createParsed(ctx, j, book, parsed, &res)
	}
	// What was not tried is said by its count, not by an error: the other pieces were sent.
	err = try(sendable, false) // read after the call: try changes res, and the order of the two is not fixed in one return
	return res, err
}

// parseCards uploads vCard text and has the core read it: its cards, or nil when the core says it is not a file it reads.
func (s *Store) parseCards(ctx context.Context, j *jmapSession, book coreBook, text string) ([]map[string]any, error) {
	_, t, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	blob, err := s.putBlob(ctx, j, t, "text/vcard; charset=utf-8", strings.NewReader(text))
	if err != nil {
		return nil, err
	}
	_, rs, err := s.api(ctx, []string{capCore, capContacts, capVCard},
		call("ContactCard/parse", map[string]any{"accountId": book.acct, "blobIds": []string{blob}}, "p"))
	if err != nil {
		return nil, err
	}
	var got struct {
		Parsed      map[string][]map[string]any `json:"parsed"`
		NotParsable []string                    `json:"notParsable"`
		NotFound    []string                    `json:"notFound"`
	}
	if err := decode(rs[0], "ContactCard/parse", &got); err != nil {
		return nil, setError(err)
	}
	if len(got.NotFound) > 0 {
		return nil, errImportGone // the core dropped the file between the upload and the reading
	}
	return got.Parsed[blob], nil
}

// createParsed makes the cards that the core read, in the book, so many at a time as maxObjectsInSet and maxSizeRequest allow, and counts
// what became of each: a card whose uid is one of the account's is counted, not made again; the core says it by invalidProperties on
// uid, whatever its words.
func (s *Store) createParsed(ctx context.Context, j *jmapSession, book coreBook, cards []map[string]any, res *mail.ImportResult) error {
	budget := j.maxSizeRequest() - 4096 // what a request holds besides its cards
	for i := 0; i < len(cards); {
		create, used := map[string]any{}, 0
		var ids []string
		for ; i < len(cards) && len(create) < j.maxSet(); i++ {
			card := map[string]any{}
			for k, v := range cards[i] {
				if v != nil { // id and addressBookIds are null: what the front gives is the book
					card[k] = v
				}
			}
			card["addressBookIds"] = map[string]any{book.ID: true}
			b, err := json.Marshal(card)
			if err != nil {
				res.Refused++
				continue
			}
			if len(b) > budget {
				res.Refused++ // alone, it would make the core refuse the whole request
				continue
			}
			if used+len(b) > budget && len(create) > 0 {
				break
			}
			id := "c" + strconv.Itoa(len(create))
			create[id], used = card, used+len(b)
			ids = append(ids, id)
		}
		if len(create) == 0 {
			continue
		}
		ans, err := s.cardSet(ctx, book.acct, map[string]any{"create": create})
		if err != nil {
			return err
		}
		for _, id := range ids {
			r, bad := ans.NotCreated[id]
			switch {
			case !bad:
				res.Created++
			case r.Type == "invalidProperties" && len(r.Properties) == 1 && r.Properties[0] == "uid":
				res.Existing++
			default:
				res.Refused++
			}
		}
	}
	return nil
}

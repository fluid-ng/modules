// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The address book preferences at the core: Preferences carries autoAddEmailed, whether the sending adds the addresses it writes to, and
// emailedAddressBookId, the book that takes them. The core does the adding, on each submission; the front reads and writes the two properties and
// shows the book as « 13 ». The choices to complete from the directory and from shared books (Gal, Shared) are not offered: the completion (Contacts) always reads both.

// ContactPrefs says whether the sending adds the addresses it writes to a book: the option is on, and its book is still there (the core
// forgets a book that is destroyed, and adds nothing). The choices to complete from the directory and from shared books are not offered.
func (s *Store) ContactPrefs(ctx context.Context) (mail.ContactPrefs, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return mail.ContactPrefs{}, err
	}
	if _, ok := j.Capabilities[capPreferences]; !ok || !j.contactsOffered() {
		return mail.ContactPrefs{}, mail.ErrNotOffered
	}
	_, rs, err := s.api(ctx, []string{capCore, capPreferences}, call("Preferences/get", map[string]any{"accountId": j.mailAccount(),
		"ids": []string{"singleton"}, "properties": []string{"autoAddEmailed", "emailedAddressBookId"}}, "p"))
	if err != nil {
		return mail.ContactPrefs{}, err
	}
	var got struct {
		List []struct {
			Auto bool    `json:"autoAddEmailed"`
			Book *string `json:"emailedAddressBookId"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Preferences/get", &got); err != nil {
		return mail.ContactPrefs{}, err
	}
	return mail.ContactPrefs{AutoAdd: len(got.List) == 1 && got.List[0].Auto && got.List[0].Book != nil}, nil
}

// WriteContactPrefs writes the option and nothing else (the choices to complete from the directory and from shared books are not offered). Turning it on names a book for the addresses: the one
// the preferences name still, else a new one, made in the same request and named in the person's language. Turning it off keeps the book, and
// what it holds.
func (s *Store) WriteContactPrefs(ctx context.Context, p mail.ContactPrefs) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	if _, ok := j.Capabilities[capPreferences]; !ok || !j.contactsOffered() {
		return mail.ErrNotOffered
	}
	patch := map[string]any{"autoAddEmailed": p.AutoAdd}
	calls := []invocation{}
	if p.AutoAdd {
		_, books, err := s.books(ctx)
		if err != nil {
			return err
		}
		if !slicesContainsEmailed(books) {
			// No book the preferences still name: a new one, whose creation id the preferences name in the same request.
			calls = append(calls, call("AddressBook/set", map[string]any{"accountId": j.contactsAccount(),
				"create": map[string]any{"emailed": map[string]any{"name": i18n.From(ctx).T("Emailed contacts")}}}, "b"))
			patch["emailedAddressBookId"] = "#emailed"
		}
	}
	calls = append(calls, call("Preferences/set", map[string]any{"accountId": j.mailAccount(), "update": map[string]any{"singleton": patch}}, "p"))
	_, rs, err := s.api(ctx, []string{capCore, capContacts, capPreferences}, calls...)
	if err != nil {
		return err
	}
	created := ""
	if len(calls) == 2 {
		var got struct {
			Created    map[string]struct{ ID string } `json:"created"`
			NotCreated map[string]setRefusal          `json:"notCreated"`
		}
		if err := decode(rs[0], "AddressBook/set", &got); err != nil {
			return setError(err)
		}
		if _, bad := got.NotCreated["emailed"]; bad {
			return mail.ErrRefused
		}
		created = got.Created["emailed"].ID
	}
	var set struct {
		NotUpdated map[string]setRefusal `json:"notUpdated"`
	}
	err = decode(rs[len(rs)-1], "Preferences/set", &set)
	if _, bad := set.NotUpdated["singleton"]; err == nil && bad {
		err = mail.ErrRefused
	}
	if err != nil && created != "" {
		// The preferences did not take the new book: it is taken away again, so that a second try does not make a second one.
		_, _, _ = s.api(ctx, []string{capCore, capContacts}, call("AddressBook/set", map[string]any{"accountId": j.contactsAccount(),
			"destroy": []string{created}}, "d"))
	}
	if err != nil {
		return setError(err)
	}
	return nil
}

func slicesContainsEmailed(books []coreBook) bool {
	for _, b := range books {
		if b.emailed {
			return true
		}
	}
	return false
}

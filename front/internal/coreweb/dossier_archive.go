// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"slices"
)

// The core makes no Archive folder for an account (RFC 8621 does not ask for one, and an account that came from elsewhere has none): the
// first archiving makes it, as a mail program does, with the role « archive ». A folder of the account that is already called « Archive »
// without the role is not taken for it: the new one has another name.
var archiveNames = []string{"Archive", "Archives", "Archived mail"}

// archiveFolder gives the folder map with the account's Archive folder in it, made now if the account has none. The folders of an account
// shared with this one are not made: the owner's mail is archived into the owner's folders, or not at all.
func (s *Store) archiveFolder(ctx context.Context, j *jmapSession, m *folderMap) (*folderMap, error) {
	account := j.mailAccount()
	if _, box := m.roles(account); box["archive"].ID != "" {
		return m, nil
	}
	made := false
	for _, name := range archiveNames {
		_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Mailbox/set", map[string]any{"accountId": account,
			"create": map[string]any{"n": map[string]any{"name": name, "role": "archive"}}}, "a"))
		if err != nil {
			return m, err
		}
		var got struct {
			Created    map[string]struct{}   `json:"created"`
			NotCreated map[string]setRefusal `json:"notCreated"`
		}
		if err := decode(rs[0], "Mailbox/set", &got); err != nil {
			return m, setError(err)
		}
		if _, ok := got.Created["n"]; ok {
			made = true
			break
		}
		r := got.NotCreated["n"]
		switch {
		case r.Type == "invalidProperties" && slices.Contains(r.Properties, "name"):
			continue // a folder of that name is there without the role: another name
		case r.Type == "invalidProperties" && slices.Contains(r.Properties, "role"):
			made = true // another request made it in the meantime: read it
		default:
			return m, r.err()
		}
		break
	}
	if !made {
		return m, errNoArchive
	}
	j.staleFolders()
	_, again, err := s.mailboxes(ctx)
	if err != nil {
		return m, err
	}
	return again, nil
}

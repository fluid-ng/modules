// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	fmail "github.com/fluid-ng/modules/front/internal/mail"
)

// The completion of the recipients (Contacts): the start of a name or of an address, asked of the contacts the account reads (its own and
// those shared with it) and of the directory. The core's filter « text » is a substring found in a card's notes, phones and postal addresses
// as well, so the front asks for a few more than it keeps (completionAsked per source) and keeps those with a word that starts with the text,
// accents and case folded; the directory is not folded by the core, so a start without its accents does not find an accented name there.

const (
	completionAsked = 50 // what a source is asked for, before the front keeps what starts with the text
	completionMax   = 8  // what is given
	completionCard  = 3  // the addresses of one card that are given
)

// completionSource is a place the start is looked for: the contacts of an account, or the directory's individuals or groups.
type completionSource struct {
	card   bool
	acct   string
	filter map[string]any
}

// startsAWord says whether a folded text begins with the folded start, or one of its words does.
func startsAWord(h, start string) bool {
	if strings.HasPrefix(h, start) {
		return true
	}
	// A word starts after anything that is neither a letter nor a digit: a space, a dot, a dash, an at sign, an apostrophe.
	for i := range h {
		if i == 0 {
			continue
		}
		prev, _ := utf8.DecodeLastRuneInString(h[:i])
		if !unicode.IsLetter(prev) && !unicode.IsDigit(prev) && strings.HasPrefix(h[i:], start) {
			return true
		}
	}
	return false
}

// typedStart is what was typed, folded: the text, and its words.
type typedStart struct {
	full  string
	words []string
}

func typedOf(t string) typedStart {
	f := fmail.Fold(t)
	return typedStart{full: f, words: strings.Fields(f)}
}

// matches says whether every word typed begins a word of one of the texts (the name, a nickname, the address).
func (t typedStart) matches(texts []string) bool {
	for _, w := range t.words {
		if !slices.ContainsFunc(texts, func(h string) bool { return startsAWord(h, w) }) {
			return false
		}
	}
	return len(t.words) > 0
}

// completionProperties are what the completion reads of a card: the list's, and the nicknames, which the start may name.
var completionProperties = append(slices.Clone(listProperties), "nicknames")

// completionOf are the addresses a name, its nicknames and its addresses give for what was typed, the best first (rank 0: the name, a nickname
// or the address begins with all of it). Every word typed must begin a word of the name, a nickname or the address.
func completionOf(name string, nicknames, emails []string, typed typedStart) (out []fmail.Address, ranks []int) {
	texts := []string{fmail.Fold(name)}
	for _, n := range nicknames {
		texts = append(texts, fmail.Fold(n))
	}
	for _, e := range emails {
		e = strings.TrimSpace(e)
		if a, err := mail.ParseAddress(e); err != nil || a.Address != e {
			continue // only an address that can be written to
		}
		withAddress := append(slices.Clone(texts), fmail.Fold(e))
		if !typed.matches(withAddress) {
			continue
		}
		rank := 1
		if slices.ContainsFunc(withAddress, func(h string) bool { return strings.HasPrefix(h, typed.full) }) {
			rank = 0
		}
		out, ranks = append(out, fmail.Address{Name: name, Email: e}), append(ranks, rank)
		if len(out) == completionCard {
			break
		}
	}
	return out, ranks
}

// Contacts completes the start of a name or an address: the contacts of the account first, then those shared with it, then the directory.
// A source that fails (a share that went away, the directory) leaves the others; when all fail, the error is given.
func (s *Store) Contacts(ctx context.Context, start string) ([]fmail.Address, error) {
	t := queryText(start)
	if t == "" {
		return nil, nil
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	var sources []completionSource
	if j.contactsOffered() {
		for _, a := range j.contactAccounts() {
			sources = append(sources, completionSource{card: true, acct: a, filter: map[string]any{"operator": "OR", "conditions": []any{
				map[string]any{"name": t}, map[string]any{"nickname": t}, map[string]any{"email": t}}}})
		}
	}
	if _, ok := j.Capabilities[capPrincipals]; ok {
		for _, kind := range []string{"individual", "group"} {
			sources = append(sources, completionSource{acct: j.mailAccount(), filter: map[string]any{"text": t, "type": kind}})
		}
	}
	// Each source is a query and the get that follows it by back reference: a request holds as many pairs as the core's bound on calls
	// allows, never half of one.
	if len(sources) == 0 || j.maxCalls() < 2 {
		return nil, fmail.ErrNotOffered
	}
	typed := typedOf(t)
	var out []fmail.Address
	seen := map[string]bool{}
	answered, failed := 0, 0
	var last error
	for group := range slices.Chunk(sources, j.maxCalls()/2) {
		using, calls := []string{capCore}, []invocation{}
		for i, src := range group {
			q, g := "q"+strconv.Itoa(i), "g"+strconv.Itoa(i)
			if src.card {
				using = append(using, capContacts)
				calls = append(calls,
					call("ContactCard/query", map[string]any{"accountId": src.acct, "filter": src.filter, "limit": completionAsked,
						"sort": []any{map[string]any{"property": "name/surname"}, map[string]any{"property": "name/given"}}}, q),
					call("ContactCard/get", map[string]any{"accountId": src.acct, "properties": completionProperties,
						"#ids": map[string]any{"resultOf": q, "name": "ContactCard/query", "path": "/ids"}}, g))
			} else {
				using = append(using, capPrincipals)
				calls = append(calls,
					call("Principal/query", map[string]any{"accountId": src.acct, "filter": src.filter, "limit": completionAsked,
						"sort": []any{map[string]any{"property": "name"}}}, q),
					call("Principal/get", map[string]any{"accountId": src.acct, "properties": strings.Split(directoryProperties, ","),
						"#ids": map[string]any{"resultOf": q, "name": "Principal/query", "path": "/ids"}}, g))
			}
		}
		_, rs, err := s.api(ctx, slices.Compact(using), calls...)
		if err != nil {
			failed, last = failed+len(group), err
			continue
		}
		for i, src := range group {
			var found []fmail.Address
			var ranks []int
			if src.card {
				cards, err := cardsOf(rs[2*i+1])
				if err != nil {
					failed, last = failed+1, err
					continue
				}
				for _, c := range cards {
					contact := contactOf(c, src.acct, "", true)
					name := contact.NameFull
					if name == "" {
						name = contact.FullName()
					}
					var nicknames []string
					for _, n := range ordered(c.obj("nicknames")) {
						nicknames = append(nicknames, strOf(n["name"]))
					}
					as, rk := completionOf(name, nicknames, contact.Emails, typed)
					found, ranks = append(found, as...), append(ranks, rk...)
				}
			} else {
				var got struct {
					List []struct {
						Name  string  `json:"name"`
						Email *string `json:"email"`
					} `json:"list"`
				}
				if err := decode(rs[2*i+1], "Principal/get", &got); err != nil {
					failed, last = failed+1, err
					continue
				}
				for _, p := range got.List {
					if p.Email != nil {
						as, rk := completionOf(p.Name, nil, []string{*p.Email}, typed)
						found, ranks = append(found, as...), append(ranks, rk...)
					}
				}
			}
			answered++
			// In the source's order, those that begin with the start before those where a word does.
			order := make([]int, len(found))
			for k := range order {
				order[k] = k
			}
			slices.SortStableFunc(order, func(a, b int) int { return ranks[a] - ranks[b] })
			for _, k := range order {
				key := strings.ToLower(found[k].Email)
				if !seen[key] && len(out) < completionMax {
					seen[key] = true
					out = append(out, found[k])
				}
			}
		}
	}
	if answered == 0 && failed > 0 {
		return nil, last
	}
	return out, nil
}

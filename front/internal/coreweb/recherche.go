// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The search of the front is a line of words, as Zimbra's is: operators (de:, à:, objet:, dans:, avant:, après:, taille:,
// a:pj, est:…), NOT or a minus, quotes. The core searches with the conditions of an Email/query filter (RFC 8621, 4.4.1):
// each word becomes one, and they hold together. What the core has no condition for is refused, in a word the page
// can show (ErrSearchTerm), and not left out in silence.
//
// What is missing: the start of a word. « agricol » does not find « agricole » (the core reads the words of its text
// index whole, with no star): the front adds that star for Zimbra, and for the core it cannot. See the plan, W1.

// ErrSearchTerm says a word of the query that the core cannot search.
var ErrSearchTerm = mail.ErrNotOffered

// ErrSearchRefused is a line the core would not take: more words than its bounds, or a condition it does not understand.
// It is not a failure of the core.
var ErrSearchRefused = mail.ErrBadSearch

// searchError reads the refusal of an Email/query: its two arguments errors (RFC 8620, 5.5) say the line, not a fault.
func searchError(err error) error {
	var me *MethodError
	if errors.As(err, &me) && (me.Type == "invalidArguments" || me.Type == "unsupportedFilter") {
		return ErrSearchRefused
	}
	return err
}

// keywordOf are the states est:… that are keywords of a message (RFC 8621, 4.1.1, and the common ones).
var stateKeywords = map[string]struct {
	keyword string
	not     bool
}{
	"nonlu": {kwSeen, true}, "lu": {kwSeen, false}, "suivi": {kwFlagged, false}, "nonsuivi": {kwFlagged, true},
	"repondu": {"$answered", false}, "nonrepondu": {"$answered", true}, "transfere": {"$forwarded", false},
	"nontransfere": {"$forwarded", true}, "brouillon": {kwDraft, false},
}

// searchOperators are the words before the colon, folded, and what they mean here.
var searchOperators = map[string]string{
	"de": "from", "from": "from", "cc": "cc", "bcc": "bcc", "a": "to", "à": "to", "to": "to", "objet": "subject", "subject": "subject",
	"dans": "in", "in": "in", "inid": "in", "avant": "before", "before": "before", "apres": "after", "après": "after", "after": "after",
	"taille": "size", "size": "size", "etiquette": "tag", "étiquette": "tag", "tag": "tag", "pj": "attachment", "corps": "body", "body": "body",
}

// searchFilter turns the query into a filter of Email/query, and says the folders the search leaves out when the
// query names none.
func (s *Store) searchFilter(m *folderMap, query string, now time.Time) (map[string]any, error) {
	return s.searchFilterIn(m, query, now, false, false)
}

// searchFilterIn is the filter of a search; junk and trash say that the account wants them searched too (searchJunk, searchTrash): without
// them, a search that names no folder leaves them out.
func (s *Store) searchFilterIn(m *folderMap, query string, now time.Time, junk, trash bool) (map[string]any, error) {
	var conds []any
	negated := false
	namesFolder := false
	for _, w := range mail.QueryWords(query) {
		switch low := strings.ToLower(w); {
		case low == "not" || low == "-":
			negated = true
			continue
		case low == "and": // the conditions of a filter hold together already
			continue
		case w == "OR" || parenthesis(w):
			// Zimbra's OR (in capitals: « or » is a word) and its parentheses have no filter here: said, and not read as
			// words of the text.
			return nil, ErrSearchTerm
		}
		c, in, err := s.searchTerm(m, w, now)
		if err != nil {
			return nil, err
		}
		out := negated || strings.HasPrefix(w, "-")
		// A folder that the query leaves out does not bring the trash in.
		namesFolder = namesFolder || in && !out
		if c == nil {
			negated = false
			continue
		}
		if out {
			c = without(c)
		}
		negated = false
		conds = append(conds, c)
	}
	if len(conds) == 0 {
		return nil, nil
	}
	if !namesFolder {
		// As the account's search leaves out the trash and junk unless the account asked for them (searchTrash, searchJunk).
		var left []string
		for _, id := range []string{"3", "4"} {
			if id == "3" && trash || id == "4" && junk {
				continue
			}
			if b, ok := m.core(id); ok {
				left = append(left, b.ID)
			}
		}
		if len(left) > 0 {
			conds = append(conds, map[string]any{"inMailboxOtherThan": left})
		}
	}
	if len(conds) == 1 {
		return conds[0].(map[string]any), nil
	}
	return map[string]any{"operator": "AND", "conditions": conds}, nil
}

// searchTerm is the condition of one word, and whether it names a folder.
func (s *Store) searchTerm(m *folderMap, word string, now time.Time) (map[string]any, bool, error) {
	w := strings.TrimLeft(word, "-")
	folded := mail.Fold(w)
	switch {
	case folded == "a:pj":
		return map[string]any{"hasAttachment": true}, false, nil
	case strings.HasPrefix(folded, "est:"):
		state := strings.TrimPrefix(folded, "est:")
		if k, ok := stateKeywords[state]; ok {
			if k.not {
				return map[string]any{"notKeyword": k.keyword}, false, nil
			}
			return map[string]any{"hasKeyword": k.keyword}, false, nil
		}
		return nil, false, ErrSearchTerm
	}
	op, value, ok := strings.Cut(w, ":")
	if !ok || value == "" {
		return plainWord(w), false, nil
	}
	switch searchOperators[strings.ToLower(op)] {
	case "from", "to", "cc", "bcc", "subject", "body": // body: the text of the body parts (RFC 8621, 4.4.1)
		return map[string]any{searchOperators[strings.ToLower(op)]: unquote(value)}, false, nil
	case "in":
		b, found, err := folderNamed(m, unquote(value))
		if err != nil {
			return nil, true, err
		}
		if !found {
			return map[string]any{"inMailbox": "none"}, true, nil
		}
		return map[string]any{"inMailbox": b}, true, nil
	case "tag":
		t, err := tagNamed(m, unquote(value))
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"hasKeyword": t.Keyword}, false, nil
	case "before", "after":
		t, ok := mail.ReadDate(unquote(value), now)
		if !ok {
			return nil, false, ErrSearchTerm
		}
		return map[string]any{searchOperators[strings.ToLower(op)]: t.UTC().Format(time.RFC3339)}, false, nil
	case "size":
		n, smaller, ok := mail.ReadSize(unquote(value))
		if !ok {
			return nil, false, ErrSearchTerm
		}
		if smaller {
			return map[string]any{"maxSize": n}, false, nil
		}
		return map[string]any{"minSize": n}, false, nil
	}
	// A kind of attachment, an operator of Zimbra's own (is:, has:, larger:…): no condition of the core says it.
	if _, known := searchOperators[strings.ToLower(op)]; known || isZimbraOperator(op) {
		return nil, false, ErrSearchTerm
	}
	// A word with a colon the grammar does not know is text, as a quoted one is.
	return plainWord(w), false, nil
}

// without is the condition that leaves out what c finds: notKeyword for a keyword (RFC 8621, 4.4.1), NOT around the rest.
func without(c map[string]any) map[string]any {
	if k, ok := c["hasKeyword"].(string); ok && len(c) == 1 {
		return map[string]any{"notKeyword": k}
	}
	return map[string]any{"operator": "NOT", "conditions": []any{c}}
}

// errUnknownTag is a label the line names and the account does not have. Zimbra refuses the same line (NO_SUCH_TAG), and the
// front says it so: it does not give the whole mailbox, or nothing, without a word.
func errUnknownTag(name string) error {
	return mail.Say(i18n.Errorf("The label “%s” does not exist.", name))
}

// tagNamed finds the label a search names. The core tells two labels apart by their names lower-cased only (« Ete » and « Été » are
// two), so the exact name comes first (case aside, as tagByName does); then the name without its accents, if one label only has it;
// two that have it are ambiguous, and neither is taken (as a folder two share). Without the core's labels the word is not offered.
func tagNamed(m *folderMap, name string) (coreTag, error) {
	if !m.hasTags {
		return coreTag{}, ErrSearchTerm
	}
	if t, ok := m.tagByName(name); ok {
		return t, nil
	}
	var same []coreTag
	for _, t := range m.tags {
		if t.shown() && mail.Fold(t.Name) == mail.Fold(name) {
			same = append(same, t)
		}
	}
	switch len(same) {
	case 0:
		return coreTag{}, errUnknownTag(name)
	case 1:
		return same[0], nil
	}
	return coreTag{}, ErrSearchTerm
}

// parenthesis says whether a word has a parenthesis outside its quotes: "(urgent)" and objet:"(urgent)" are text, (a
// is not. A backslash escapes the next character in quotes, as QueryWords reads them.
func parenthesis(w string) bool {
	quoted, escaped := false, false
	for _, r := range w {
		switch {
		case escaped:
			escaped = false
		case quoted && r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case !quoted && (r == '(' || r == ')'):
			return true
		}
	}
	return false
}

func isZimbraOperator(op string) bool {
	switch strings.ToLower(op) {
	case "is", "has", "larger", "smaller", "attachment", "content", "body", "tofrom", "date", "type":
		return true
	}
	return false
}

// plainWord is a word of the text: its subject, its addresses and its body, as the core's text index reads them. A
// quoted value stays a phrase.
func plainWord(w string) map[string]any { return map[string]any{"text": w} }

func unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return strings.ReplaceAll(v[1:len(v)-1], `\"`, `"`)
	}
	return v
}

// folderNamed finds the folder a word of dans: names: its path (/Projets/2026), its name or its identifier, without the
// accents or the case, or one of the system folders by the name of its role in English or in French. A path is one
// folder; a name that two folders share is refused, as ambiguous (ErrSearchTerm), and not given to either.
func folderNamed(m *folderMap, name string) (string, bool, error) {
	want := strings.Trim(mail.Fold(name), "/")
	alias := map[string]string{"inbox": "2", "reception": "2", "boite de reception": "2", "trash": "3", "corbeille": "3", "junk": "4",
		"spam": "4", "indesirables": "4", "sent": "5", "envoyes": "5", "drafts": "6", "brouillons": "6"}
	if id, ok := alias[want]; ok {
		if b, ok := m.core(id); ok {
			return b.ID, true, nil
		}
	}
	byCore := map[string]coreMailbox{}
	for _, b := range m.boxes {
		byCore[b.ID] = b
	}
	pathOf := func(b coreMailbox) string {
		p := mail.Fold(b.Name)
		for depth := 0; b.ParentID != nil && depth < 32; depth++ {
			if b, _ = byCore[*b.ParentID]; b.ID == "" {
				break
			}
			p = mail.Fold(b.Name) + "/" + p
		}
		return p
	}
	var byName, byPath []string
	for front, b := range m.toCore {
		if b.shared { // a search covers the token's own account
			continue
		}
		switch {
		case front == name:
			return b.ID, true, nil
		case pathOf(b) == want:
			byPath = append(byPath, b.ID)
		case mail.Fold(b.Name) == want:
			byName = append(byName, b.ID)
		}
	}
	switch {
	case len(byPath) == 1:
		return byPath[0], true, nil
	case len(byPath) > 1:
		return "", false, ErrSearchTerm
	case len(byName) == 1:
		return byName[0], true, nil
	case len(byName) > 1:
		return "", false, ErrSearchTerm
	}
	return "", false, nil
}

// Search searches the whole account. The conversations come newest first, each shown in the folder of its newest
// message.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]mail.Conversation, error) {
	j, m, err := s.mailboxes(ctx)
	if err != nil {
		return nil, err
	}
	var junk, trash bool // what the account chose, if the core keeps it
	if p, offered, err := s.prefsFor(ctx); err == nil && offered {
		junk, trash = p.SearchJunk != nil && *p.SearchJunk, p.SearchTrash != nil && *p.SearchTrash
	}
	filter, err := s.searchFilterIn(m, query, time.Now(), junk, trash)
	if err != nil {
		return nil, err
	}
	if filter == nil {
		return nil, nil
	}
	return s.page(ctx, j, m, "", filter, "", 0, limit)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The filters of a search's results, as Classic's panel (ZmSearchResultsFilterPanel): three that
// switch on and off (unread, followed, with an attachment), and menus for the kind of attachment,
// the size, the state, the date, the folder and the label. Each one is a link to the same search
// with its term added, in the front's syntax: the query stays the one place that says what is
// searched, and it can be saved, shared or typed again. Within a menu, a choice replaces the one
// made before.

// FilterLink is a filter, and the search it leads to.
type FilterLink struct {
	Label string
	Link  string
	On    bool
}

// FilterMenu is a menu of filters: Current names the choice in force, Clear leads to the search
// without it, under ClearLabel.
type FilterMenu struct {
	Name       string
	Current    string
	Clear      string
	ClearLabel string
	Choices    []FilterLink
}

// SearchFiltersView is the filter bar of a search's results.
type SearchFiltersView struct {
	Toggles []FilterLink
	Menus   []FilterMenu
}

// filterChoice is one choice of a menu, with its term in the front's French syntax and in Zimbra's
// own words, which the page writes when it speaks any other language: the search reads both.
type filterChoice struct{ label, term, english string }

// termIn is the term of the choice in the language of the page.
func (c filterChoice) termIn(l *i18n.Lang) string {
	if l.Code() == "fr" || c.english == "" {
		return c.term
	}
	return c.english
}

// filterGroup is a set of filters that exclude one another: owns says whether a word of the query
// is one of them, so that choosing another replaces it.
type filterGroup struct {
	name, all string
	choices   []filterChoice
	owns      func(folded string) bool
}

// filterToggle is a filter that switches: on when the query has its term, or Zimbra's word for it.
type filterToggle struct {
	label, term, english string
	same                 []string
	owns                 func(folded string) bool
}

func prefixed(prefixes ...string) func(string) bool {
	return func(w string) bool {
		w = strings.TrimPrefix(w, "-")
		return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(w, p) })
	}
}

func among(words ...string) func(string) bool {
	return func(w string) bool { return slices.Contains(words, strings.TrimPrefix(w, "-")) }
}

// The three filters that switch. Switched on, the unread one replaces est:lu; off, it takes it away
// too.
var filterToggles = []filterToggle{
	{i18n.Mark("Unread"), "est:nonlu", "is:unread", []string{"est:nonlu", "is:unread"}, among("est:nonlu", "est:lu", "is:unread", "is:read")},
	{i18n.Mark("Flagged"), "est:suivi", "is:flagged", []string{"est:suivi", "is:flagged"}, among("est:suivi", "est:nonsuivi", "is:flagged", "is:unflagged")},
	{i18n.Mark("Attachment"), "a:pj", "has:attachment", []string{"a:pj", "has:attachment"}, among("a:pj", "has:attachment")},
}

// The kinds of attachment, sizes and states offered: the attachment kinds Classic lists most
// (ZmAttachmentTypeList._isSupportedType) and its states (ZmParsedQuery.IS_VALUES) but those of the
// switches and those about the account's addresses.
var (
	kindsFilter = []filterChoice{{i18n.Mark("PDF"), "pj:pdf", "attachment:pdf"}, {i18n.Mark("Word"), "pj:word", "attachment:word"}, {i18n.Mark("Excel"), "pj:excel", "attachment:excel"},
		{i18n.Mark("PowerPoint"), "pj:powerpoint", "attachment:powerpoint"}, {i18n.Mark("Images"), "pj:image", "attachment:image"}, {i18n.Mark("Text"), "pj:texte", "attachment:text"},
		{i18n.Mark("Zip archives"), "pj:zip", "attachment:zip"}, {i18n.Mark("Attached mails"), "pj:mail", "attachment:mail"},
		{i18n.Mark("Invitations"), "pj:invitation", "attachment:invitation"}, {i18n.Mark("Audio"), "pj:audio", "attachment:audio"}, {i18n.Mark("Video"), "pj:video", "attachment:video"}}
	sizesFilter = []filterChoice{{i18n.Mark("Over 100 KB"), "taille:>100Ko", "size:>100KB"}, {i18n.Mark("Over 1 MB"), "taille:>1Mo", "size:>1MB"},
		{i18n.Mark("Over 5 MB"), "taille:>5Mo", "size:>5MB"}, {i18n.Mark("Over 10 MB"), "taille:>10Mo", "size:>10MB"},
		{i18n.Mark("Under 100 KB"), "taille:<100Ko", "size:<100KB"}, {i18n.Mark("Under 1 MB"), "taille:<1Mo", "size:<1MB"}}
	statesFilter = []filterChoice{{i18n.Mark("Replied"), "est:repondu", "is:replied"}, {i18n.Mark("Not replied"), "est:nonrepondu", "is:unreplied"},
		{i18n.Mark("Forwarded"), "est:transfere", "is:forwarded"}, {i18n.Mark("Not forwarded"), "est:nontransfere", "is:unforwarded"},
		{i18n.Mark("Sent by me"), "est:envoye", "is:sent"}, {i18n.Mark("Received"), "est:recu", "is:received"}, {i18n.Mark("Draft"), "est:brouillon", "is:draft"},
		{i18n.Mark("Invitation"), "est:invitation", "is:invite"}}
)

// statesOwned are the states of the menu, and Zimbra's words for them.
var statesOwned = among("est:repondu", "est:nonrepondu", "est:transfere", "est:nontransfere", "est:envoye", "est:recu",
	"est:brouillon", "est:invitation", "is:replied", "is:unreplied", "is:forwarded", "is:unforwarded", "is:sent", "is:received",
	"is:draft", "is:invite")

// folderSearchID is the identifier of a folder that can narrow a search: a mail folder of the
// account or of a share, not a label nor the followed.
var folderSearchID = regexp.MustCompile(`^(?:[0-9a-f-]+:)?(?:\d+|[0-9a-f-]{36})$`)

// searchFilters prepares the filter bar of a query, its dates counted from now, in the language l: its
// labels, and the terms it adds to the query, in the front's French syntax or in Zimbra's words.
func (s *Server) searchFilters(l *i18n.Lang, q string, folders []mail.Folder, now time.Time) *SearchFiltersView {
	words := mail.QueryWords(q)
	link := func(owns func(string) bool, term string) string {
		var kept []string
		for _, w := range words {
			if !owns(mail.Fold(w)) {
				kept = append(kept, w)
			}
		}
		if term != "" {
			kept = append(kept, term)
		}
		if len(kept) == 0 { // nothing left to search: back to the box
			return s.prefix + "/"
		}
		return s.prefix + "/recherche?q=" + url.QueryEscape(strings.Join(kept, " "))
	}
	current := func(owns func(string) bool) string {
		for _, w := range words {
			if owns(mail.Fold(w)) {
				return w
			}
		}
		return ""
	}
	v := &SearchFiltersView{}
	for _, t := range filterToggles {
		term := t.term
		if l.Code() != "fr" {
			term = t.english
		}
		f := FilterLink{Label: l.T(t.label), On: slices.ContainsFunc(words, func(w string) bool { return slices.Contains(t.same, mail.Fold(w)) })}
		if f.On {
			f.Link = link(t.owns, "")
		} else {
			f.Link = link(t.owns, term)
		}
		v.Toggles = append(v.Toggles, f)
	}
	// A date is written day first in French, and as 2026-11-12 in any other language: the same
	// everywhere, and what Zimbra's own syntax reads.
	date, after, before := func(t time.Time) string { return t.Format("2006-01-02") }, "after:", "before:"
	if l.Code() == "fr" {
		date, after, before = func(t time.Time) string { return t.Format("02/01/2006") }, "après:", "avant:"
	}
	day := func(n int) string { return date(now.AddDate(0, 0, -n)) }
	year := date(now.AddDate(-1, 0, 0))
	groups := []filterGroup{
		{name: i18n.Mark("Type"), all: i18n.Mark("All types"), choices: kindsFilter, owns: prefixed("pj:", "attachment:")},
		{name: i18n.Mark("Size"), all: i18n.Mark("All sizes"), choices: sizesFilter, owns: prefixed("taille:", "larger:", "smaller:", "size:")},
		{name: i18n.Mark("State"), all: i18n.Mark("All states"), choices: statesFilter, owns: statesOwned},
		{name: i18n.Mark("Date"), all: i18n.Mark("All dates"), choices: []filterChoice{{i18n.Mark("Today"), after + day(0), ""}, {i18n.Mark("Last 7 days"), after + day(7), ""},
			{i18n.Mark("Last 30 days"), after + day(30), ""}, {i18n.Mark("Last 12 months"), after + year, ""}, {i18n.Mark("More than a year"), before + year, ""}},
			owns: prefixed("apres:", "avant:", "after:", "before:", "date:")},
	}
	var inFolders, withTags []filterChoice
	for _, f := range folders {
		switch {
		case f.IsTag:
			tag := "étiquette:"
			if l.Code() != "fr" {
				tag = "tag:"
			}
			withTags = append(withTags, filterChoice{f.Name, tag + quoteTerm(f.Name), ""})
		case f.View == "" && folderSearchID.MatchString(f.ID) && (!f.Share || s.offers(mail.UnofferedSharedSearch)): // a source that searches its account alone has no use for a share's folder
			inFolders = append(inFolders, filterChoice{f.Name, "inid:" + f.ID, ""})
		}
	}
	if len(inFolders) > 0 {
		groups = append(groups, filterGroup{name: i18n.Mark("Folder"), all: i18n.Mark("All folders"), choices: inFolders, owns: prefixed("inid:", "dans:", "in:")})
	}
	if len(withTags) > 0 {
		groups = append(groups, filterGroup{name: i18n.Mark("Label"), all: i18n.Mark("All labels"), choices: withTags, owns: prefixed("etiquette:", "tag:")})
	}
	for _, g := range groups {
		m := FilterMenu{Name: l.T(g.name), Clear: link(g.owns, ""), ClearLabel: l.T(g.all)}
		chosen := current(g.owns)
		for _, c := range g.choices {
			on := chosen != "" && (mail.Fold(chosen) == mail.Fold(c.term) || c.english != "" && mail.Fold(chosen) == mail.Fold(c.english))
			label := c.label
			if g.name != "Folder" && g.name != "Label" { // the names of the account's folders and labels are its own
				label = l.T(c.label)
			}
			if on {
				m.Current = label
			}
			m.Choices = append(m.Choices, FilterLink{Label: label, Link: link(g.owns, c.termIn(l)), On: on})
		}
		if chosen != "" && m.Current == "" {
			m.Current = chosen // typed, not offered: shown as typed
		}
		v.Menus = append(v.Menus, m)
	}
	return v
}

// quoteTerm quotes a value with spaces, quotes, parentheses or backslashes, as Zimbra's syntax
// reads it, and as mail.QueryWords cuts it: inside the quotes, a backslash escapes what follows.
func quoteTerm(v string) string {
	if !strings.ContainsAny(v, " \t\"()\\") {
		return v
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

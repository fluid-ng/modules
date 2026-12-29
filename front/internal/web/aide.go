// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// HelpKey is one of the keys of a line of the help, or one of the words between them.
type HelpKey struct {
	Text string
	Word bool // « or », « then », « to »: a word, not a key
}

// HelpRow is a line of the help.
type HelpRow struct {
	Keys  []HelpKey
	What  string
	Needs string // a mail.Unoffered… key: the line is left out for a source that does not hold it
}

// HelpGroup gathers the keys of one part of the interface.
type HelpGroup struct {
	Title, Note string
	Rows        []HelpRow
}

// HelpOperator is a search criterion.
type HelpOperator struct{ Name, What, Example string }

// keys is a line of the help: what the keys do, in English, and the keys, in English too. « or »,
// « then » and « to » are the words between them.
func keys(what string, k ...string) HelpRow {
	row := HelpRow{What: what}
	for _, t := range k {
		row.Keys = append(row.Keys, HelpKey{Text: t, Word: t == "or" || t == "then" || t == "to"})
	}
	return row
}

var helpPalette = []HelpRow{
	keys(i18n.Mark("Open the search, from anywhere"), "/", i18n.Mark("or"), "⌘", "K"),
	keys(i18n.Mark("Search for the text typed, in every folder"), "↵"),
	keys(i18n.Mark("Choose a line, then ↵ to open or run it"), "↑", "↓"),
	keys(i18n.Mark("Refine: the active line becomes a criterion, the sender of a message for instance"), "⇥"),
	keys(i18n.Mark("Close"), "Esc"),
}

// helpOperator is a criterion in both of its writings: the French one the front has always read, and
// Zimbra's own, which it reads as well. The help shows the one of the language of the page.
type helpOperator struct{ french, english HelpOperator }

var helpOperators = []helpOperator{
	{HelpOperator{"de:", i18n.Mark("Sender"), "de:qonto"}, HelpOperator{"from:", i18n.Mark("Sender"), "from:qonto"}},
	{HelpOperator{"à:", i18n.Mark("Recipient"), "à:compta"}, HelpOperator{"to:", i18n.Mark("Recipient"), "to:accounts"}},
	{HelpOperator{"objet:", i18n.Mark("Subject"), "objet:facture"}, HelpOperator{"subject:", i18n.Mark("Subject"), "subject:invoice"}},
	{HelpOperator{"dans:", i18n.Mark("Folder"), "dans:Archives"}, HelpOperator{"in:", i18n.Mark("Folder"), "in:Archives"}},
	{HelpOperator{"étiquette:", i18n.Mark("Label"), "étiquette:Finance"}, HelpOperator{"tag:", i18n.Mark("Label"), "tag:Finance"}},
	{HelpOperator{"a:pj", i18n.Mark("With an attachment"), "facture a:pj"}, HelpOperator{"has:attachment", i18n.Mark("With an attachment"), "invoice has:attachment"}},
	{HelpOperator{"pj:", i18n.Mark("Type of attachment: pdf, word, excel, powerpoint, image, text, zip, mail, invitation, audio, video"), "pj:pdf"},
		HelpOperator{"attachment:", i18n.Mark("Type of attachment: pdf, word, excel, powerpoint, image, text, zip, mail, invitation, audio, video"), "attachment:pdf"}},
	{HelpOperator{"taille:", i18n.Mark("Size, larger (>) or smaller (<), in KB or MB"), "taille:>2Mo"}, HelpOperator{"size:", i18n.Mark("Size, larger (>) or smaller (<), in KB or MB"), "size:>2MB"}},
	{HelpOperator{"est:nonlu, est:lu, est:suivi, est:nonsuivi", i18n.Mark("Read, flagged"), "est:nonlu"}, HelpOperator{"is:unread, is:read, is:flagged, is:unflagged", i18n.Mark("Read, flagged"), "is:unread"}},
	{HelpOperator{"est:repondu, est:transfere, est:envoye, est:recu, est:brouillon, est:invitation", i18n.Mark("State of the message; is:unreplied and is:unforwarded for the opposite"), "est:repondu"},
		HelpOperator{"is:replied, is:forwarded, is:sent, is:received, is:draft, is:invite", i18n.Mark("State of the message; is:unreplied and is:unforwarded for the opposite"), "is:replied"}},
	{HelpOperator{"avant:, après:", i18n.Mark("Date"), "après:12/11"}, HelpOperator{"before:, after:", i18n.Mark("Date"), "after:2026-11-12"}},
	{HelpOperator{"-", i18n.Mark("Leave out what follows"), "facture -a:pj"}, HelpOperator{"-", i18n.Mark("Leave out what follows"), "invoice -has:attachment"}},
}

// keyNames are the keys of a keyboard whose names are said in another language: English is their own text, and
// a language that says them differently has them under "key:" and their name. A key name is not a sentence:
// "Home" is a phone in the interface's translations.
var keyNames = map[string]string{"Esc": i18n.Mark("key:Esc"), "Home": i18n.Mark("key:Home"), "End": i18n.Mark("key:End"),
	"Space": i18n.Mark("key:Space"), "Shift": i18n.Mark("key:Shift"), "Del": i18n.Mark("key:Del")}

func keyName(l *i18n.Lang, name string) string {
	if k, ok := keyNames[name]; ok {
		if said := l.T(k); said != k {
			return said
		}
		return name
	}
	return l.T(name)
}

// helpOf is the help in the language of the page: the keys' names and words, the texts, and the criteria
// as that language writes them.
func (s *Server) helpOf(l *i18n.Lang) (palette []HelpRow, operators []HelpOperator, groups []HelpGroup) {
	modules := s.offers(mail.UnofferedFiles) || s.offers(mail.UnofferedTasks) // otherwise « G then 1 to 5 » is « 1 to 3 »
	row := func(r HelpRow) HelpRow {
		if !modules && r.What == goModules {
			r = keys(i18n.Mark("Go to mail, calendar or contacts, in the order of the bar"), "G", i18n.Mark("then"), "1", i18n.Mark("to"), "3")
		}
		out := HelpRow{What: l.T(r.What), Keys: make([]HelpKey, len(r.Keys))}
		for i, k := range r.Keys {
			out.Keys[i] = HelpKey{Text: keyName(l, k.Text), Word: k.Word}
		}
		return out
	}
	rows := func(in []HelpRow) []HelpRow {
		out := make([]HelpRow, 0, len(in))
		for _, r := range in {
			if r.Needs == "" || s.offers(r.Needs) {
				out = append(out, row(r))
			}
		}
		return out
	}
	for _, o := range helpOperators {
		c := o.english
		if l.Code() == "fr" {
			c = o.french
		}
		operators = append(operators, HelpOperator{Name: c.Name, What: l.T(c.What), Example: c.Example})
	}
	for _, g := range helpGroups {
		out := HelpGroup{Title: l.T(g.Title), Rows: rows(g.Rows)}
		if g.Note != "" {
			out.Note = l.T(g.Note)
		}
		groups = append(groups, out)
	}
	return rows(helpPalette), operators, groups
}

var helpGroups = []HelpGroup{
	{Title: i18n.Mark("Everywhere"), Note: i18n.Mark("The keys of a single letter, digit or sign work unless they are turned off in the settings, under Keyboard shortcuts; the combinations with Ctrl, ⌘ or Alt stay."), Rows: []HelpRow{
		keys(i18n.Mark("Create what the module shows: message, event, contact, task, or drop files"), "C"),
		keys(i18n.Mark("Close what is open, or cancel a form"), "Esc"),
		keys(goModules, "G", i18n.Mark("then"), "1", i18n.Mark("to"), "5"),
		keys(i18n.Mark("Open the settings"), "G", i18n.Mark("then"), "R"),
		keys(i18n.Mark("Open this help"), "?"),
	}},
	{Title: i18n.Mark("Lists"), Note: i18n.Mark("In mail, contacts, tasks and files."), Rows: []HelpRow{
		keys(i18n.Mark("Next or previous line"), "J", "K", i18n.Mark("or"), "↓", "↑"),
		keys(i18n.Mark("One page down or up"), "Pg↓", "Pg↑"),
		keys(i18n.Mark("First or last line"), "Home", "End"),
		keys(i18n.Mark("Next or previous unread message, among those loaded"), "Shift", "J", i18n.Mark("or"), "Shift", "K"),
		keys(i18n.Mark("Tick everything, or untick everything"), "Shift", "X"),
	}},
	{Title: i18n.Mark("Go to a folder"), Note: i18n.Mark("In mail."), Rows: []HelpRow{
		keys(i18n.Mark("Inbox"), "G", i18n.Mark("then"), "I"),
		keys(i18n.Mark("Flagged"), "G", i18n.Mark("then"), "S"),
		keys(i18n.Mark("Drafts"), "G", i18n.Mark("then"), "B"),
		keys(i18n.Mark("Sent"), "G", i18n.Mark("then"), "E"),
		keys(i18n.Mark("Archives"), "G", i18n.Mark("then"), "A"),
		keys(i18n.Mark("Junk"), "G", i18n.Mark("then"), "J"),
		keys(i18n.Mark("Trash"), "G", i18n.Mark("then"), "C"),
		keys(i18n.Mark("Choose a label"), "G", i18n.Mark("then"), "L"),
	}},
	{Title: i18n.Mark("Reading|keys"), Rows: []HelpRow{
		keys(i18n.Mark("Scroll the message"), "Space", i18n.Mark("or"), "Shift", "Space"),
		keys(i18n.Mark("Next or previous message of the thread, ↵ to unfold it"), "N", "P"),
		keys(i18n.Mark("Unfold or fold everything"), ";"),
	}},
	{Title: i18n.Mark("Act on a mail"), Note: i18n.Mark("With mails ticked, E, S, U, # and Del apply to the whole selection."), Rows: []HelpRow{
		keys(i18n.Mark("Reply"), "R"),
		keys(i18n.Mark("Reply all"), "A"),
		keys(i18n.Mark("Forward"), "F"),
		keys(i18n.Mark("Send again, as a new draft"), "W"),
		keys(i18n.Mark("Archive"), "E"),
		keys(i18n.Mark("Flag, or unflag"), "S"),
		keys(i18n.Mark("Mark as read or unread"), "U"),
		keys(i18n.Mark("Apply a label"), "L"),
		keys(i18n.Mark("Move"), "V"),
		keys(i18n.Mark("Move to the trash, or delete for good from the trash"), "#", i18n.Mark("or"), "Del"),
		keys(i18n.Mark("Mark as junk, or take it out of the junk"), "!"),
		keys(i18n.Mark("Print the open conversation, with its headers"), "⌘", "P"),
		need(mail.UnofferedTasks, keys(i18n.Mark("Create a task"), "T")),
		keys(i18n.Mark("Tick the current line, Shift + click for a range, Esc to untick everything"), "X"),
	}},
	{Title: i18n.Mark("Write"), Rows: []HelpRow{
		keys(i18n.Mark("In a message as text, send, can be undone for 10 seconds"), "⌘", "↵"),
		keys(i18n.Mark("Close the panel: the draft is kept"), "Esc"),
		keys(i18n.Mark("Browse the address suggestions"), "↑", "↓"),
		keys(i18n.Mark("Choose the suggestion"), "↵", i18n.Mark("or"), "⇥"),
		keys(i18n.Mark("Confirm the address typed"), ",", i18n.Mark("or"), ";"),
		keys(i18n.Mark("Remove the last recipient"), "⌫"),
	}},
	{Title: i18n.Mark("Calendar"), Rows: []HelpRow{
		keys(i18n.Mark("Back to today"), "T"),
		keys(i18n.Mark("Previous or next period"), "←", "→"),
		keys(i18n.Mark("Edit the open event"), "E"),
	}},
	{Title: i18n.Mark("Contacts"), Rows: []HelpRow{
		keys(i18n.Mark("Write to the contact or the group"), "R"),
		keys(i18n.Mark("Edit"), "E"),
		keys(i18n.Mark("Delete"), "#"),
	}},
	{Title: i18n.Mark("Tasks"), Rows: []HelpRow{
		keys(i18n.Mark("Complete or reopen"), "T"),
		keys(i18n.Mark("Edit"), "E"),
		keys(i18n.Mark("Delete"), "#"),
	}},
	{Title: i18n.Mark("Files"), Rows: []HelpRow{
		keys(i18n.Mark("Move to the trash"), "#"),
	}},
}

// goModules is the line of the help for the keys that go to a module: « 1 to 5 » when the source holds the files and the tasks.
var goModules = i18n.Mark("Go to mail, calendar, contacts, files or tasks, in the order of the bar")

// need says that a line of the help is for a source that holds what the key names (mail.Unoffered…).
func need(key string, r HelpRow) HelpRow {
	r.Needs = key
	return r
}

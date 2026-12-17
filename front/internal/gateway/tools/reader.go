// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
)

// The modules' tools: a thread, the account's contacts and the domain's directory, read through
// core.Reader. A core without it (soapcore) answers capability_missing.

// maxWords bounds the words of a search of the contacts or of the directory: the Go core takes 32
// terms at most in a filter of its contacts.
const maxWords = 32

// The bounds of a card's and an entry's texts, in characters: the core cuts a card's at
// core.MaxContactText bytes already.
const (
	maxContact     = core.MaxContactText
	maxKind        = 40
	maxDescription = 300
)

type threadArgs struct {
	ID string `json:"id"`
}

type contactArgs struct {
	ID string `json:"id"`
}

// listArgs are the arguments of a search of the contacts or of the directory.
type listArgs struct {
	Text   string `json:"text"`
	Limit  *int   `json:"limit"`
	Cursor string `json:"cursor"`
}

// fields names the fields a search used, for the journal: names only, never values.
func (a listArgs) fields() []string {
	var out []string
	if a.Text != "" {
		out = append(out, "text")
	}
	if a.Cursor != "" {
		out = append(out, "cursor")
	}
	return out
}

type threadItem struct {
	ID    string       `json:"id"`
	Items []headerItem `json:"items"`
}

type labelledItem struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

type contactItem struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Emails        []labelledItem `json:"emails"`
	Phones        []labelledItem `json:"phones"`
	Organizations []string       `json:"organizations"`
	Truncated     bool           `json:"truncated"` // a value or a list was cut
}

type entryItem struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Address     string `json:"address,omitempty"`
	Description string `json:"description,omitempty"`
}

// reader is the mailbox's core.Reader.
func (env *Env) reader() (core.Reader, *Problem) {
	r, ok := env.Mailbox.(core.Reader)
	if !ok {
		return nil, NewProblem(CodeCapabilityMissing, "")
	}
	return r, nil
}

// inItemThread says whether env.Item is a message of a thread, among its newest core.MaxThread,
// whatever the perimeter says of them. A thread the core does not find holds nothing, nor does a
// core without threads.
func (env *Env) inItemThread(ctx context.Context, thread string) (bool, *Problem) {
	r, p := env.reader()
	if thread == "" || p != nil {
		return false, nil
	}
	t, err := r.Thread(ctx, thread)
	switch {
	case errors.Is(err, core.ErrNotFound):
		return false, nil
	case err != nil:
		return false, coreProblem(err)
	case t.ID != thread:
		env.alarm(AlarmCoreIdentifier)
		return false, NewProblem(CodeUnavailable, "")
	}
	return holds(t, env.Item), nil
}

func holds(t core.Thread, id string) bool {
	return slices.ContainsFunc(t.Messages, func(h core.Header) bool { return h.ID == id })
}

// thread lists the messages of a thread the perimeter admits, by all their folders, and never says
// how many it leaves out. A thread none of whose messages it admits is not found.
func (env *Env) thread(ctx context.Context, a threadArgs) (Outcome, *Problem) {
	if a.ID == "" {
		return Outcome{}, NewProblem(CodeInvalidRequest, "id is required")
	}
	r, p := env.reader()
	if p != nil {
		return Outcome{}, p
	}
	account := env.Mailbox.Account().ID
	notFound := NewProblem(CodeNotFound, "")
	id, err := env.IDs.Open(opaque.Thread, account, a.ID)
	if err != nil {
		return Outcome{}, notFound
	}
	view, p := env.view(ctx)
	if p != nil {
		return Outcome{}, p
	}
	if view.Empty() {
		return Outcome{}, notFound
	}
	t, err := r.Thread(ctx, id)
	switch {
	case errors.Is(err, core.ErrNotFound):
		return Outcome{}, notFound
	case err != nil:
		return Outcome{}, coreProblem(err)
	case t.ID != id:
		env.alarm(AlarmCoreIdentifier)
		return Outcome{}, NewProblem(CodeUnavailable, "")
	case env.Item != "" && !holds(t, env.Item):
		// Under a ticket bound to a message, its thread alone.
		return Outcome{}, notFound
	}
	items := []headerItem{}
	for _, h := range t.Messages {
		switch {
		case !view.Admits(h):
		case !sealable(h.ID) || h.Thread != id:
			env.alarm(AlarmCoreIdentifier)
		default:
			items = append(items, env.header(h, view))
		}
	}
	if len(items) == 0 {
		return Outcome{}, notFound
	}
	value := threadItem{ID: env.IDs.Seal(opaque.Thread, account, id), Items: items}
	return Outcome{Value: value, Items: len(items)}, nil
}

// listQuery is a search of the contacts or of the directory, checked: its text, its page size, the
// core's cursor, and the key its cursors are sealed with.
type listQuery struct {
	text   string
	limit  int
	cursor string
	key    string
}

// listKey identifies a search of a tool by its text, page size and cursor aside.
func listKey(tool, text string) string {
	sum := sha256.Sum256([]byte(tool + "\x00" + text))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

func (env *Env) listQuery(tool, account string, a listArgs) (listQuery, *Problem) {
	text, p := field("text", a.Text)
	if p != nil {
		return listQuery{}, p
	}
	if len(strings.Fields(text)) > maxWords {
		return listQuery{}, NewProblem(CodeInvalidRequest, "text: 32 words at most")
	}
	q := listQuery{text: text, limit: DefaultResults, key: listKey(tool, a.Text)}
	if a.Limit != nil {
		if *a.Limit < 1 || *a.Limit > MaxResults {
			return listQuery{}, NewProblem(CodeInvalidRequest, "limit: from 1 to 50")
		}
		q.limit = *a.Limit
	}
	if a.Cursor != "" {
		if q.cursor, p = env.openCursor(account, q.key, a.Cursor); p != nil {
			return listQuery{}, p
		}
	}
	return q, nil
}

// page is a list's answer: its items, and the cursor of the next page, sealed.
func (env *Env) page(account string, q listQuery, items any, n int, next string, a listArgs) (Outcome, *Problem) {
	value := map[string]any{"items": items}
	if next != "" {
		cursor, p := env.sealCursor(account, q.key, next)
		if p != nil {
			return Outcome{}, p
		}
		value["next"] = cursor
	}
	return Outcome{Value: value, Items: n, Fields: a.fields()}, nil
}

// contacts searches the account's contacts, every address book of it.
func (env *Env) contacts(ctx context.Context, a listArgs) (Outcome, *Problem) {
	account := env.Mailbox.Account().ID
	q, p := env.listQuery(NameContactsSearch, account, a)
	if p != nil {
		return Outcome{}, p
	}
	r, p := env.reader()
	if p != nil {
		return Outcome{}, p
	}
	got, err := r.Contacts(ctx, core.ContactQuery{Text: q.text, Limit: q.limit, Cursor: q.cursor})
	if err != nil {
		return Outcome{}, coreProblem(err)
	}
	items := []contactItem{}
	for _, c := range got.Items[:min(len(got.Items), q.limit)] {
		if !sealable(c.ID) {
			env.alarm(AlarmCoreIdentifier)
			continue
		}
		items = append(items, env.contactOf(c, account))
	}
	return env.page(account, q, items, len(items), got.Next, a)
}

// contact reads one card of the account's contacts.
func (env *Env) contact(ctx context.Context, a contactArgs) (Outcome, *Problem) {
	if a.ID == "" {
		return Outcome{}, NewProblem(CodeInvalidRequest, "id is required")
	}
	r, p := env.reader()
	if p != nil {
		return Outcome{}, p
	}
	account := env.Mailbox.Account().ID
	notFound := NewProblem(CodeNotFound, "")
	id, err := env.IDs.Open(opaque.Contact, account, a.ID)
	if err != nil {
		return Outcome{}, notFound
	}
	c, err := r.Contact(ctx, id)
	switch {
	case errors.Is(err, core.ErrNotFound):
		return Outcome{}, notFound
	case err != nil:
		return Outcome{}, coreProblem(err)
	case c.ID != id:
		env.alarm(AlarmCoreIdentifier)
		return Outcome{}, NewProblem(CodeUnavailable, "")
	}
	return Outcome{Value: env.contactOf(c, account), Items: 1}, nil
}

// contactOf shapes a card for a client: every text cleaned as a header's is, every list bounded.
func (env *Env) contactOf(c core.Contact, account string) contactItem {
	out := contactItem{ID: env.IDs.Seal(opaque.Contact, account, c.ID), Name: clean(c.Name, maxContact),
		Organizations: []string{}, Truncated: c.Cut}
	var cut bool
	out.Emails, cut = labelled(c.Emails)
	out.Truncated = out.Truncated || cut
	out.Phones, cut = labelled(c.Phones)
	out.Truncated = out.Truncated || cut
	for _, o := range c.Organizations {
		if o = clean(o, maxContact); o == "" {
			continue
		}
		if len(out.Organizations) == core.MaxContactValues {
			out.Truncated = true
			break
		}
		out.Organizations = append(out.Organizations, o)
	}
	return out
}

func labelled(values []core.Labelled) (out []labelledItem, cut bool) {
	out = []labelledItem{}
	for _, v := range values {
		item := labelledItem{Value: clean(v.Value, maxContact), Label: clean(v.Label, maxContact)}
		if item.Value == "" {
			continue
		}
		if len(out) == core.MaxContactValues {
			return out, true
		}
		out = append(out, item)
	}
	return out, false
}

// directory searches the domain's directory.
func (env *Env) directory(ctx context.Context, a listArgs) (Outcome, *Problem) {
	account := env.Mailbox.Account().ID
	q, p := env.listQuery(NameDirectorySearch, account, a)
	if p != nil {
		return Outcome{}, p
	}
	r, p := env.reader()
	if p != nil {
		return Outcome{}, p
	}
	got, err := r.Directory(ctx, core.DirectoryQuery{Text: q.text, Limit: q.limit, Cursor: q.cursor})
	if err != nil {
		return Outcome{}, coreProblem(err)
	}
	items := []entryItem{}
	for _, e := range got.Items[:min(len(got.Items), q.limit)] {
		if !sealable(e.ID) {
			env.alarm(AlarmCoreIdentifier)
			continue
		}
		items = append(items, entryItem{ID: env.IDs.Seal(opaque.Entry, account, e.ID), Kind: clean(e.Kind, maxKind),
			Name: clean(e.Name, maxName), Address: clean(e.Address, maxAddress),
			Description: clean(e.Description, maxDescription)})
	}
	return env.page(account, q, items, len(items), got.Next, a)
}

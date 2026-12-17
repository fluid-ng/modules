// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

// Body is a message's text as the extractor gives it.
type Body struct {
	Text              string
	Truncated         bool
	HiddenText        bool // text that is or may be hidden from the reader was removed
	LinkMismatch      bool // a link shows one address and leads to another
	LinkDeceptive     bool // a link leads to a name whose characters can deceive
	StylesUnevaluated bool // some formatting could not be evaluated: visible text may be missing, hidden text may remain
	PlainDiffers      bool // the text part says what the HTML part does not show; it is not given
}

// Extractor turns a message's body into plain text, within a budget of characters. It never fails:
// a body it cannot read gives an empty text.
type Extractor func(ctx context.Context, m core.Message, budget int) Body

// Env is what one call acts with. The door fills it from the grant; the account comes from the
// mailbox the grant opened, never from the request.
type Env struct {
	Mailbox   core.Mailbox
	Scopes    []Scope
	Perimeter perimeter.Perimeter
	IDs       *opaque.Sealer
	Extract   Extractor
	Now       func() time.Time
	Location  *time.Location // the account's time zone, for dates without one; nil: UTC
	// Alarm reports a defect worth an alert, by a short fixed reason. It never receives content.
	Alarm func(reason string)
	// Item is the core identifier of the message a module's ticket is bound to: mail_read and
	// mail_thread then reach that message and its thread alone, within the perimeter. A search
	// stays the consent's. "": no bound, as for the door, which never sets it.
	Item string
}

// Outcome is what a call returns, and what the journal may keep of it.
type Outcome struct {
	Value  any      // the JSON a client receives
	Items  int      // headers or folders returned; 1 for a read
	Fields []string // names of the search fields used, never their values
}

// The bounds of this lot. A body's budget is the one the client asks, within MaxChars.
const (
	MaxResults     = 50
	DefaultResults = 20
	MaxChars       = 20000
	maxField       = 200 // characters of a search field
	maxFolders     = 20  // folders named in one search
	cursorLife     = time.Hour
)

// Alarms name the core's defects. AlarmOutOfPerimeter: the core returned a message outside the
// perimeter, or dropped hits it may not return, so the query sent to it did not hold.
// AlarmCoreIdentifier: the core returned an identifier that cannot be sealed, or another message
// than the one asked. The item is left out; the defect is to fix, not to ignore.
// AlarmToolUnwired: a tool of the catalogue that Call has no branch for.
const (
	AlarmOutOfPerimeter = "out_of_perimeter"
	AlarmCoreIdentifier = "core_identifier"
	AlarmCursorTooLong  = "cursor_too_long"
	AlarmToolUnwired    = "tool_unwired"
)

// sealable says whether a core identifier can be handed out: Seal refuses the others.
func sealable(id string) bool { return id != "" && len(id) <= opaque.MaxCoreID }

// Call runs one tool of the door's catalogue. A problem is an answer to the client, never a crash:
// the door turns it into an MCP tool error. A call refused for its scope or its arguments reaches
// no mailbox.
func Call(ctx context.Context, env *Env, name string, args json.RawMessage) (Outcome, *Problem) {
	t, ok := Lookup(name)
	if !ok {
		return Outcome{}, NewProblem(CodeInvalidRequest, "unknown tool")
	}
	return env.run(ctx, t, args)
}

// ModuleCall runs one tool of a module's catalogue, as Call does.
func ModuleCall(ctx context.Context, env *Env, name string, args json.RawMessage) (Outcome, *Problem) {
	t, ok := LookupModule(name)
	if !ok {
		return Outcome{}, NewProblem(CodeInvalidRequest, "unknown tool")
	}
	return env.run(ctx, t, args)
}

func (env *Env) run(ctx context.Context, t Tool, args json.RawMessage) (Outcome, *Problem) {
	name := t.Name
	if !slices.Contains(env.Scopes, t.Scope) {
		return Outcome{}, NewProblem(CodeScopeNotGranted, "this connection does not have "+string(t.Scope))
	}
	switch name {
	case NameFolders:
		var a struct{}
		if p := decode(args, name, &a); p != nil {
			return Outcome{}, p
		}
		return env.folders(ctx)
	case NameSearch:
		var a searchArgs
		if p := decode(args, name, &a); p != nil {
			return Outcome{}, p
		}
		return env.search(ctx, a)
	case NameRead:
		var a readArgs
		if p := decode(args, name, &a); p != nil {
			return Outcome{}, p
		}
		return env.read(ctx, a)
	case NameThread:
		var a threadArgs
		if p := decode(args, name, &a); p != nil {
			return Outcome{}, p
		}
		return env.thread(ctx, a)
	case NameContactsSearch:
		var a listArgs
		if p := decode(args, name, &a); p != nil {
			return Outcome{}, p
		}
		return env.contacts(ctx, a)
	case NameContactsRead:
		var a contactArgs
		if p := decode(args, name, &a); p != nil {
			return Outcome{}, p
		}
		return env.contact(ctx, a)
	case NameDirectorySearch:
		var a listArgs
		if p := decode(args, name, &a); p != nil {
			return Outcome{}, p
		}
		return env.directory(ctx, a)
	}
	// A tool of the catalogue that has no branch above: a defect of this package. It is
	// refused, never served as another tool, and TestEveryToolHasItsBranch keeps it from
	// shipping.
	env.alarm(AlarmToolUnwired)
	return Outcome{}, NewProblem(CodeUnavailable, "this tool is not served")
}

// properties holds, for each tool, the argument names its schema declares.
var properties = func() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, t := range slices.Concat(catalogue, moduleCatalogue) {
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(t.InputSchema, &s); err != nil {
			panic("tools: schema of " + t.Name + ": " + err.Error())
		}
		out[t.Name] = map[string]bool{}
		for k := range s.Properties {
			out[t.Name][k] = true
		}
	}
	return out
}()

// jsonBlanks are the blanks JSON allows around a value (RFC 8259): bytes.TrimSpace would also take
// off a form feed or a no-break space, which encoding/json refuses.
const jsonBlanks = " \t\n\r"

// decode reads the arguments strictly: one JSON object whose names are those of the schema,
// exactly and once each, with nothing after it but the blanks of JSON. Go's decoder alone would
// match names in any case and keep the last of two equal names.
func decode(args json.RawMessage, tool string, v any) *Problem {
	b := bytes.Trim(args, jsonBlanks)
	if len(b) == 0 || string(b) == "null" {
		b = []byte("{}")
	}
	if !exactNames(b, properties[tool]) {
		return NewProblem(CodeInvalidRequest, "the arguments must be one object with the schema's names")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return NewProblem(CodeInvalidRequest, "the arguments do not match the tool's schema")
	}
	return nil
}

// Strict reads a body a module sends outside the tools as decode reads a tool's arguments: one
// JSON object whose names are among allowed, exactly and once each, with nothing around it but
// the blanks of JSON, which the decoder skips.
func Strict(b []byte, allowed map[string]bool, v any) bool {
	if !exactNames(b, allowed) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil
}

func exactNames(b []byte, allowed map[string]bool) bool {
	d := json.NewDecoder(bytes.NewReader(b))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return false
		}
		k, ok := tok.(string)
		if !ok || !allowed[k] || seen[k] {
			return false
		}
		seen[k] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return false
		}
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return false
	}
	_, err := d.Token()
	return errors.Is(err, io.EOF)
}

func (env *Env) now() time.Time {
	if env.Now != nil {
		return env.Now()
	}
	return time.Now()
}

func (env *Env) loc() *time.Location {
	if env.Location != nil {
		return env.Location
	}
	return time.UTC
}

func (env *Env) alarm(reason string) {
	if env.Alarm != nil {
		env.Alarm(reason)
	}
}

// view reads the folder tree and applies the perimeter to it, once per call.
func (env *Env) view(ctx context.Context) (perimeter.Resolved, *Problem) {
	tree, err := env.Mailbox.Folders(ctx)
	if err != nil {
		return perimeter.Resolved{}, coreProblem(err)
	}
	return env.Perimeter.Resolve(tree, env.now()), nil
}

func coreProblem(err error) *Problem {
	switch {
	case errors.Is(err, core.ErrNotFound):
		return NewProblem(CodeNotFound, "")
	case errors.Is(err, core.ErrLabelNotSearchable):
		return NewProblem(CodeLabelNotSearchable, labelNotSearchable)
	}
	return NewProblem(CodeUnavailable, "")
}

// labelNotSearchable tells the user what to do, without the label's name.
const labelNotSearchable = "this connection is limited to a label whose name the search cannot use: " +
	"rename the label in the webmail, without double quotes, asterisks or spaces at either end, to search " +
	"again; reading a message by its id still works"

func (env *Env) folders(ctx context.Context) (Outcome, *Problem) {
	view, p := env.view(ctx)
	if p != nil {
		return Outcome{}, p
	}
	account := env.Mailbox.Account().ID
	items := []folderItem{}
	for _, f := range view.Folders() {
		if !sealable(f.ID) {
			env.alarm(AlarmCoreIdentifier)
			continue
		}
		items = append(items, folderItem{
			ID: env.IDs.Seal(opaque.Folder, account, f.ID), Name: clean(f.Name, maxName), Path: clean(f.Path, maxPath),
			Role: string(f.Role), Messages: f.Count,
		})
	}
	return Outcome{Value: map[string]any{"items": items}, Items: len(items)}, nil
}

type searchArgs struct {
	Text          string   `json:"text"`
	From          string   `json:"from"`
	To            string   `json:"to"`
	Subject       string   `json:"subject"`
	After         string   `json:"after"`
	Before        string   `json:"before"`
	WithinDays    *int     `json:"within_days"`
	Folders       []string `json:"folders"`
	HasAttachment *bool    `json:"has_attachment"`
	Unread        *bool    `json:"unread"`
	Flagged       *bool    `json:"flagged"`
	Limit         *int     `json:"limit"`
	Cursor        string   `json:"cursor"`
}

// fields names the fields a search used, for the journal: names only, never values.
func (a searchArgs) fields() []string {
	var out []string
	add := func(set bool, name string) {
		if set {
			out = append(out, name)
		}
	}
	add(a.Text != "", "text")
	add(a.From != "", "from")
	add(a.To != "", "to")
	add(a.Subject != "", "subject")
	add(a.After != "", "after")
	add(a.Before != "", "before")
	add(a.WithinDays != nil, "within_days")
	add(len(a.Folders) > 0, "folders")
	add(a.HasAttachment != nil, "has_attachment")
	add(a.Unread != nil, "unread")
	add(a.Flagged != nil, "flagged")
	add(a.Cursor != "", "cursor")
	return out
}

// field checks one search value: valid UTF-8, no control character, within the length. Invisible
// formatting characters (zero-width, bidirectional) are dropped: some scripts use them in words,
// and the search does not need them. The value goes to the core as data either way.
func field(name, s string) (string, *Problem) {
	if !utf8.ValidString(s) {
		return "", NewProblem(CodeInvalidRequest, name+": not UTF-8")
	}
	if utf8.RuneCountInString(s) > maxField {
		return "", NewProblem(CodeInvalidRequest, name+": 200 characters at most")
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			return "", NewProblem(CodeInvalidRequest, name+": control characters are not accepted")
		case unicode.Is(unicode.Cf, r):
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String()), nil
}

// bound reads a date: YYYY-MM-DD at midnight in the account's zone, or RFC 3339.
func (env *Env) bound(name, s string) (time.Time, *Problem) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, env.loc()); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, NewProblem(CodeInvalidRequest, name+": a date is YYYY-MM-DD or RFC 3339")
}

func (env *Env) search(ctx context.Context, a searchArgs) (Outcome, *Problem) {
	q := core.Query{HasAttachment: a.HasAttachment, Unread: a.Unread, Flagged: a.Flagged}
	var p *Problem
	for _, f := range []struct {
		name string
		in   string
		out  *string
	}{{"text", a.Text, &q.Text}, {"from", a.From, &q.From}, {"to", a.To, &q.To}, {"subject", a.Subject, &q.Subject}} {
		if *f.out, p = field(f.name, f.in); p != nil {
			return Outcome{}, p
		}
	}
	if q.After, p = env.bound("after", a.After); p != nil {
		return Outcome{}, p
	}
	if q.Before, p = env.bound("before", a.Before); p != nil {
		return Outcome{}, p
	}
	if a.WithinDays != nil {
		if *a.WithinDays < 1 || *a.WithinDays > 36500 {
			return Outcome{}, NewProblem(CodeInvalidRequest, "within_days: from 1 to 36500")
		}
		if w := env.now().AddDate(0, 0, -*a.WithinDays); w.After(q.After) {
			q.After = w
		}
	}
	q.Limit = DefaultResults
	if a.Limit != nil {
		if *a.Limit < 1 || *a.Limit > MaxResults {
			return Outcome{}, NewProblem(CodeInvalidRequest, "limit: from 1 to 50")
		}
		q.Limit = *a.Limit
	}
	if len(a.Folders) > maxFolders {
		return Outcome{}, NewProblem(CodeInvalidRequest, "folders: 20 at most")
	}
	account := env.Mailbox.Account().ID
	if a.Cursor != "" {
		if q.Cursor, p = env.openCursor(account, searchKey(a), a.Cursor); p != nil {
			return Outcome{}, p
		}
	}
	ids := make([]string, 0, len(a.Folders))
	for _, o := range a.Folders {
		id, err := env.IDs.Open(opaque.Folder, account, o)
		if err != nil {
			return Outcome{}, NewProblem(CodeNotFound, "folder")
		}
		ids = append(ids, id)
	}

	view, p := env.view(ctx)
	if p != nil {
		return Outcome{}, p
	}
	var in []string
	if len(ids) > 0 {
		var ok bool
		if in, ok = view.Within(ids); !ok {
			return Outcome{}, NewProblem(CodeNotFound, "folder")
		}
	}
	out := Outcome{Fields: a.fields()}
	items := []headerItem{}
	if view.Empty() {
		out.Value = map[string]any{"items": items}
		return out, nil
	}
	page, err := env.Mailbox.Search(ctx, view.Query(q, in))
	if err != nil {
		return Outcome{}, coreProblem(err)
	}
	if page.Dropped > 0 {
		env.alarm(AlarmOutOfPerimeter)
	}
	for _, h := range page.Items {
		switch {
		case !view.Admits(h):
			env.alarm(AlarmOutOfPerimeter)
		case !sealable(h.ID):
			env.alarm(AlarmCoreIdentifier)
		default:
			items = append(items, env.header(h, view))
		}
	}
	value := map[string]any{"items": items}
	if page.Next != "" {
		next, p := env.sealCursor(account, searchKey(a), page.Next)
		if p != nil {
			return Outcome{}, p
		}
		value["next"] = next
	}
	out.Value, out.Items = value, len(items)
	return out, nil
}

// cursorState is what a cursor carries: the core's own cursor, the search it belongs to, and when
// it stops. It is sealed with the account, so a client can neither read nor forge it.
type cursorState struct {
	Core    string `json:"c"`
	Search  string `json:"q"`
	Expires int64  `json:"e"`
}

// searchKey identifies a search by its fields, page size and cursor aside.
func searchKey(a searchArgs) string {
	a.Cursor, a.Limit = "", nil
	b, _ := json.Marshal(a)
	sum := sha256.Sum256(b)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// sealCursor seals the core's cursor of a page with the key of its search (searchKey, listKey).
func (env *Env) sealCursor(account, key, coreCursor string) (string, *Problem) {
	b, _ := json.Marshal(cursorState{Core: coreCursor, Search: key, Expires: env.now().Add(cursorLife).Unix()})
	if len(b) > opaque.MaxCoreID {
		// The core's cursor does not fit: a defect of the core, not of the client.
		env.alarm(AlarmCursorTooLong)
		return "", NewProblem(CodeUnavailable, "")
	}
	return env.IDs.Seal(opaque.Cursor, account, string(b)), nil
}

// openCursor gives the core's cursor a client's cursor carries, if it is of the search of that key
// and not past its end.
func (env *Env) openCursor(account, key, cursor string) (string, *Problem) {
	refused := NewProblem(CodeInvalidRequest, "cursor: expired, or from another search")
	raw, err := env.IDs.Open(opaque.Cursor, account, cursor)
	if err != nil {
		return "", refused
	}
	var c cursorState
	if json.Unmarshal([]byte(raw), &c) != nil || c.Search != key || env.now().Unix() >= c.Expires || c.Core == "" {
		return "", refused
	}
	return c.Core, nil
}

type readArgs struct {
	ID       string `json:"id"`
	MaxChars *int   `json:"max_chars"`
}

func (env *Env) read(ctx context.Context, a readArgs) (Outcome, *Problem) {
	budget := MaxChars
	if a.MaxChars != nil {
		if *a.MaxChars < 100 || *a.MaxChars > MaxChars {
			return Outcome{}, NewProblem(CodeInvalidRequest, "max_chars: from 100 to 20000")
		}
		budget = *a.MaxChars
	}
	if a.ID == "" {
		return Outcome{}, NewProblem(CodeInvalidRequest, "id is required")
	}
	account := env.Mailbox.Account()
	m, view, p := env.locate(ctx, a.ID)
	if p != nil {
		return Outcome{}, p
	}
	body := env.Extract(ctx, m, budget)
	item := messageItem{headerItem: env.header(m.Header, view), Text: body.Text, Truncated: body.Truncated, Marks: []string{}}
	for _, mark := range []struct {
		on   bool
		name string
	}{
		{body.HiddenText, MarkHiddenText},
		{body.LinkMismatch, MarkLinkMismatch},
		{body.LinkDeceptive, MarkLinkDeceptive},
		{body.StylesUnevaluated, MarkStylesUnevaluated},
		{body.PlainDiffers, MarkPlainDiffers},
		{external(m.From.Address, account.Address), MarkExternalSender},
	} {
		if mark.on {
			item.Marks = append(item.Marks, mark.name)
		}
	}
	return Outcome{Value: item, Items: 1}, nil
}

// Readable says whether the tools would read a message the module names (msg_…): it opens, the
// message is in the perimeter, and under a ticket bound to a message, in that message's thread. It
// gives the core's identifier. Every way to miss is not_found, as read answers it.
func (env *Env) Readable(ctx context.Context, sealed string) (string, *Problem) {
	m, _, p := env.locate(ctx, sealed)
	if p != nil {
		return "", p
	}
	return m.ID, nil
}

// locate finds the message a module names, for read and Readable. Every way to miss answers the
// same: an identifier that does not open, a message that does not exist, a message outside the
// perimeter, or outside the thread of the ticket's message.
func (env *Env) locate(ctx context.Context, sealed string) (core.Message, perimeter.Resolved, *Problem) {
	notFound := NewProblem(CodeNotFound, "")
	id, err := env.IDs.Open(opaque.Message, env.Mailbox.Account().ID, sealed)
	if err != nil {
		return core.Message{}, perimeter.Resolved{}, notFound
	}
	view, p := env.view(ctx)
	if p != nil {
		return core.Message{}, perimeter.Resolved{}, p
	}
	if view.Empty() {
		return core.Message{}, perimeter.Resolved{}, notFound
	}
	m, err := env.Mailbox.Message(ctx, id)
	switch {
	case errors.Is(err, core.ErrNotFound):
		return core.Message{}, perimeter.Resolved{}, notFound
	case err != nil:
		return core.Message{}, perimeter.Resolved{}, coreProblem(err)
	case m.ID != id:
		env.alarm(AlarmCoreIdentifier)
		return core.Message{}, perimeter.Resolved{}, NewProblem(CodeUnavailable, "")
	case !view.Admits(m.Header):
		return core.Message{}, perimeter.Resolved{}, notFound
	}
	// Under a ticket bound to a message, another message is read only from the same thread.
	if env.Item != "" && m.ID != env.Item {
		in, p := env.inItemThread(ctx, m.Thread)
		if p != nil {
			return core.Message{}, perimeter.Resolved{}, p
		}
		if !in {
			return core.Message{}, perimeter.Resolved{}, notFound
		}
	}
	return m, view, nil
}

// external says whether a sender is outside the account's domain; an unknown sender is.
func external(from, account string) bool {
	_, fd, ok1 := strings.Cut(from, "@")
	_, ad, ok2 := strings.Cut(account, "@")
	return !ok1 || !ok2 || !strings.EqualFold(fd, ad)
}

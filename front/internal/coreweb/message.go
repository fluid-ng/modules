// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	netmail "net/mail"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// corePart is a body part of an Email (RFC 8621, 4.1.4).
type corePart struct {
	PartID      string  `json:"partId"`
	BlobID      string  `json:"blobId"`
	Size        int64   `json:"size"`
	Type        string  `json:"type"`
	Name        *string `json:"name"`
	Disposition *string `json:"disposition"`
	Cid         *string `json:"cid"`
}

// coreHeader is a header field of the message (RFC 8621, 4.1.2): the core gives them all in "headers", and does not know
// the "header:Name:form" properties.
type coreHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// header is the value of the first field of that name, without the space after its colon.
func (e coreMessage) header(name string) string {
	for _, h := range e.Headers {
		if strings.EqualFold(h.Name, name) {
			return strings.TrimSpace(h.Value)
		}
	}
	return ""
}

type coreBodyValue struct {
	Value       string `json:"value"`
	IsTruncated bool   `json:"isTruncated"`
}

// coreMessage is an Email of the core with what reading it takes: the recipients, the parts, the text.
type coreMessage struct {
	coreEmail
	To         []coreAddress            `json:"to"`
	Cc         []coreAddress            `json:"cc"`
	Bcc        []coreAddress            `json:"bcc"`
	ReplyTo    []coreAddress            `json:"replyTo"`
	MessageID  []string                 `json:"messageId"`
	Headers    []coreHeader             `json:"headers"`
	TextBody   []corePart               `json:"textBody"`
	HTMLBody   []corePart               `json:"htmlBody"`
	Parts      []corePart               `json:"attachments"`
	BodyValues map[string]coreBodyValue `json:"bodyValues"`
}

// summaryProperties are what a collapsed row of a conversation shows; messageProperties, what reading a message takes.
var (
	summaryProperties = []string{"threadId", "mailboxIds", "keywords", "from", "subject", "receivedAt", "hasAttachment", "preview",
		"messageId"}
	messageProperties = []string{"threadId", "mailboxIds", "keywords", "from", "to", "cc", "bcc", "replyTo", "subject", "receivedAt",
		"hasAttachment", "preview", "messageId", "headers", "textBody", "htmlBody", "attachments", "bodyValues"}
)

// maxBody is what the core is asked to give of a body part: what the front keeps of it. A longer body comes cut, and is
// said so (Message.HTMLCut). loadAtOnce is how many messages are read whole in one request: with the answer bound
// (maxJMAPAnswer), and « < » written in six bytes, a request of that many messages with one text body and one HTML body each fits. A message of many parts may weigh more: the answer is then refused, and said so (ErrAnswerTooLarge).
const (
	maxBody    = 512 << 10
	loadAtOnce = 4
)

// summaryOf gives what a collapsed row of a conversation says of an Email.
func (s *Store) summaryOf(m *folderMap, e coreMessage) mail.Message {
	names, email, ini := sendersOf(e.From)
	folder := firstFolder(m, e.acct, e.MailboxIDs, "")
	id := ""
	if len(e.MessageID) > 0 {
		id = e.MessageID[0]
	}
	return mail.Message{ID: joinID(e.acct, e.ID), ConvID: joinID(e.acct, e.ThreadID), FolderID: folder, Subject: e.Subject, MessageID: id, From: names, Email: email,
		Initials: ini, Snippet: mail.Excerpt(e.Preview), Date: e.date(), Unread: e.unread(), Flagged: e.Keywords[kwFlagged],
		Draft: e.Keywords[kwDraft], ReceiptDone: e.Keywords[kwMDNSent], FromMe: sentBy(m, e), Tags: tagsOf(m, e.acct, e.Keywords)}
}

// sentBy says that the message is one the account sent: it is in the folder of sent mail.
func sentBy(m *folderMap, e coreMessage) bool {
	for id := range e.MailboxIDs {
		if m.front(e.acct, id) == mail.FolderSent {
			return true
		}
	}
	return false
}

// messageOf gives a whole message, its body read.
func (s *Store) messageOf(ctx context.Context, m *folderMap, e coreMessage) mail.Message {
	out := s.summaryOf(m, e)
	out.Charge = true
	out.Importance = mail.ImportanceOfFields(e.header("X-Priority"), e.header("Importance")) // a list reads the two header fields of each row apart (importance.go); here the message is read whole
	out.To, out.Cc = namesOf(e.To), namesOf(e.Cc)
	out.ListTo, out.ListCc, out.ListBcc = addressesOf(e.To), addressesOf(e.Cc), addressesOf(e.Bcc)
	// The receipt of a message of a shared mailbox is not offered: it would mark the owner's message, and the core's MDN/send is the
	// account's own.
	if e.acct == "" {
		out.ReceiptTo = headerAddresses(e.header("Disposition-Notification-To"))
	}
	switch {
	case len(e.ReplyTo) > 0:
		out.ReplyTo = mail.Address{Name: nameOf(e.ReplyTo[0]), Email: e.ReplyTo[0].Email}
	case len(e.From) > 0:
		out.ReplyTo = mail.Address{Name: nameOf(e.From[0]), Email: e.From[0].Email}
	}
	out.ListID = listIDOf(e.header("List-Id"))
	l := i18n.From(ctx)
	html := fillHTML(&out, e)
	// What the body calls by cid is shown in it; any other file is an attachment.
	called := mail.CalledCIDs(out.HTML)
	for _, p := range e.Parts {
		a := attachmentOf(l, p)
		cid := ""
		if p.Cid != nil {
			cid = strings.Trim(*p.Cid, "<>")
		}
		if cid != "" && strings.HasPrefix(strings.ToLower(p.Type), "image/") && called[cid] && !isAttachment(p) {
			if out.Inline == nil {
				out.Inline = map[string]string{}
			}
			out.Inline[cid] = p.PartID
			continue
		}
		out.Attachments = append(out.Attachments, a)
	}
	if len(html) == 0 {
		fillText(&out, e)
	}
	s.fillInvitation(ctx, &out, e)
	return out
}

// fillHTML puts the HTML body of an Email in out: the text of bodyValues, which the core decoded with the charset of the part
// (HTMLParts stays empty: it names the parts the page would read again as they were sent, by AttachmentBlob, in the bytes and with no
// charset: the page would show « Ã© » for an « é » of a part in UTF-8 that its first kibibyte does not show). It gives the parts it took.
func fillHTML(out *mail.Message, e coreMessage) []string {
	var html []string
	for _, p := range e.HTMLBody {
		if !isText(p.Type, "html") {
			continue
		}
		v, ok := e.BodyValues[p.PartID]
		if !ok {
			out.HTMLUnread = true
			continue
		}
		html = append(html, v.Value)
		out.HTMLCut = out.HTMLCut || v.IsTruncated
	}
	if len(html) > 0 {
		out.HTML = strings.Join(html, "\n<hr>\n")
	}
	return html
}

// fillText puts the plain-text body of an Email in out, as paragraphs and blocks.
func fillText(out *mail.Message, e coreMessage) {
	var text []string
	for _, p := range e.TextBody {
		if v, ok := e.BodyValues[p.PartID]; ok && isText(p.Type, "plain") {
			text = append(text, v.Value)
		}
	}
	body := strings.Join(text, "\n\n")
	out.Paragraphs, out.Quoted = mail.Split(body)
	out.Blocks = mail.TextBlocks(body)
}

func isText(contentType, sub string) bool {
	return strings.EqualFold(contentType, "text/"+sub)
}

func isAttachment(p corePart) bool {
	return p.Disposition != nil && strings.EqualFold(*p.Disposition, "attachment")
}

func nameOf(a coreAddress) string { return a.name() }

func namesOf(as []coreAddress) string {
	l := make([]string, len(as))
	for i, a := range as {
		l[i] = a.name()
	}
	return strings.Join(l, ", ")
}

func addressesOf(as []coreAddress) []mail.Address {
	var out []mail.Address
	for _, a := range as {
		n := ""
		if a.Name != nil {
			n = *a.Name
		}
		out = append(out, mail.Address{Name: n, Email: a.Email})
	}
	return out
}

// headerAddresses reads the addresses of a header field: what does not read gives none.
func headerAddresses(v string) []mail.Address {
	if v == "" {
		return nil
	}
	l, err := netmail.ParseAddressList(v)
	if err != nil {
		return nil
	}
	out := make([]mail.Address, len(l))
	for i, a := range l {
		out[i] = mail.Address{Name: a.Name, Email: a.Address}
	}
	return out
}

// listIDOf reads what a List-Id header names: « Lettre <lettre.exemple.fr> » gives what is between the brackets.
// Without brackets the header names nothing a filter could rely on.
func listIDOf(header string) string {
	_, after, ok := strings.Cut(header, "<")
	id, _, closed := strings.Cut(after, ">")
	if !ok || !closed {
		return ""
	}
	return strings.TrimSpace(id)
}

func attachmentOf(l *i18n.Lang, p corePart) mail.Attachment {
	name := ""
	if p.Name != nil {
		name = *p.Name
	}
	if name == "" {
		name = l.T("attachment")
	}
	return mail.Attachment{Name: name, Size: mail.SizeIn(l, p.Size), Ext: extensionOf(name, p.Type), Part: p.PartID, Type: strings.ToLower(p.Type)}
}

// extensionOf is the short label of a file: its extension in capitals, or what its type says.
func extensionOf(name, contentType string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 && i < len(name)-1 && len(name)-i <= 6 {
		return strings.ToUpper(name[i+1:])
	}
	if _, sub, ok := strings.Cut(contentType, "/"); ok {
		return strings.ToUpper(sub)
	}
	return ""
}

// emails reads Emails of the account acct ("" for the token's own) by their identifiers, in the order given. The core gives at most maxObjectsInGet
// at a time (RFC 8620, 2), and bodies are read loadAtOnce at a time: a longer list is asked in pieces, one request
// each.
func (s *Store) emails(ctx context.Context, acct string, ids []string, props []string) ([]coreMessage, *folderMap, error) {
	j, m, err := s.mailboxes(ctx)
	if err != nil {
		return nil, nil, err
	}
	size := j.maxGet()
	bodies := slices.Contains(props, "bodyValues")
	if bodies {
		size = min(size, loadAtOnce)
	}
	byID := map[string]coreMessage{}
	for piece := range slices.Chunk(ids, size) {
		args := map[string]any{"accountId": j.coreAccount(acct), "ids": piece, "properties": props}
		if bodies {
			args["fetchTextBodyValues"], args["fetchHTMLBodyValues"], args["maxBodyValueBytes"] = true, true, maxBody
		}
		_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Email/get", args, "e"))
		if err != nil {
			return nil, nil, err
		}
		var got struct {
			List []coreMessage `json:"list"`
		}
		if err := decode(rs[0], "Email/get", &got); err != nil {
			return nil, nil, err
		}
		for _, e := range got.List {
			e.acct = acct
			byID[e.ID] = e
		}
	}
	out := make([]coreMessage, 0, len(ids))
	for _, id := range ids {
		if e, ok := byID[id]; ok {
			out = append(out, e)
		}
	}
	return out, m, nil
}

// Message loads a message.
func (s *Store) Message(ctx context.Context, id string) (*mail.Message, error) {
	acct, raw, err := s.accountOf(ctx, id)
	if err != nil {
		return nil, err
	}
	es, m, err := s.emails(ctx, acct, []string{raw}, messageProperties)
	if err != nil {
		return nil, err
	}
	if len(es) == 0 {
		return nil, mail.ErrNotFound
	}
	out := s.messageOf(ctx, m, es[0])
	if out.Draft && acct == "" {
		s.originOf(ctx, &out, es[0])
	}
	return &out, nil
}

// firstFolder is the front's folder of a message filed in several: the one asked, when it is among them, otherwise the
// first by identifier but for the trash and junk, so that the same message is always shown in the same folder, and in
// a conversation of the inbox rather than in the trash it is also in.
func firstFolder(m *folderMap, acct string, boxes map[string]bool, prefer string) string {
	var all, live []string
	for id := range boxes {
		f := m.front(acct, id)
		all = append(all, f)
		if f != "3" && f != "4" {
			live = append(live, f)
		}
	}
	switch {
	case prefer != "" && slices.Contains(all, prefer):
		return prefer
	case len(live) > 0:
		return slices.Min(live)
	case len(all) > 0:
		return slices.Min(all)
	}
	return ""
}

// discarded says whether a message of a folder is out of a conversation seen from another folder: what is in the trash
// or in junk, except from one of those two, where it is the opposite.
func discarded(folder, seenFrom string) bool {
	if seenFrom == "3" || seenFrom == "4" {
		return folder != seenFrom
	}
	return folder == "3" || folder == "4"
}

// visibles removes from a thread what is in the trash or in junk. Seen from one of those two folders, it is the
// opposite: only what it contains is displayed. A thread never stays empty.
func visibles(ms []mail.Message, folderID string) []mail.Message {
	var out []mail.Message
	for _, m := range ms {
		if !discarded(m.FolderID, folderID) {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return ms
	}
	return out
}

// Thread opens a conversation, seen from a folder: the messages come from the oldest to the most recent, those that
// open right away (mail.ToUnfold) with their body, the others collapsed. In the list by message, it opens the
// message alone.
func (s *Store) Thread(ctx context.Context, id, folderID string) (*mail.Thread, error) {
	ctx = mail.WithBody(ctx)
	j, m, err := s.mailboxes(ctx)
	if err != nil {
		return nil, err
	}
	acct, raw, err := j.accountOf(id)
	if err != nil {
		return nil, err
	}
	account := j.coreAccount(acct)
	if mail.ByMessage(ctx) {
		es, _, err := s.emails(ctx, acct, []string{raw}, messageProperties)
		if err != nil {
			return nil, err
		}
		if len(es) == 0 {
			return nil, mail.ErrNotFound
		}
		msg := s.messageOf(ctx, m, es[0])
		if folderID == "" {
			folderID = msg.FolderID
		}
		subject := msg.Subject
		if subject == "" {
			subject = i18n.From(ctx).T("(no subject)")
		}
		c := mail.Conversation{ID: msg.ID, FolderID: folderID, From: msg.From, Email: msg.Email, Initials: msg.Initials, Subject: subject,
			Snippet: msg.Snippet, Date: msg.Date, Count: 1, Unread: msg.Unread, Flagged: msg.Flagged, HasAtt: len(msg.Attachments) > 0, Tags: msg.Tags}
		return &mail.Thread{Conversation: c, Messages: []mail.Message{msg}}, nil
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail},
		call("Thread/get", map[string]any{"accountId": account, "ids": []string{raw}}, "t"))
	if err != nil {
		return nil, err
	}
	var threads struct {
		List []struct {
			EmailIDs []string `json:"emailIds"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Thread/get", &threads); err != nil {
		return nil, err
	}
	if len(threads.List) == 0 || len(threads.List[0].EmailIDs) == 0 {
		return nil, mail.ErrNotFound
	}
	cores, _, err := s.emails(ctx, acct, threads.List[0].EmailIDs, summaryProperties)
	if err != nil {
		return nil, err
	}
	if len(cores) == 0 {
		return nil, mail.ErrNotFound
	}
	slices.SortStableFunc(cores, func(a, b coreMessage) int { return a.date().Compare(b.date()) })
	all := make([]mail.Message, len(cores))
	for i, e := range cores {
		all[i] = s.summaryOf(m, e)
	}
	all = visibles(all, folderID)
	// The conversation, as the list of its folder says it.
	last := all[len(all)-1]
	subject := all[0].Subject
	if subject == "" {
		subject = i18n.From(ctx).T("(no subject)")
	}
	conv := mail.Conversation{ID: id, FolderID: folderID, From: last.From, Email: last.Email, Initials: last.Initials, Subject: subject,
		Snippet: last.Snippet, Date: last.Date, Count: len(all)}
	var kws []map[string]bool
	for _, x := range all {
		conv.Unread, conv.Flagged = conv.Unread || x.Unread, conv.Flagged || x.Flagged
	}
	for _, e := range cores {
		if slices.ContainsFunc(all, func(x mail.Message) bool { return x.ID == joinID(e.acct, e.ID) }) {
			kws = append(kws, e.Keywords)
		}
	}
	conv.Tags = tagsOf(m, acct, kws...)
	for _, e := range cores {
		if e.HasAttachment && slices.ContainsFunc(all, func(x mail.Message) bool { return x.ID == joinID(e.acct, e.ID) }) {
			conv.HasAtt = true
		}
	}
	thread := &mail.Thread{Conversation: conv, Messages: all}
	if err := s.load(ctx, m, thread.Messages, mail.ToUnfold(thread.Messages)); err != nil {
		return nil, err
	}
	return thread, nil
}

// load replaces with the whole message those at the given positions: one request for all of them.
func (s *Store) load(ctx context.Context, m *folderMap, ms []mail.Message, positions []int) error {
	if len(positions) == 0 {
		return nil
	}
	// A conversation is in one account: its messages share the account of their identifiers.
	acct, _ := splitID(ms[positions[0]].ID)
	ids := make([]string, len(positions))
	for n, i := range positions {
		_, ids[n] = splitID(ms[i].ID)
	}
	es, _, err := s.emails(ctx, acct, ids, messageProperties)
	if err != nil {
		return err
	}
	byID := map[string]coreMessage{}
	for _, e := range es {
		byID[joinID(acct, e.ID)] = e
	}
	for _, i := range positions {
		if e, ok := byID[ms[i].ID]; ok {
			ms[i] = s.messageOf(ctx, m, e)
		}
	}
	return nil
}

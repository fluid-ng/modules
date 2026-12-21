// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"log/slog"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

var errNoDrafts = mail.Say(i18n.New("There is no drafts folder yet: the draft cannot be kept."))

// A draft is an Email the front writes (RFC 8621, 4.6): the core builds the message from what it is given, in a folder
// with the role drafts, with the keywords $draft and $seen. It is never changed in place: a draft saved again is made anew,
// and the old one destroyed after it, in a call of its own once the new one is known (see Save).

// jmapAddress is an address of a header as a creation gives it.
func jmapAddress(a mail.Address) map[string]any {
	out := map[string]any{"email": a.Email}
	if a.Name != "" {
		out["name"] = a.Name
	}
	return out
}

func jmapAddresses(as []mail.Address) []map[string]any {
	out := make([]map[string]any, 0, len(as))
	for _, a := range as {
		out = append(out, jmapAddress(a))
	}
	return out
}

// messageIDs reads the identifiers of a header of Message-IDs as RFC 8621 gives them (4.1.2.5): without the angle
// brackets.
func messageIDs(v string) []string {
	return strings.Fields(strings.NewReplacer("<", " ", ">", " ").Replace(v))
}

// messageID says whether an identifier is one the core takes in a creation: not empty, no space or angle bracket, an « @ »
// (zcs-ng-core, internal/msgbuild, CheckID). One it refuses would refuse the whole draft.
func messageID(id string) bool {
	return id != "" && len(id) <= 900 && !strings.ContainsAny(id, " \t\r\n\x00<>") && strings.Contains(id, "@")
}

// validIDs keeps the identifiers the core takes, in their order.
func validIDs(ids []string) []string {
	var out []string
	for _, id := range ids {
		if messageID(id) {
			out = append(out, id)
		}
	}
	return out
}

// referencesOf is the In-Reply-To and the References of a reply (RFC 5322, 3.6.4): the References of the message answered, or,
// when it has none but one identifier in its In-Reply-To, that one; then its own Message-ID. The identifiers are the core's, as
// RFC 8621 gives them (4.1.2.5), without the angle brackets; those the core would refuse are left out, as a parent with a
// strange header must not make the reply impossible to keep. A message that cannot be read any more leaves the identifier the
// form carries.
func (s *Store) referencesOf(ctx context.Context, r *mail.Compose) (inReplyTo, references []string) {
	inReplyTo = validIDs(messageIDs(r.InReplyTo))
	if r.ReplyType == "w" || len(inReplyTo) == 0 {
		return nil, nil
	}
	references = inReplyTo
	// A reply whose original is no longer found (gone, or in a mailbox shared) keeps what the form still has: the identifier it
	// answers, as its In-Reply-To and its only reference.
	if r.ReplyType != "r" || r.Origin == "" {
		return inReplyTo, references
	}
	acct, raw, err := s.accountOf(ctx, r.Origin)
	if err != nil {
		return inReplyTo, references
	}
	_, rs, err := s.apiFor(ctx, call("Email/get", map[string]any{"accountId": s.coreAccount(ctx, acct), "ids": []string{raw},
		"properties": []string{"messageId", "references", "inReplyTo"}}, "o"))
	if err != nil {
		return inReplyTo, references
	}
	var got struct {
		List []struct {
			MessageID  []string `json:"messageId"`
			References []string `json:"references"`
			InReplyTo  []string `json:"inReplyTo"`
		} `json:"list"`
	}
	if decode(rs[0], "Email/get", &got) != nil || len(got.List) == 0 {
		return inReplyTo, references
	}
	o := got.List[0]
	before := validIDs(o.References)
	if len(o.References) == 0 && len(o.InReplyTo) == 1 {
		before = validIDs(o.InReplyTo)
	}
	own := validIDs(o.MessageID)
	if len(own) == 0 {
		own = inReplyTo
	}
	return inReplyTo, append(append([]string{}, before...), own...)
}

// draftEmail is the creation of a draft: who writes it and to whom, its subject, its body, what asks for a receipt or a
// priority, and what ties a reply to the message it answers.
func draftEmail(r *mail.Compose, drafts string, from mail.Address, inReplyTo, references []string, files []filePart) map[string]any {
	e := map[string]any{
		"mailboxIds": map[string]bool{drafts: true},
		// $mdnsent on every message the account writes (RFC 3503, 3.3 and 3.4): its own receipt is never asked of it
		"keywords": map[string]bool{kwDraft: true, kwSeen: true, kwMDNSent: true},
		"from":     []map[string]any{jmapAddress(from)},
		"subject":  r.Subject,
	}
	if r.From != nil {
		if r.From.Delegate && r.Me != "" { // the account that really writes stays named
			e["sender"] = []map[string]any{{"email": r.Me}}
		}
		if p := r.From.Persona; p != nil && p.ReplyToAddress != "" {
			e["replyTo"] = []map[string]any{jmapAddress(mail.Address{Name: p.ReplyToName, Email: p.ReplyToAddress})}
		}
	}
	for name, list := range map[string][]mail.Address{"to": r.To, "cc": r.Cc, "bcc": r.Bcc} {
		if len(list) > 0 {
			e[name] = jmapAddresses(list)
		}
	}
	if len(inReplyTo) > 0 {
		e["inReplyTo"] = inReplyTo
	}
	if len(references) > 0 {
		e["references"] = references
	}
	if r.Receipt { // the receipt goes to the address the message comes from, or to the account's if it is on behalf
		to := from.Email
		if r.From != nil && r.From.Delegate {
			to = r.Me
		}
		e["header:Disposition-Notification-To"] = " <" + to + ">"
	}
	switch r.Importance {
	case mail.ImportanceHigh:
		e["header:X-Priority"], e["header:Importance"] = " 1", " high"
	case mail.ImportanceLow:
		e["header:X-Priority"], e["header:Importance"] = " 5", " low"
	}
	forms, values := bodyOf(r, files)
	for k, v := range forms {
		e[k] = v
	}
	e["bodyValues"] = values
	return e
}

// bodyOf is the body of the message as RFC 8621 (4.6) gives it for a creation, in the forms that stand for a structure: the text, the
// HTML, and the files, the images of the body among them with their Content-ID and the disposition inline. The core builds the tree
// as it should be: the HTML with its images in a multipart/related, with the type parameter RFC 2387 (3.1) asks for, the text beside
// it as alternatives, the files after them as mixed. A structure given by the client could not carry that parameter. A plain text
// message has no HTML to call an image: they go as files.
func bodyOf(r *mail.Compose, files []filePart) (forms map[string]any, values map[string]any) {
	forms = map[string]any{"textBody": []map[string]any{{"partId": "1", "type": "text/plain"}}}
	values = map[string]any{"1": map[string]any{"value": r.Text}}
	if !r.Plain {
		forms["htmlBody"] = []map[string]any{{"partId": "2", "type": "text/html"}}
		values["2"] = map[string]any{"value": r.HTML}
	}
	var parts []map[string]any
	for _, f := range files {
		if r.Plain {
			f.inline = false
		}
		parts = append(parts, f.json())
	}
	if len(parts) > 0 {
		forms["attachments"] = parts
	}
	return forms, values
}

// createdID is what the answer to a creation says: the new Email's identifier, or the refusal.
func createdID(rs response) (string, error) {
	var got struct {
		Created    map[string]struct{ ID string } `json:"created"`
		NotCreated map[string]setRefusal          `json:"notCreated"`
	}
	if err := decode(rs, "Email/set", &got); err != nil {
		return "", setError(err)
	}
	if n, bad := got.NotCreated["d"]; bad {
		return "", n.created()
	}
	c, ok := got.Created["d"]
	if !ok || c.ID == "" {
		return "", ErrBadAnswer
	}
	return c.ID, nil
}

// created is what the front says of the refusal of a creation.
func (r setRefusal) created() error {
	switch r.Type {
	case "tooLarge":
		return mail.ErrTooLarge
	case "forbidden":
		return mail.ErrRefused
	case "blobNotFound":
		return errFileGone
	}
	return r.err()
}

// Save writes a draft and gives its identifier. A draft that is saved again is made new, and the old one is destroyed
// after it, in a call of its own, once the new one is read: a core that refuses the creation keeps the old draft whole,
// and one that fails between the two leaves two (the cost of never losing what was written). What is not offered yet, a
// message sent later and the attachments (L3), is said so before any call.
//
// Only a draft of the account's own is replaced (see dropOld). A draft opened from a shared account is written anew in the
// account's own, and the one in the share stays where it is: the account does not destroy what it only reads.
func (s *Store) Save(ctx context.Context, r *mail.Compose) (string, error) {
	if !r.Send.IsZero() || len(r.Documents)+len(r.Contacts) > 0 {
		return "", mail.ErrNotOffered
	}
	j, m, err := s.mailboxes(ctx)
	if err != nil {
		return "", err
	}
	_, box := m.roles(j.mailAccount())
	drafts, ok := box["drafts"]
	if !ok {
		return "", errNoDrafts
	}
	from, err := s.fromOf(ctx, r)
	if err != nil {
		return "", err
	}
	inReplyTo, references := s.referencesOf(ctx, r)
	defer j.staleFolders()
	files, err := s.fileParts(ctx, j, r)
	if err != nil {
		return "", err
	}
	d := draftEmail(r, drafts.ID, from, inReplyTo, references, files)
	if k := originKeyword(r.Origin); r.ReplyType == "w" && k != "" { // what it forwards, kept for when it is opened again
		d["keywords"].(map[string]bool)[k] = true
	}
	if mid := composeMessageID(r.Token, from.Email); mid != "" { // every draft of a composition has the same (see Send)
		d["messageId"] = []string{mid}
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail},
		call("Email/set", map[string]any{"accountId": j.mailAccount(), "create": map[string]any{"d": d}}, "c"))
	if err != nil {
		return "", err
	}
	id, err := createdID(rs[0])
	if err != nil {
		return "", err
	}
	s.dropOld(ctx, j, r.ID, id)
	return id, nil
}

// fromOf is the address a message goes out from: the sender chosen, or the account's identity.
func (s *Store) fromOf(ctx context.Context, r *mail.Compose) (mail.Address, error) {
	if r.From != nil {
		return mail.Address{Name: r.From.Name, Email: r.From.Email}, nil
	}
	me, err := s.Identity(ctx)
	if err != nil {
		return mail.Address{}, err
	}
	return mail.Address{Name: me.Name, Email: me.Email}, nil
}

// dropOld destroys the draft a new one replaces, in a call of its own after the creation. Only a draft: the identifier is the
// form's, which a link can set to any message, and a destruction is for good. It reads the keywords first, and destroys
// only a message of the account's own that carries $draft. What it leaves, it says in the log, by the identifier alone.
func (s *Store) dropOld(ctx context.Context, j *jmapSession, old, now string) {
	if old == "" || old == now {
		return
	}
	acct, raw, err := j.accountOf(old)
	if err != nil || acct != "" {
		return
	}
	es, _, err := s.emails(ctx, "", []string{raw}, []string{"keywords"})
	if err != nil || len(es) == 0 {
		slog.Warn("draft: the old draft is left, it could not be read", "id", raw)
		return
	}
	if !es[0].Keywords[kwDraft] {
		slog.Warn("draft: the old identifier is not a draft, nothing is destroyed", "id", raw)
		return
	}
	if err := s.setEmails(ctx, j, "", nil, []string{raw}); err != nil {
		slog.Warn("draft: the old draft is left, two drafts now", "id", raw)
	}
}

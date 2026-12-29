// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const capSubmission = "urn:ietf:params:jmap:submission"

var (
	errNoSent            = mail.Say(i18n.New("There is no sent folder yet: the message cannot be sent."))
	errNoIdentity        = mail.Say(i18n.New("The account has no identity for this sender address."))
	errForbiddenFrom     = mail.Say(i18n.New("The server does not let the account send from this address."))
	errNoRecipient       = mail.Say(i18n.New("The server finds no recipient to send to."))
	errBadRecipients     = mail.Say(i18n.New("Some recipients are not valid addresses."))
	errTooManyRecipients = mail.Say(i18n.New("The message has more recipients than the server allows."))
	errDayLimit          = mail.Say(i18n.New("The account has reached its limit of recipients for the day."))
)

// submissionRefusal is what the front says of the refusal of a submission (RFC 8621, 7.5; the core's own types are those of
// zcs-ng-core, jmapmail: submission.go).
func submissionRefusal(r setRefusal) (err error, said bool) {
	switch r.Type {
	case "forbiddenFrom", "forbiddenMailFrom":
		return errForbiddenFrom, true
	case "noRecipients":
		return errNoRecipient, true
	case "invalidRecipients":
		return errBadRecipients, true
	case "tooManyRecipients":
		return errTooManyRecipients, true
	case "forbiddenToSend":
		return errDayLimit, true
	case "invalidProperties":
		if len(r.Properties) == 1 && r.Properties[0] == "identityId" {
			return errNoIdentity, true
		}
	}
	return r.err(), false
}

// composeMessageID is the Message-ID that every draft of one composition carries, and the message sent from it: a digest of the
// composer's token (never the token itself, which does not leave in a header) at the domain of the sender (RFC 5322, 3.6.4).
// Whether a composition was sent already is read from the core by it, so the answer holds when the front restarts. Without a
// token, or with an address that has no domain, there is none: the core gives its own.
func composeMessageID(token, email string) string {
	i := strings.LastIndex(email, "@")
	if token == "" || i < 1 || i == len(email)-1 {
		return ""
	}
	// The label keeps the product's old name on purpose: it is part of the digest, so the Message-ID of a composition is the same
	// before and after an update. Another label would give a draft written before the update another identifier, and the core
	// would no longer know it as already sent.
	sum := sha256.Sum256([]byte("zcs-ng-front compose " + token))
	if id := hex.EncodeToString(sum[:16]) + email[i:]; messageID(id) {
		return id
	}
	return ""
}

// sendLocks keeps one sending of a composition at a time, for the time of the call: a double click waits for the first sending
// and then finds it made. It keeps nothing after: the proof is in the core.
type sendLocks struct {
	mu   sync.Mutex
	m    map[string]*sendLock
	done map[string]time.Time // the compositions sent with no copy kept (remember)
}

type sendLock struct {
	mu sync.Mutex
	n  int
}

// lock waits for the sending of key in flight, if any, and gives what ends this one.
func (l *sendLocks) lock(key string) (unlock func()) {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[string]*sendLock{}
	}
	k := l.m[key]
	if k == nil {
		k = &sendLock{}
		l.m[key] = k
	}
	k.n++
	l.mu.Unlock()
	k.mu.Lock()
	return func() {
		k.mu.Unlock()
		l.mu.Lock()
		if k.n--; k.n == 0 {
			delete(l.m, key)
		}
		l.mu.Unlock()
	}
}

// sentAlready says whether a message with this Message-ID was submitted and not canceled, and gives the Email. The query is
// a LIKE in the core (RFC 8621, 4.4.1): the identifier is compared exactly here.
func (s *Store) sentAlready(ctx context.Context, j *jmapSession, mid string) (string, bool, error) {
	if s.send.recent(mid) {
		return "", true, nil // sent, and its copy destroyed: the account holds no proof, the memory does
	}
	found, err := s.byMessageID(ctx, j, mid)
	if err != nil {
		return "", false, err
	}
	ids := make([]string, 0, len(found))
	for _, f := range found {
		ids = append(ids, f.ID)
	}
	if len(ids) == 0 {
		return "", false, nil
	}
	// The Email of the first submission that is not canceled, not the first of the query's: a draft of the composition written after
	// the sending (an automatic save) is not the message sent.
	_, rs, err := s.api(ctx, []string{capCore, capMail, capSubmission},
		call("EmailSubmission/query", map[string]any{"accountId": j.mailAccount(), "filter": map[string]any{"operator": "AND", "conditions": []any{
			map[string]any{"emailIds": ids},
			map[string]any{"operator": "NOT", "conditions": []any{map[string]any{"undoStatus": "canceled"}}}}}}, "s"),
		call("EmailSubmission/get", map[string]any{"accountId": j.mailAccount(), "properties": []string{"emailId"},
			"#ids": map[string]any{"resultOf": "s", "name": "EmailSubmission/query", "path": "/ids"}}, "t"))
	if err != nil {
		return "", false, err
	}
	var subs struct {
		List []struct {
			EmailID string `json:"emailId"`
		} `json:"list"`
	}
	if err := decode(rs[0], "EmailSubmission/query", &struct{}{}); err != nil {
		return "", false, notOffered(err)
	}
	if err := decode(rs[1], "EmailSubmission/get", &subs); err != nil {
		return "", false, notOffered(err)
	}
	for _, x := range subs.List {
		if slices.Contains(ids, x.EmailID) {
			return x.EmailID, true, nil
		}
	}
	return "", false, nil
}

// notOffered is what the front says of a core that does not offer submission to this account.
func notOffered(err error) error {
	if me := new(MethodError); errors.As(err, &me) && (me.Type == "unknownMethod" || me.Type == "unsupportedForThisAccount") {
		return mail.ErrNotOffered
	}
	return setError(err)
}

// identityFor gives the identifier of the account's identity for an address.
func (s *Store) identityFor(ctx context.Context, email string) (string, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return "", err
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail, capSubmission},
		call("Identity/get", map[string]any{"accountId": j.mailAccount(), "properties": []string{"id", "email"}}, "i"))
	if err != nil {
		return "", err
	}
	var got struct {
		List []struct{ ID, Email string } `json:"list"`
	}
	if err := decode(rs[0], "Identity/get", &got); err != nil {
		return "", err
	}
	for _, i := range got.List {
		if strings.EqualFold(i.Email, email) {
			return i.ID, nil
		}
	}
	return "", errNoIdentity
}

// Send sends the message: it is written as a draft and submitted in the same request (the Email of the submission is the
// draft by its creation identifier), under the account's identity for the sender address. The core's own
// onSuccessUpdateEmail then moves it to the sent folder and strips $draft; if it did not, the front does it once. The draft
// the form was opened from is destroyed after, if it is a draft of the account's own (dropOld), as Save does.
//
// A message the core refuses keeps its text: the draft written for the submission stays, and the old one is replaced by it as
// after a Save; the refusal is a *mail.SendRefused that names the draft. Nothing is destroyed on an answer that says neither
// created nor refused: the message may have left. What this front does not offer yet is said before any call: a message held
// for later (the core offers HOLDFOR and HOLDUNTIL up to maxDelayedSend), contact cards and files of the account's space,
// and sending as or on behalf of another address (the core offers both; they come with the senders).
func (s *Store) Send(ctx context.Context, r *mail.Compose) error {
	_, err := s.sendMessage(ctx, r, 0)
	return err
}

// sendMessage is Send, with the message held for hold when it is not zero (see SendHeld); it gives the undo token of a message held.
func (s *Store) sendMessage(ctx context.Context, r *mail.Compose, hold time.Duration) (string, error) {
	if !r.Send.IsZero() || r.From != nil && r.From.Delegate || len(r.Documents)+len(r.Contacts) > 0 {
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
	sent, ok := box["sent"]
	if !ok {
		return "", errNoSent
	}
	from, err := s.fromOf(ctx, r)
	if err != nil {
		return "", err
	}
	identity, err := s.identityFor(ctx, from.Email)
	if err != nil {
		return "", err
	}
	// A composition is sent once: one at a time, and not again when the core has its sending (the answer of a first request that
	// was lost, a second click). The draft the form came from goes, as after a sending.
	mid := composeMessageID(r.Token, from.Email)
	defer j.staleFolders() // what was sent before, and the draft that goes, change the counts too
	if mid != "" {
		defer s.send.lock(mid)()
		was, done, err := s.sentAlready(ctx, j, mid)
		if err != nil {
			return "", err
		}
		if done {
			s.dropOld(ctx, j, r.ID, was)
			s.markOrigin(ctx, j, r) // the answer of the first request may have been lost before this
			return "", nil
		}
	}
	inReplyTo, references := s.referencesOf(ctx, r)
	files, err := s.fileParts(ctx, j, r)
	if err != nil {
		return "", err
	}
	d := draftEmail(r, drafts.ID, from, inReplyTo, references, files)
	if mid != "" {
		d["messageId"] = []string{mid}
	}
	// The copy in Sent is the account's choice (saveSent). The message is moved to Sent as ever, then destroyed by a call of its own once
	// the answer is read: while it is in the account, a second sending of the same composition finds it (sentAlready). A message held by
	// the core is taken back from its copy: it is held only when the copy is kept (UndoWindow gives none otherwise, and the browser
	// holds the message).
	keep := s.keepsCopy(ctx)
	if !keep {
		hold = 0
	}
	submit := map[string]any{"accountId": j.mailAccount(), "create": map[string]any{"s": submission(identity, from.Email, r, hold)},
		"onSuccessUpdateEmail": map[string]any{"#s": map[string]any{"mailboxIds": map[string]bool{sent.ID: true}, "keywords/" + kwDraft: nil}}}
	_, rs, err := s.api(ctx, []string{capCore, capMail, capSubmission},
		call("Email/set", map[string]any{"accountId": j.mailAccount(), "create": map[string]any{"d": d}}, "c"),
		call("EmailSubmission/set", submit, "s"))
	if err != nil {
		return "", err
	}
	id, err := createdID(rs[0])
	if err != nil {
		return "", err
	}
	var got struct {
		Created    map[string]struct{ ID string } `json:"created"`
		NotCreated map[string]setRefusal          `json:"notCreated"`
	}
	if err := decode(rs[1], "EmailSubmission/set", &got); err != nil {
		// The core said neither created nor refused: the draft stays, and whether the message left is not known.
		out := setError(err)
		if me := new(MethodError); errors.As(err, &me) && (me.Type == "unknownMethod" || me.Type == "unsupportedForThisAccount") {
			out = mail.ErrNotOffered
		}
		s.dropOld(ctx, j, r.ID, id)
		return "", &mail.SendRefused{Err: out, Draft: id}
	}
	if n, bad := got.NotCreated["s"]; bad {
		out, said := submissionRefusal(n)
		s.dropOld(ctx, j, r.ID, id)
		return "", &mail.SendRefused{Err: out, Draft: id, Said: said}
	}
	if got.Created["s"].ID == "" {
		return "", &mail.SendRefused{Err: ErrBadAnswer, Draft: id}
	}
	// Sent. Whether the core moved the message is read from its own answer; if it did not, once more, by a call of ours.
	if !moved(rs, id) {
		if err := s.setEmails(ctx, j, "", map[string]map[string]any{id: {"mailboxIds": map[string]bool{sent.ID: true}, "keywords/" + kwDraft: nil}}, nil); err != nil {
			slog.Warn("send: the message left, its copy stayed in the drafts", "id", id)
		}
	}
	// No copy kept: the message is destroyed, after it has been seen in Sent, and the composition is remembered as sent for a while, as
	// the account no longer holds the proof. A destruction the core refuses leaves the message in Sent, said in the log: the sending is made.
	if !keep {
		s.send.remember(mid)
		if err := s.setEmails(ctx, j, "", nil, []string{id}); err != nil {
			slog.Warn("send: the copy could not be destroyed, it stays in Sent", "id", id)
		}
	}
	s.dropOld(ctx, j, r.ID, id)
	marked := s.markOrigin(ctx, j, r)
	if hold <= 0 {
		return "", nil
	}
	return undoToken(got.Created["s"].ID, r.Origin, marked), nil
}

// markOrigin says on the message answered or forwarded that it was: $answered or $forwarded (RFC 8621, 4.1.1; their use, 10.4.4), by an
// Email/set of its own after the sending, as onSuccessUpdateEmail changes only the Email submitted. The message has left: a flag that
// cannot be put (the message is gone, or in a shared mailbox that gives no right to it) is said in the log and does not fail the
// sending. The call is not tied to the request: a browser closed after the sending does not leave the message unmarked.
func (s *Store) markOrigin(ctx context.Context, j *jmapSession, r *mail.Compose) (newly string) {
	kw := map[string]string{"r": kwAnswered, "w": kwForwarded}[r.ReplyType]
	if r.Origin == "" || kw == "" {
		return ""
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	acct, raw, err := j.accountOf(r.Origin)
	if err == nil {
		// Whether it was marked already is kept: a sending taken back unmarks only what it marked.
		es, _, readErr := s.emails(ctx, acct, []string{raw}, []string{"keywords"})
		had := readErr != nil || len(es) == 0 || es[0].Keywords[kw]
		if err = s.setEmails(ctx, j, acct, map[string]map[string]any{raw: {"keywords/" + kw: true}}, nil); err == nil && !had {
			newly = kw
		}
	}
	if err != nil {
		slog.Warn("send: the message answered or forwarded was not marked", "id", r.Origin, "flag", kw, "err", err)
	}
	return newly
}

// submission is the creation of an EmailSubmission: the draft, under the identity; held for hold, an envelope that says it (HOLDFOR,
// RFC 4865, which RFC 8621, 7 takes for the delay), with the recipients the message names, each once.
func submission(identity, from string, r *mail.Compose, hold time.Duration) map[string]any {
	c := map[string]any{"identityId": identity, "emailId": "#d"}
	if hold <= 0 {
		return c
	}
	var rcpt []map[string]any
	seen := map[string]bool{}
	for _, list := range [][]mail.Address{r.To, r.Cc, r.Bcc} {
		for _, a := range list {
			// Once each: the domain without its case, the local part with it (RFC 5321, 2.4).
			if k := sameRecipient(a.Email); !seen[k] {
				seen[k] = true
				rcpt = append(rcpt, map[string]any{"email": a.Email})
			}
		}
	}
	c["envelope"] = map[string]any{"mailFrom": map[string]any{"email": from, "parameters": map[string]string{"HOLDFOR": strconv.Itoa(int(hold / time.Second))}}, "rcptTo": rcpt}
	return c
}

// sameRecipient is what makes two addresses the same recipient: the domain is read without its case, the local part with it, since
// it may tell capitals apart (RFC 5321, 2.4).
func sameRecipient(email string) string {
	if i := strings.LastIndex(email, "@"); i >= 0 {
		return email[:i] + "@" + strings.ToLower(email[i+1:])
	}
	return email
}

// moved says whether the core's own update of the Email, after the submission, was made.
func moved(rs []response, id string) bool {
	if len(rs) < 3 {
		return false
	}
	var got struct {
		Updated    map[string]any        `json:"updated"`
		NotUpdated map[string]setRefusal `json:"notUpdated"`
	}
	if decode(rs[2], "Email/set", &got) != nil {
		return false
	}
	_, ok := got.Updated[id]
	return ok
}

// keepsCopy says whether the account keeps a copy of what it sends in Sent (saveSent): yes unless the core says it does not.
func (s *Store) keepsCopy(ctx context.Context) bool {
	p, offered, err := s.prefsFor(ctx)
	return err != nil || !offered || p.SaveSent == nil || *p.SaveSent
}

// sentMemory is how long a composition sent with no copy in Sent is remembered, and how many are: the account no longer holds the message,
// so a second sending of the same composition (a double click that waited for the first, an answer that was lost) would send it again.
const (
	sentMemory    = 10 * time.Minute
	sentMemoryMax = 4096
)

// remember notes that the composition with this Message-ID was sent and its copy destroyed.
func (l *sendLocks) remember(mid string) {
	if mid == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done == nil {
		l.done = map[string]time.Time{}
	}
	now := time.Now()
	if len(l.done) >= sentMemoryMax {
		for k, t := range l.done {
			if now.Sub(t) > sentMemory {
				delete(l.done, k)
			}
		}
		for k := range l.done { // still full, all of them recent: some go, in the order the map gives (not by age)
			if len(l.done) < sentMemoryMax {
				break
			}
			delete(l.done, k)
		}
	}
	l.done[mid] = now
}

// recent says whether the composition was sent, its copy destroyed, a short time ago.
func (l *sendLocks) recent(mid string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.done[mid]
	return ok && time.Since(t) < sentMemory
}

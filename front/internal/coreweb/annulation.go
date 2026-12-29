// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

var errTooLate = mail.Say(i18n.New("The message has already left: it can no longer be taken back."))

// undoDelay is how long the front holds a message sent, for the writer to take it back: the delay the webmail has always given.
const undoDelay = 10 * time.Second

// UndoWindow is how long a message sent is held by the core: the front's delay, within the longest delay the core's submission
// allows (maxDelayedSend, RFC 8621, 1.3.2). Zero where the core holds none: the sending is then not held, and the front's own
// delay, in the browser, applies.
func (s *Store) UndoWindow(ctx context.Context) time.Duration {
	if !s.keepsCopy(ctx) {
		return 0 // no copy is kept in Sent: the message is destroyed once submitted, so the core does not hold it; the browser does
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return 0
	}
	// The limits are the account's (RFC 8621, 1.3.2): the capability is listed empty for the whole core.
	c, _ := j.Accounts[j.mailAccount()].Capabilities[capSubmission].(map[string]any)
	max, _ := c["maxDelayedSend"].(float64)
	// HOLDFOR is the extension FUTURERELEASE (RFC 4865): the core says it takes it, and for how long at most (RFC 8621, 1.3.2).
	ext, _ := c["submissionExtensions"].(map[string]any)
	args, ok := ext["FUTURERELEASE"].([]any)
	if !ok {
		return 0
	}
	if len(args) > 0 {
		first, _ := args[0].(string)
		if n, err := strconv.ParseFloat(first, 64); err == nil && n < max {
			max = n
		}
	}
	return min(undoDelay, time.Duration(max)*time.Second)
}

// SendHeld sends a message held for hold by the core (HOLDFOR: RFC 4865 as RFC 8621, 7 takes it), and gives what takes it back
// (CancelSend) while it is held. The message is in the sent mail from the creation (onSuccessUpdateEmail), as the norm has it.
// Nothing is given back for a message the core had sent already (an answer that was lost).
func (s *Store) SendHeld(ctx context.Context, r *mail.Compose, hold time.Duration) (string, error) {
	return s.sendMessage(ctx, r, min(hold, s.UndoWindow(ctx)))
}

// undoToken is what takes a sending back: the submission, and the flag the sending put on the message it answered, if any, to be
// taken off with it.
func undoToken(submission, origin, flag string) string {
	if flag == "" {
		return submission
	}
	return submission + "~" + hex.EncodeToString([]byte(origin)) + "~" + flag
}

func readUndoToken(t string) (submission, origin, flag string, ok bool) {
	parts := strings.Split(t, "~")
	if len(parts) != 1 && len(parts) != 3 {
		return "", "", "", false
	}
	submission = parts[0]
	if submission == "" || len(submission) > 64 || strings.Trim(submission, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-_") != "" {
		return "", "", "", false
	}
	if len(parts) == 3 {
		o, err := hex.DecodeString(parts[1])
		if err != nil || len(o) == 0 || (parts[2] != kwAnswered && parts[2] != kwForwarded) {
			return "", "", "", false
		}
		return submission, string(o), parts[2], true
	}
	return submission, "", "", true
}

// CancelSend takes a message back while the core holds it (undoStatus canceled, RFC 8621, 7.5): it returns to the drafts, with
// $draft, and the flag its sending put on the message it answered goes. Once the core has given it to the MTA it cannot be, and it
// is said. It gives the draft.
func (s *Store) CancelSend(ctx context.Context, token string) (string, error) {
	sid, origin, flag, ok := readUndoToken(token)
	if !ok {
		return "", mail.ErrNotFound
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
	defer j.staleFolders()
	_, rs, err := s.api(ctx, []string{capCore, capMail, capSubmission},
		call("EmailSubmission/get", map[string]any{"accountId": j.mailAccount(), "ids": []string{sid}, "properties": []string{"emailId"}}, "g"),
		call("EmailSubmission/set", map[string]any{
			"accountId": j.mailAccount(),
			"update":    map[string]any{sid: map[string]any{"undoStatus": "canceled"}},
			"onSuccessUpdateEmail": map[string]any{sid: map[string]any{
				"mailboxIds": map[string]bool{drafts.ID: true}, "keywords/" + kwDraft: true}},
		}, "c"))
	if err != nil {
		return "", err
	}
	var got struct {
		List []struct {
			EmailID string `json:"emailId"`
		} `json:"list"`
	}
	if err := decode(rs[0], "EmailSubmission/get", &got); err != nil {
		return "", notOffered(err)
	}
	if len(got.List) == 0 {
		return "", errTooLate // the submission is gone: given to the MTA, and its trace purged
	}
	draft := got.List[0].EmailID
	var set struct {
		NotUpdated map[string]setRefusal `json:"notUpdated"`
	}
	if err := decode(rs[1], "EmailSubmission/set", &set); err != nil {
		var me *MethodError
		if errors.As(err, &me) && (me.Type == "unknownMethod" || me.Type == "unsupportedForThisAccount") {
			return "", mail.ErrNotOffered
		}
		return "", setError(err)
	}
	if n, bad := set.NotUpdated[sid]; bad {
		if n.Type == "cannotUnsend" || n.Type == "notFound" {
			return "", errTooLate
		}
		return "", n.err()
	}
	// Taken back. Whether the core put the message back in the drafts is read from its own answer; if it did not, once more.
	var back struct {
		Updated map[string]any `json:"updated"`
	}
	if len(rs) < 3 || decode(rs[2], "Email/set", &back) != nil {
		back.Updated = nil
	}
	if _, ok := back.Updated[draft]; !ok {
		if err := s.setEmails(ctx, j, "", map[string]map[string]any{draft: {"mailboxIds": map[string]bool{drafts.ID: true}, "keywords/" + kwDraft: true}}, nil); err != nil {
			slog.Warn("undo send: the message was taken back, it stayed out of the drafts", "id", draft)
		}
	}
	if flag != "" {
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer stop()
		if acct, raw, err := j.accountOf(origin); err == nil {
			if err := s.setEmails(ctx, j, acct, map[string]map[string]any{raw: {"keywords/" + flag: nil}}, nil); err != nil {
				slog.Warn("undo send: the flag of the message answered stayed", "id", origin, "flag", flag, "err", err)
			}
		}
	}
	return draft, nil
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A draft keeps what it answers or forwards, so that it can be sent as such when it is opened again.
//
// A reply is found by the norm: the Message-ID in its In-Reply-To (RFC 5322, 3.6.4), looked for in the account (RFC 8621, 4.4.1).
// A forward has nothing of the kind: its origin is kept in a keyword of the draft, of the front's own name, outside the form in «$»
// of the IANA registry (RFC 5788). The keyword is dropped with the draft when the message is sent: what is sent is written anew.
// IMAP clients see it as a flag, and the core makes of it a label that is not listed (a keyword named by an IMAP client is one):
// the list of labels, when the front reads it, leaves it out (isOriginKeyword), and the core's own Tag/get must not offer it either.

// kwOriginPrefix begins the keyword that keeps the origin of a forward; the rest is the identifier of the message, in hexadecimal
// (the identifier of a message may carry «:» and capitals, which a keyword is better without).
const kwOriginPrefix = "fluid-ng-fwd-"

// maxKeyword is the longest keyword that the core's labels take as an identifier (191 octets).
const maxKeyword = 191

// isOriginKeyword says that a keyword is the origin of a forward, which a list of labels must leave out. Nothing calls it before the
// labels are read (lot L0b): only the tests do.
func isOriginKeyword(k string) bool { return strings.HasPrefix(k, kwOriginPrefix) }

// originKeyword is the keyword that keeps the origin of a forward, or "" when it would not fit.
func originKeyword(origin string) string {
	k := kwOriginPrefix + hex.EncodeToString([]byte(origin))
	if origin == "" || len(k) > maxKeyword {
		return ""
	}
	return k
}

// originFromKeywords reads the origin a draft keeps.
func originFromKeywords(keywords map[string]bool) string {
	for k := range keywords {
		if h, ok := strings.CutPrefix(k, kwOriginPrefix); ok {
			if b, err := hex.DecodeString(h); err == nil && len(b) > 0 {
				return string(b)
			}
		}
	}
	return ""
}

// originOf tells a draft opened what it answers or forwards: the forward by its keyword, the reply by the Message-ID it names, found
// in the account (a message that is not a draft). A reply to a message that is gone, or to one in a shared mailbox, is a plain draft.
func (s *Store) originOf(ctx context.Context, out *mail.Message, e coreMessage) {
	ids := messageIDs(e.header("In-Reply-To"))
	if len(ids) > 0 {
		out.InReplyTo = ids[0]
	}
	if o := originFromKeywords(e.Keywords); o != "" {
		out.Origin, out.OriginType = o, "w"
		return
	}
	if out.InReplyTo == "" || !messageID(out.InReplyTo) {
		return
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return
	}
	found, err := s.byMessageID(ctx, j, out.InReplyTo)
	if err != nil {
		return
	}
	// Several messages may carry the Message-ID (copies, a list, a third party's): the one in the draft's own thread first.
	slices.SortStableFunc(found, func(a, b foundMessage) int {
		return boolRank(b.thread == e.ThreadID) - boolRank(a.thread == e.ThreadID)
	})
	for _, f := range found {
		if f.ID != e.ID && !f.draft {
			out.Origin, out.OriginType = f.ID, "r"
			return
		}
	}
}

type foundMessage struct {
	ID, thread string
	draft      bool
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// byMessageID finds the account's messages that carry a Message-ID: the core searches as a LIKE (RFC 8621, 4.4.1), the identifier is
// compared exactly here.
func (s *Store) byMessageID(ctx context.Context, j *jmapSession, mid string) ([]foundMessage, error) {
	_, rs, err := s.api(ctx, []string{capCore, capMail},
		call("Email/query", map[string]any{"accountId": j.mailAccount(), "filter": map[string]any{"header": []string{"Message-ID", mid}}, "limit": 50}, "q"),
		call("Email/get", map[string]any{"accountId": j.mailAccount(), "properties": []string{"messageId", "keywords", "threadId"},
			"#ids": map[string]any{"resultOf": "q", "name": "Email/query", "path": "/ids"}}, "g"))
	if err != nil {
		return nil, err
	}
	var got struct {
		List []struct {
			ID        string          `json:"id"`
			ThreadID  string          `json:"threadId"`
			MessageID []string        `json:"messageId"`
			Keywords  map[string]bool `json:"keywords"`
		} `json:"list"`
	}
	if err := decode(rs[1], "Email/get", &got); err != nil {
		return nil, setError(err)
	}
	var out []foundMessage
	for _, e := range got.List {
		if slices.Contains(e.MessageID, mid) {
			out = append(out, foundMessage{ID: e.ID, thread: e.ThreadID, draft: e.Keywords[kwDraft]})
		}
	}
	return out, nil
}

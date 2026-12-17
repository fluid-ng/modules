// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"crypto/md5"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// maxMIMESize bounds a message read in memory for a body of type 4.
const maxMIMESize = 64 << 20

const dateFormat = "2006-01-02T15:04:05.000Z"

// Sizes of MIMETruncation (MS-ASCMD); 8: no limit.
var mimeTruncations = map[string]int{"1": 4096, "2": 5120, "3": 7168, "4": 10240, "5": 20480, "6": 51200, "7": 102400}

// stateOf sums up what, in a message, can change on the device after it was added.
func stateOf(m *mail.Message) string {
	s := "l"
	if m.Unread {
		s = "n"
	}
	if m.Flagged {
		s += "s"
	}
	return s
}

func e(page byte, name, text string) *wbxml.Element {
	return wbxml.E(page, name, wbxml.Text(clean(text)))
}

// clean removes what a WBXML string cannot carry: NUL would end it.
func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "�"), "\x00", "")
}

func boolean(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

func address(a mail.Address) string {
	if a.Name == "" {
		return a.Email
	}
	return strconv.Quote(a.Name) + " <" + a.Email + ">"
}

func addresses(l []mail.Address) string {
	s := make([]string, len(l))
	for i, a := range l {
		s[i] = address(a)
	}
	return strings.Join(s, ", ")
}

func displayNames(l []mail.Address) string {
	s := make([]string, len(l))
	for i, a := range l {
		s[i] = a.Label()
	}
	return strings.Join(s, "; ")
}

// messageData builds the ApplicationData of a message, in the order of SOGo.
func messageData(ctx context.Context, src Source, m *mail.Message, o Options) ([]wbxml.Node, error) {
	var out []wbxml.Node
	if len(m.ListTo) > 0 {
		out = append(out, e(wbxml.PageEmail, "To", addresses(m.ListTo)), e(wbxml.PageEmail, "DisplayTo", displayNames(m.ListTo)))
	}
	out = append(out, e(wbxml.PageEmail, "From", address(mail.Address{Name: m.From, Email: m.Email})),
		e(wbxml.PageEmail, "Subject", m.Subject), e(wbxml.PageEmail, "ThreadTopic", bareSubject(m.Subject)),
		e(wbxml.PageEmail, "DateReceived", m.Date.UTC().Format(dateFormat)))
	if len(m.ListCc) > 0 {
		out = append(out, e(wbxml.PageEmail, "Cc", addresses(m.ListCc)))
	}
	out = append(out, e(wbxml.PageEmail, "Importance", "1"), e(wbxml.PageEmail, "Read", boolean(!m.Unread)))
	if m.Invitation != nil {
		out = append(out, invitationData(m.Invitation, m.Date)...)
	} else {
		out = append(out, e(wbxml.PageEmail, "MessageClass", "IPM.Note"), e(wbxml.PageEmail, "ContentClass", "urn:content-classes:message"))
	}
	if m.ReplyTo.Email != "" && m.ReplyTo.Email != m.Email {
		out = append(out, e(wbxml.PageEmail, "ReplyTo", address(m.ReplyTo)))
	}
	out = append(out, e(wbxml.PageEmail, "InternetCPID", "65001"))

	body, native, err := buildBody(ctx, src, m, o)
	if err != nil {
		return nil, err
	}
	out = append(out, body)
	if att := attachments(m); len(att) > 0 {
		out = append(out, wbxml.E(wbxml.PageAirSyncBase, "Attachments", att...))
	}
	out = append(out, flag(m.Flagged))
	if m.ConvID != "" {
		// Zimbra's thread, brought down to the size EAS expects: iOS groups messages with it.
		h := md5.Sum([]byte(m.ConvID))
		out = append(out, wbxml.E(wbxml.PageEmail2, "ConversationId", wbxml.Opaque(h[:])))
	}
	return append(out, e(wbxml.PageAirSyncBase, "NativeBodyType", native)), nil
}

// attachments lists the attachments, then the images of the body, without which a client could not
// resolve their cid:.
func attachments(m *mail.Message) []wbxml.Node {
	b := wbxml.PageAirSyncBase
	var att []wbxml.Node
	for _, a := range m.Attachments {
		if m.Invitation != nil && a.Type == "text/calendar" {
			continue // the MeetingRequest says it all, and a device would show it as a file
		}
		att = append(att, wbxml.E(b, "Attachment", e(b, "DisplayName", a.Name), e(b, "FileReference", m.ID+"/"+a.Part),
			e(b, "Method", "1"), e(b, "EstimatedDataSize", strconv.FormatInt(a.Bytes, 10))))
	}
	for _, cid := range slices.Sorted(maps.Keys(m.Inline)) {
		// mail.Message does not keep the size of an inline image, and EAS requires the element.
		att = append(att, wbxml.E(b, "Attachment", e(b, "DisplayName", cid), e(b, "FileReference", m.ID+"/"+m.Inline[cid]),
			e(b, "Method", "1"), e(b, "EstimatedDataSize", "0"), e(b, "ContentId", cid), e(b, "IsInline", "1")))
	}
	return att
}

func flag(flagged bool) *wbxml.Element {
	s := "0"
	if flagged {
		s = "2"
	}
	return wbxml.E(wbxml.PageEmail, "Flag", e(wbxml.PageEmail, "FlagStatus", s))
}

// bareSubject removes reply and forward prefixes, as ThreadTopic expects.
func bareSubject(s string) string {
	for {
		t := strings.TrimSpace(s)
		lower := strings.ToLower(t)
		prefix := ""
		for _, p := range []string{"re:", "fw:", "fwd:", "tr:"} {
			if strings.HasPrefix(lower, p) {
				prefix = p
				break
			}
		}
		if prefix == "" {
			return t
		}
		s = t[len(prefix):]
	}
}

// buildBody builds the Body element, and says the native type of the message.
func buildBody(ctx context.Context, src Source, m *mail.Message, o Options) (*wbxml.Element, string, error) {
	native := "1"
	if m.HTML != "" {
		native = "2"
	}
	limit := o.Truncation
	switch o.Body {
	case "4":
		if limit == 0 {
			limit = mimeTruncations[o.MIMETruncation] // it only applies to MIME
		}
		p, err := src.Original(ctx, m.ID)
		if err != nil {
			return nil, "", err
		}
		defer p.Body.Close()
		b, clipped, err := readLimited(p.Body, maxMIMESize)
		if err != nil {
			return nil, "", err
		}
		total := len(b)
		mime := string(b)
		if clipped {
			mime = wholeRunes(mime)
		}
		// The Data goes as a string (STR_I), as in SOGo and Exchange: iOS reads it as a stream and
		// stops on an opaque block. A string holds UTF-8 without NUL; a message that does not fit
		// goes as HTML or text, the way a client without MIME gets it.
		if strings.IndexByte(mime, 0) >= 0 || !utf8.ValidString(mime) {
			if m.HTML != "" {
				return textBody("2", m.HTML, limit), native, nil
			}
			return textBody("1", messageText(m), limit), native, nil
		}
		truncated := clipped || (limit > 0 && len(mime) > limit)
		if limit > 0 && len(mime) > limit {
			mime = truncate(mime, limit)
		}
		return wbxml.E(wbxml.PageAirSyncBase, "Body", e(wbxml.PageAirSyncBase, "Type", "4"),
			e(wbxml.PageAirSyncBase, "EstimatedDataSize", strconv.Itoa(total)),
			e(wbxml.PageAirSyncBase, "Truncated", boolean(truncated)),
			e(wbxml.PageAirSyncBase, "Data", mime)), native, nil
	case "2":
		if m.HTML != "" {
			return textBody("2", m.HTML, limit), native, nil
		}
	}
	// The client wanted HTML and the message is text only: it is told so, as in SOGo.
	return textBody("1", messageText(m), limit), native, nil
}

func textBody(typ, text string, limit int) *wbxml.Element {
	text = crlf(clean(text))
	total := len(text)
	truncated := limit > 0 && total > limit
	if truncated {
		text = truncate(text, limit)
	}
	return wbxml.E(wbxml.PageAirSyncBase, "Body", e(wbxml.PageAirSyncBase, "Type", typ),
		e(wbxml.PageAirSyncBase, "EstimatedDataSize", strconv.Itoa(total)),
		e(wbxml.PageAirSyncBase, "Truncated", boolean(truncated)),
		e(wbxml.PageAirSyncBase, "Data", text))
}

// messageText rebuilds the plain text of a message. mail.Store keeps no text for an HTML message.
func messageText(m *mail.Message) string {
	if len(m.Paragraphs)+len(m.Quoted) == 0 && m.HTML != "" {
		return textFromHTML(m.HTML)
	}
	return strings.Join(append(append([]string(nil), m.Paragraphs...), m.Quoted...), "\n\n")
}

// blockTags are the elements that start a new line.
var blockTags = map[string]bool{"address": true, "article": true, "aside": true, "blockquote": true, "br": true, "dd": true, "div": true,
	"dl": true, "dt": true, "footer": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "header": true,
	"hr": true, "li": true, "ol": true, "p": true, "pre": true, "section": true, "table": true, "tr": true, "ul": true}

// textFromHTML reduces HTML to its text, like htmlToText in SOGo.
func textFromHTML(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	ignore := ""
	for {
		t := z.Next()
		if t == html.ErrorToken {
			break
		}
		name, _ := z.TagName()
		tag := string(name)
		switch t {
		case html.TextToken:
			if ignore == "" {
				b.WriteString(strings.Join(strings.Fields(" "+strings.ReplaceAll(string(z.Text()), "\u00a0", " ")+" "), " "))
				b.WriteString(" ")
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			if tag == "script" || tag == "style" || tag == "title" {
				ignore = tag
			} else if blockTags[tag] && ignore == "" {
				b.WriteString("\n")
			}
		case html.EndTagToken:
			if tag == ignore {
				ignore = ""
			} else if blockTags[tag] && ignore == "" {
				b.WriteString("\n")
			}
		}
	}
	var lines []string
	empty := true
	for l := range strings.SplitSeq(b.String(), "\n") {
		l = strings.TrimSpace(l)
		if l == "" && empty {
			continue
		}
		empty = l == ""
		lines = append(lines, l)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// readLimited reads at most limit bytes, and says if some were left.
func readLimited(r io.Reader, limit int) ([]byte, bool, error) {
	b, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	if len(b) > limit {
		return b[:limit], true, nil
	}
	return b, false, nil
}

// weight estimates what a response takes up, to bound it.
func weight(ns []wbxml.Node) int {
	n := 0
	for _, x := range ns {
		switch v := x.(type) {
		case wbxml.Text:
			n += len(v)
		case wbxml.Opaque:
			n += len(v)
		case *wbxml.Element:
			n += 4 + weight(v.Children)
		}
	}
	return n
}

// crlf normalises line endings: otherwise Outlook decodes the body badly (SOGo).
func crlf(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}

// truncate cuts without splitting a character.
func truncate(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// wholeRunes drops the start of a character that a cut at the end of s left incomplete.
func wholeRunes(s string) string {
	for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			if !utf8.FullRuneInString(s[i:]) {
				return s[:i]
			}
			break
		}
	}
	return s
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/quotedprintable"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// complete adds the original to the message composed by the client, for SmartReply and
// SmartForward.
//
// SOGo rewrites the client's body to paste the original into it, which forces it through character
// sets and HTML. Here the client's message stays intact, as the first part of a multipart/mixed:
// then comes the quoted text of a reply, or the forwarded message as an attachment. The quotation
// line is in l, the account's language.
func (s *Server) complete(ctx context.Context, l *i18n.Lang, client []byte, id string, forward bool) ([]byte, error) {
	m, err := s.src.Message(ctx, id)
	if err != nil {
		return nil, err
	}
	var original []byte
	if forward {
		p, err := s.src.Original(ctx, id)
		if err != nil {
			return nil, err
		}
		defer p.Body.Close()
		var tooBig bool
		if original, tooBig, err = readLimited(p.Body, maxMIMESize); err != nil {
			return nil, err
		}
		if tooBig {
			return nil, mail.ErrTooLarge // a truncated forward would be a corrupt message
		}
	}
	return assemble(l, client, m, original)
}

// errMIME reports a message without the blank line that separates its headers from its body.
var errMIME = errors.New("malformed message")

// headers splits the headers of a message from its body. A continuation line stays with its header.
func headers(b []byte) (lines []string, body []byte, err error) {
	// The first blank line, whatever its line ending: the body may mix both.
	crlf, lf := bytes.Index(b, []byte("\r\n\r\n")), bytes.Index(b, []byte("\n\n"))
	var head, rest []byte
	switch {
	case lf >= 0 && (crlf < 0 || lf < crlf):
		head, rest = b[:lf], b[lf+2:]
	case crlf >= 0:
		head, rest = b[:crlf], b[crlf+4:]
	default:
		return nil, nil, errMIME
	}
	for l := range strings.SplitSeq(strings.ReplaceAll(string(head), "\r\n", "\n"), "\n") {
		if len(lines) > 0 && (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) {
			lines[len(lines)-1] += "\r\n" + l
			continue
		}
		lines = append(lines, l)
	}
	return lines, rest, nil
}

func headerName(l string) string {
	n, _, _ := strings.Cut(l, ":")
	return strings.ToLower(strings.TrimSpace(n))
}

func assemble(l *i18n.Lang, client []byte, m *mail.Message, original []byte) ([]byte, error) {
	lines, body, err := headers(client)
	if err != nil {
		return nil, err
	}
	var head, content []string
	present := map[string]bool{}
	for _, l := range lines {
		n := headerName(l)
		present[n] = true
		switch n {
		case "content-type", "content-transfer-encoding", "content-disposition", "content-id", "content-description":
			content = append(content, l)
		case "mime-version":
		default:
			head = append(head, l)
		}
	}
	if len(content) == 0 {
		content = []string{"Content-Type: text/plain; charset=utf-8"}
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	boundary := "fluid-ng-" + hex.EncodeToString(random[:])

	var b bytes.Buffer
	write := func(ls ...string) {
		for _, l := range ls {
			b.WriteString(l)
			b.WriteString("\r\n")
		}
	}
	write(head...)
	if id := bracketedID(m.MessageID); id != "" {
		if !present["in-reply-to"] {
			write("In-Reply-To: " + id)
		}
		if !present["references"] {
			write("References: " + id)
		}
	}
	write("MIME-Version: 1.0", fmt.Sprintf(`Content-Type: multipart/mixed; boundary="%s"`, boundary), "", "--"+boundary)
	write(content...)
	write("")
	b.Write(body)
	write("", "--"+boundary)
	if original != nil {
		write("Content-Type: message/rfc822", `Content-Disposition: attachment; filename="message.eml"`, "Content-Transfer-Encoding: 8bit", "")
		b.Write(original)
		write("")
	} else {
		write("Content-Type: text/plain; charset=utf-8", "Content-Disposition: inline", "Content-Transfer-Encoding: quoted-printable", "")
		qp := quotedprintable.NewWriter(&b)
		if _, err := io.WriteString(qp, quotation(l, m)); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
		write("")
	}
	write("--" + boundary + "--")
	return b.Bytes(), nil
}

func bracketedID(id string) string {
	if id = strings.TrimSpace(id); id == "" || strings.ContainsAny(id, "\r\n") {
		return ""
	}
	if !strings.HasPrefix(id, "<") {
		return "<" + id + ">"
	}
	return id
}

// quotation is the original's text under a line in l, the writer's language, as the webmail writes
// it. The date's layout is translated with it: an unambiguous one in English.
func quotation(l *i18n.Lang, m *mail.Message) string {
	var b strings.Builder
	date := m.Date.Format(l.T("2006-01-02 15:04|Go date layout of a quotation line"))
	b.WriteString(l.Tf("On %s, %s wrote:", date, mail.Address{Name: m.From, Email: m.Email}.Label()))
	b.WriteString("\r\n")
	for l := range strings.SplitSeq(strings.ReplaceAll(messageText(m), "\r\n", "\n"), "\n") {
		b.WriteString("> " + l + "\r\n")
	}
	return b.String()
}

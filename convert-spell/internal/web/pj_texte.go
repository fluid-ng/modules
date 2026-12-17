// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A text attachment (.txt, .csv…) needs no converter: the viewer shows it as it is, in a fixed
// font, like a text file of Fichiers, up to maxTextPreview.

// textAttachment gives the beginning of a text attachment as UTF-8, for the viewer, which sets it as
// text (textContent), never as HTML. The encoding is read as for an imported CSV (mail.TextOfFile):
// a byte order mark, UTF-8, else Windows-1252. X-Apercu-Coupe says the text was cut.
func (s *Server) textAttachment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	msg, part := r.PathValue("msg"), r.PathValue("part")
	m, err := s.store.Message(ctx, msg)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	i := slices.IndexFunc(m.Attachments, func(a mail.Attachment) bool { return a.Part == part })
	if i < 0 || !m.Attachments[i].PlainText() {
		http.NotFound(w, r)
		return
	}
	p, err := s.store.AttachmentBlob(ctx, msg, part)
	if err != nil {
		s.failure(w, r, err)
		return
	}
	defer p.Body.Close()
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'self'; sandbox")
	raw, err := io.ReadAll(io.LimitReader(p.Body, maxTextPreview+1))
	if err != nil {
		s.log.Warn("text attachment unreadable", "msg", msg, "part", part, "err", err)
		http.Error(w, lang(r).T("This text could not be read."), http.StatusBadGateway)
		return
	}
	cut := len(raw) > maxTextPreview
	if cut {
		raw = wholeChars(raw[:maxTextPreview])
	}
	text := mail.TextOfFile(raw)
	if strings.ContainsRune(text, 0) {
		http.Error(w, lang(r).T("This part has no preview: it is not text."), http.StatusUnsupportedMediaType)
		return
	}
	h.Set("Content-Type", "text/plain; charset=utf-8") // nosniff: security, for every answer
	if cut {
		h.Set("X-Apercu-Coupe", "1")
	}
	if _, err := io.WriteString(w, text); err != nil {
		s.log.Info("content interrupted", "err", err)
	}
}

// wholeChars drops what a cut left of a UTF-8 character; another text is left as it is.
func wholeChars(b []byte) []byte {
	for i := 0; i < utf8.UTFMax && i < len(b); i++ {
		if utf8.Valid(b[:len(b)-i]) {
			return b[:len(b)-i]
		}
	}
	return b
}

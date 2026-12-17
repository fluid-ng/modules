// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"bytes"
	"context"
	"io"
	"unicode/utf8"

	"golang.org/x/net/html/charset"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// maxSentHTML bounds what is read of an HTML body as it was sent, once decoded: the bound of the
// reading pane's own read (web).
const maxSentHTML = 8 << 20

// sentHTML reads an HTML body part as it was sent, in UTF-8, through the download the reading pane
// uses: the session's token, the request's context for a deadline. /service/home gives the part with
// its transfer encoding undone and its own Content-Type: only its charset is left to decode, and
// decoding quoted-printable again would change its text. Past maxSentHTML, the body is cut, and said
// cut.
func (s *Store) sentHTML(ctx context.Context, msg, part string) (string, bool, error) {
	p, err := s.c.Download(ctx, mail.Token(ctx), msg, part)
	if err != nil {
		return "", false, err
	}
	defer p.Body.Close()
	decoded, err := charset.NewReader(p.Body, p.Type)
	if err != nil {
		return "", false, err
	}
	body, err := io.ReadAll(io.LimitReader(decoded, maxSentHTML+1))
	if err != nil {
		return "", false, err
	}
	if len(body) <= maxSentHTML {
		return string(body), false, nil
	}
	return cutHTML(body[:maxSentHTML]), true, nil
}

// cutHTML ends a cut HTML before its last « < »: no tag is left halfway. Without one, it ends at its
// last whole character.
func cutHTML(b []byte) string {
	if i := bytes.LastIndexByte(b, '<'); i >= 0 {
		return string(b[:i])
	}
	for len(b) > 0 {
		if r, n := utf8.DecodeLastRune(b); r != utf8.RuneError || n > 1 {
			break
		}
		b = b[:len(b)-1]
	}
	return string(b)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

var (
	// A file bigger, on its own, than what the account may keep waiting (overQuota) or than the server takes is refused alike: the core
	// no longer refuses for « full », it drops the oldest unused files itself (a message then says that a file is gone: errFileGone).
	errExportTooBig  = mail.Say(i18n.New("The file is too big for the server."))
	errImportGone    = mail.Say(i18n.New("The file is no longer on the server: send it again."))
	errUploadBusy    = mail.Say(i18n.New("The server cannot take the file just now: try again in a moment."))
	errTooManyFiles  = mail.Say(i18n.New("The message has more files than the server takes."))
	errFileGone      = mail.Say(i18n.New("A file of the message is no longer there: attach it again."))
	errSharedFile    = mail.Say(i18n.New("A file of a shared mailbox cannot be attached from here yet."))
	maxFileParts     = 200 // of the 256 parts of a creation, what is left to the structure of the body
	uploadIDSeparate = "~"
)

// An upload is known to the form by an identifier of the front's own: the core's blob, and the name the file was given, which the
// core does not keep (it keeps the type). Nothing is kept by the front: the form carries all, and a blob the core does not know
// is refused by the core (blobNotFound).
func uploadID(blobID, name string) string {
	return blobID + uploadIDSeparate + base64.RawURLEncoding.EncodeToString([]byte(name))
}

// readUploadID gives the blob and the name of an identifier uploadID made.
func readUploadID(id string) (blobID, name string, ok bool) {
	b, n, found := strings.Cut(id, uploadIDSeparate)
	raw, err := base64.RawURLEncoding.DecodeString(n)
	if !found || b == "" || err != nil || strings.ContainsAny(b, " \t\r\n\x00<>\"\\") || len(b) > 255 {
		return "", "", false
	}
	return b, string(raw), true
}

// Upload sends a file to the core, at the address the session gives for the account (RFC 8620, 6.1), and gives the identifier the
// form attaches it by. The type is the one the browser gave, read as a media type; the core keeps it with the blob.
func (s *Store) Upload(ctx context.Context, name, typeMIME string, body io.Reader) (string, error) {
	// Only the files of a message are offered: the others (the photo of a contact, the files of the account's space, the images of a
	// signature) would send the file and then find that what they are for is not offered, and leave a blob that counts in the quota.
	if !mail.IsMessageFile(ctx) {
		return "", mail.ErrNotOffered
	}
	j, t, err := s.jmapSession(ctx)
	if err != nil {
		return "", err
	}
	if j.UploadURL == "" {
		return "", mail.ErrNotOffered
	}
	typ := "application/octet-stream"
	if mt, params, err := mime.ParseMediaType(typeMIME); err == nil && strings.Contains(mt, "/") {
		if f := mime.FormatMediaType(mt, params); f != "" {
			typ = f
		}
	}
	blob, err := s.putBlob(ctx, j, t, typ, body)
	if err != nil {
		return "", err
	}
	return uploadID(blob, name), nil
}

// putBlob uploads a body to the account's own upload address, and gives the blob's identifier. What the core refuses is said in the
// front's words.
func (s *Store) putBlob(ctx context.Context, j *jmapSession, t, typ string, body io.Reader) (string, error) {
	if j.UploadURL == "" {
		return "", mail.ErrNotOffered
	}
	path := pathOf(strings.NewReplacer("{accountId}", url.PathEscape(j.mailAccount())).Replace(j.UploadURL))
	blob, _, err := s.c.upload(ctx, path, t, typ, body)
	if err != nil {
		var u *UploadRefusal
		if errors.As(err, &u) {
			switch {
			case u.Status == http.StatusUnauthorized:
				s.forget(t)
				return "", mail.ErrSession
			case u.Status == http.StatusRequestEntityTooLarge:
				return "", mail.ErrTooLarge
			case u.Status == http.StatusServiceUnavailable || u.Status == http.StatusTooManyRequests:
				return "", errUploadBusy
			}
		}
		return "", jmapError(err)
	}
	return blob, nil
}

// filePart is a file of a message: a blob of the core, put in a part of its own.
type filePart struct {
	blobID, name, typ, cid string
	inline                 bool // a body image, called by cid: in the HTML
}

// json is the part as a creation gives it (RFC 8621, 4.6): the core takes the octets of the blob, and the type of the blob when
// none is given.
func (f filePart) json() map[string]any {
	p := map[string]any{"blobId": f.blobID, "disposition": "attachment"}
	if f.inline {
		p["disposition"], p["cid"] = "inline", f.cid
	}
	if n := fileName(f.name); n != "" {
		p["name"] = n
	}
	if f.typ != "" {
		p["type"] = f.typ
	}
	return p
}

// fileParts resolves the files of a composition into the parts of the message: uploads by their identifier, parts and whole
// messages of the account by the blob the core gives them. What is not offered is said before any call: the contact cards (they come
// with the contacts) and the files of the account's space.
func (s *Store) fileParts(ctx context.Context, j *jmapSession, r *mail.Compose) ([]filePart, error) {
	if len(r.Contacts) > 0 || len(r.Documents) > 0 {
		return nil, mail.ErrNotOffered
	}
	// The bound is counted before anything is read.
	if len(r.Attachments)+len(r.Images)+len(r.Reuses)+len(r.Inline)+len(r.Messages) > maxFileParts {
		return nil, errTooManyFiles
	}
	var out []filePart
	for _, id := range r.Attachments {
		b, n, ok := readUploadID(id)
		if !ok {
			return nil, errFileGone
		}
		out = append(out, filePart{blobID: b, name: n})
	}
	for _, im := range r.Images {
		b, n, ok := readUploadID(im.Upload)
		if !ok || !validCID(im.CID) {
			return nil, errFileGone
		}
		out = append(out, filePart{blobID: b, name: n, cid: im.CID, inline: true})
	}
	// The parts of messages, and the messages: one read of each message.
	need := map[string]bool{}
	raw := func(front string) (string, error) {
		acct, id, err := j.accountOf(front)
		if err != nil {
			return "", mail.ErrNotFound
		}
		if acct != "" {
			return "", errSharedFile
		}
		need[id] = true
		return id, nil
	}
	type ref struct {
		msg, part, name, cid string
		inline               bool
	}
	var refs []ref
	for _, x := range r.Reuses {
		id, err := raw(x.Msg)
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref{msg: id, part: x.Part, name: x.Name})
	}
	for _, x := range r.Inline {
		id, err := raw(x.Msg)
		if err != nil {
			return nil, err
		}
		if !validCID(x.CID) {
			return nil, errFileGone
		}
		refs = append(refs, ref{msg: id, part: x.Part, name: x.Name, cid: x.CID, inline: true})
	}
	var whole []string
	for _, m := range r.Messages {
		id, err := raw(m)
		if err != nil {
			return nil, err
		}
		whole = append(whole, id)
	}
	if len(need) > 0 {
		ids := make([]string, 0, len(need))
		for id := range need {
			ids = append(ids, id)
		}
		es, err := s.coreMessages(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, x := range refs {
			e, ok := es[x.msg]
			if !ok {
				return nil, errFileGone
			}
			p, ok := e.Structure.find(x.part)
			if !ok || p.BlobID == "" || x.name != "" && (p.Name == nil || *p.Name != x.name) {
				// The parts of a draft are numbered anew at each write: its own files are found again by their name.
				p, ok = e.Structure.named(x.name)
			}
			if !ok || p.BlobID == "" {
				return nil, errFileGone
			}
			f := filePart{blobID: p.BlobID, typ: p.Type, cid: x.cid, inline: x.inline}
			if p.Name != nil {
				f.name = *p.Name
			}
			out = append(out, f)
		}
		for _, id := range whole {
			e, ok := es[id]
			if !ok || e.BlobID == "" {
				return nil, errFileGone
			}
			out = append(out, filePart{blobID: e.BlobID, typ: "message/rfc822", name: emlName(e.Subject)})
		}
	}
	if len(out) > maxFileParts {
		return nil, errTooManyFiles
	}
	return out, nil
}

// emlName is the name of a message attached whole: its subject, as a file name, with .eml.
func emlName(subject string) string {
	n := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
			return ' '
		}
		return r
	}, subject)), " ")
	if n == "" {
		n = "message"
	}
	return fileName(n + ".eml")
}

// maxNameBytes is the longest name of a part the core takes (255 octets).
const maxNameBytes = 255

// fileName is a name the core takes for a part: without a control character (a line end or a NUL makes it refuse the whole message),
// and at most 255 octets, cut on the boundary of a character with its extension kept.
func fileName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name))
	if len(name) <= maxNameBytes {
		return name
	}
	ext := path.Ext(name)
	if len(ext) > 20 {
		ext = ""
	}
	base := name[:len(name)-len(ext)]
	n := maxNameBytes - len(ext)
	for n > 0 && !utf8.RuneStart(base[n]) {
		n--
	}
	return base[:n] + ext
}

// validCID is a Content-ID the core takes as the one of an inline part: a token, as the HTML names it after cid:.
func validCID(c string) bool {
	return c != "" && len(c) <= 255 && !strings.ContainsAny(c, " \t\r\n\x00<>\"\\")
}

// named finds an attachment by its name, when the number of its part has changed.
func (p corePartTree) named(name string) (corePart, bool) {
	if name == "" {
		return corePart{}, false
	}
	if p.Name != nil && *p.Name == name && p.BlobID != "" {
		return p.corePart, true
	}
	for _, s := range p.SubParts {
		if f, ok := s.named(name); ok {
			return f, true
		}
	}
	return corePart{}, false
}

// attachSource is what a message gives to be attached again: the blob of the whole message, its subject for the name of the
// file, and its parts.
type attachSource struct {
	ID        string       `json:"id"`
	BlobID    string       `json:"blobId"`
	Subject   string       `json:"subject"`
	Structure corePartTree `json:"bodyStructure"`
}

// coreMessages reads the messages of the account's own, by the core's identifiers, as many at once as the core takes.
func (s *Store) coreMessages(ctx context.Context, ids []string) (map[string]attachSource, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]attachSource{}
	var calls []invocation
	for piece := range slices.Chunk(ids, j.maxGet()) {
		calls = append(calls, call("Email/get", map[string]any{"accountId": j.mailAccount(), "ids": piece,
			"properties": []string{"blobId", "subject", "bodyStructure"}}, "a"+strconv.Itoa(len(calls))))
	}
	rs, err := s.apiAll(ctx, []string{capCore, capMail}, calls...)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		var got struct {
			List []attachSource `json:"list"`
		}
		if err := decode(r, "Email/get", &got); err != nil {
			return nil, err
		}
		for _, e := range got.List {
			out[e.ID] = e
		}
	}
	return out, nil
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"net/url"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// corePartTree is a part of the bodyStructure of an Email (RFC 8621, 4.1.4).
type corePartTree struct {
	corePart
	SubParts []corePartTree `json:"subParts"`
}

// find walks the tree for the part of that number.
func (p corePartTree) find(partID string) (corePart, bool) {
	if p.PartID == partID && p.PartID != "" {
		return p.corePart, true
	}
	for _, s := range p.SubParts {
		if f, ok := s.find(partID); ok {
			return f, true
		}
	}
	return corePart{}, false
}

// download opens a blob of the account by the address the session gives (RFC 8620, 6.2). The name and the type are
// those the front chooses, never those of the address a mail gave.
func (s *Store) download(ctx context.Context, acct, blobID, name, contentType string) (*mail.AttachmentBlob, error) {
	j, t, err := s.jmapSession(ctx)
	if err != nil {
		return nil, err
	}
	if j.DownloadURL == "" {
		return nil, mail.ErrNotOffered
	}
	r := strings.NewReplacer("{accountId}", url.PathEscape(j.coreAccount(acct)), "{blobId}", url.PathEscape(blobID),
		"{name}", url.PathEscape(name), "{type}", url.QueryEscape(contentType))
	resp, err := s.c.open(ctx, pathOf(r.Replace(j.DownloadURL)), t, nil)
	if err != nil {
		return nil, jmapError(err)
	}
	return &mail.AttachmentBlob{Name: name, Type: contentType, Body: resp.Body}, nil
}

// AttachmentBlob opens an attachment: the part of that number of the message. Its name and its type are those the core
// read in the message, not those of the address.
func (s *Store) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	if !mail.ValidPart(part) {
		return nil, mail.ErrNotFound
	}
	acct, raw, err := s.accountOf(ctx, msg)
	if err != nil {
		return nil, err
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Email/get", map[string]any{"accountId": s.coreAccount(ctx, acct), "ids": []string{raw},
		"properties": []string{"bodyStructure"}}, "e"))
	if err != nil {
		return nil, err
	}
	var got struct {
		List []struct {
			Structure corePartTree `json:"bodyStructure"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Email/get", &got); err != nil {
		return nil, err
	}
	if len(got.List) == 0 {
		return nil, mail.ErrNotFound
	}
	p, ok := got.List[0].Structure.find(part)
	if !ok || p.BlobID == "" {
		return nil, mail.ErrNotFound
	}
	name := ""
	if p.Name != nil {
		name = *p.Name
	}
	if name == "" {
		name = "attachment"
		if strings.EqualFold(p.Type, "message/rfc822") {
			name = "message"
		}
	}
	if strings.EqualFold(p.Type, "message/rfc822") && !strings.HasSuffix(strings.ToLower(name), ".eml") {
		name += ".eml"
	}
	return s.download(ctx, acct, p.BlobID, name, strings.ToLower(p.Type))
}

// Original opens the message as it was received, headers included: the blob of the Email itself.
func (s *Store) Original(ctx context.Context, msg string) (*mail.AttachmentBlob, error) {
	acct, raw, err := s.accountOf(ctx, msg)
	if err != nil {
		return nil, err
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail}, call("Email/get", map[string]any{"accountId": s.coreAccount(ctx, acct), "ids": []string{raw},
		"properties": []string{"blobId"}}, "e"))
	if err != nil {
		return nil, err
	}
	var got struct {
		List []struct {
			BlobID string `json:"blobId"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Email/get", &got); err != nil {
		return nil, err
	}
	if len(got.List) == 0 || got.List[0].BlobID == "" {
		return nil, mail.ErrNotFound
	}
	return s.download(ctx, acct, got.List[0].BlobID, "message.eml", "message/rfc822")
}

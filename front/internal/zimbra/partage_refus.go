// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"html"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// DeclineShare sends the message that declines a share, as Classic does (ZmShare._createMsg in
// DECLINE mode): from the account, its text and its HTML beside the share's description, which
// clients read (xml/x-zimbra-share). That type is neither a registered one nor an « x- » token (RFC 2045, 5.1; RFC 6838,
// 4.2): it is Classic's own, read by its clients, kept as it is, and partage_refus_test.go reads it back. The description
// names the account by its identifier, which GetInfo gives. The server keeps the share granted: declining tells, it takes nothing back.
func (s *Store) DeclineShare(ctx context.Context, d mail.ShareDecline) error {
	var me struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Attrs struct {
			Attrs struct {
				DisplayName string `json:"displayName"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "attrs", "rights": ""}, &me); err != nil {
		return err
	}
	display := me.Attrs.Attrs.DisplayName
	from := map[string]any{"t": "f", "a": me.Name}
	if display != "" {
		from["p"] = display
	}
	e := []map[string]any{from}
	for _, a := range d.To {
		x := map[string]any{"t": "t", "a": a.Email}
		if a.Name != "" {
			x["p"] = a.Name
		}
		e = append(e, x)
	}
	p := d.Share
	grantor := p.NameOwner
	if grantor == "" {
		grantor = p.Owner
	}
	grantee := display
	if grantee == "" {
		grantee = me.Name
	}
	desc := `<share xmlns="urn:zimbraShare" version="0.2" action="decline" >` + "\n" +
		`  <grantee id="` + esc(me.ID) + `" email="` + esc(me.Name) + `" name="` + esc(grantee) + `" />` + "\n" +
		`  <grantor id="` + esc(p.IDOwner) + `" email="` + esc(p.Owner) + `" name="` + esc(grantor) + `" />` + "\n" +
		`  <link id="` + esc(p.IDFolder) + `" name="` + esc(p.Path[strings.LastIndex(p.Path, "/")+1:]) + `" view="` + esc(p.View) +
		`" perm="` + esc(p.Rights) + `" />` + "\n" +
		`  <notes>` + esc(d.Note) + `</notes>` + "\n" +
		`</share>`
	m := map[string]any{"e": e, "su": content{d.Subject}, "mp": []any{map[string]any{"ct": "multipart/alternative", "mp": []any{
		map[string]any{"ct": "text/plain", "content": content{d.Text}},
		map[string]any{"ct": "text/html", "content": content{d.HTML}},
		map[string]any{"ct": "xml/x-zimbra-share", "content": content{desc}},
	}}}}
	return s.call(ctx, "SendMsg", map[string]any{"_jsns": nsMail, "m": m}, nil)
}

// esc writes a value for an XML attribute or text.
func esc(v string) string { return html.EscapeString(v) }

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	nsAccount      = "urn:zimbraAccount"
	defaultPersona = "DEFAULT" // the name Zimbra gives the account's own identity
)

type identityZ struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Attrs struct {
		FromName     string     `json:"zimbraPrefFromDisplay"`
		FromAddress  string     `json:"zimbraPrefFromAddress"`
		ReplyTo      string     `json:"zimbraPrefReplyToEnabled"`
		ReplyToName  string     `json:"zimbraPrefReplyToDisplay"`
		ReplyToEmail string     `json:"zimbraPrefReplyToAddress"`
		Signature    string     `json:"zimbraPrefDefaultSignatureId"`
		ReplySig     string     `json:"zimbraPrefForwardReplySignatureId"`
		WhenSentTo   string     `json:"zimbraPrefWhenSentToEnabled"`
		SentTo       valuesPref `json:"zimbraPrefWhenSentToAddresses"`
		WhenInFolder string     `json:"zimbraPrefWhenInFoldersEnabled"`
		InFolders    valuesPref `json:"zimbraPrefWhenInFolderIds"`
	} `json:"_attrs"`
}

func (i identityZ) persona() mail.Persona {
	a := i.Attrs
	p := mail.Persona{ID: i.ID, Name: i.Name, Default: i.Name == defaultPersona, FromName: a.FromName, FromAddress: a.FromAddress,
		SignatureID: a.Signature, ReplySignatureID: a.ReplySig, AutoReply: strings.EqualFold(a.WhenSentTo, "TRUE"), AutoAddresses: a.SentTo,
		FolderRule: strings.EqualFold(a.WhenInFolder, "TRUE"), FolderIDs: a.InFolders}
	if strings.EqualFold(a.ReplyTo, "TRUE") {
		p.ReplyToName, p.ReplyToAddress = a.ReplyToName, a.ReplyToEmail
	}
	return p
}

// Personas reads the identities in the order Classic shows them: the account's own, then by name.
func (s *Store) Personas(ctx context.Context) ([]mail.Persona, error) {
	var info struct {
		Name       string `json:"name"`
		Identities struct {
			Identity []identityZ `json:"identity"`
		} `json:"identities"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "idents", "rights": ""}, &info); err != nil {
		return nil, err
	}
	out := make([]mail.Persona, 0, len(info.Identities.Identity))
	for _, i := range info.Identities.Identity {
		p := i.persona()
		if p.FromAddress == "" {
			p.FromAddress = info.Name
		}
		out = append(out, p)
	}
	if len(out) == 0 { // never seen on a server, but the account can always write as itself
		out = append(out, mail.Persona{Name: defaultPersona, Default: true, FromAddress: info.Name})
	}
	slices.SortStableFunc(out, func(a, b mail.Persona) int {
		switch {
		case a.Default == b.Default:
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		case a.Default:
			return -1
		}
		return 1
	})
	return out, nil
}

func yesNo(v bool) string {
	if v {
		return "TRUE"
	}
	return "FALSE"
}

// SavePersona writes only what the form shows. Whatever else the identity holds stays as it is.
func (s *Store) SavePersona(ctx context.Context, p mail.Persona) error {
	var sentTo, inFolders any = "", ""
	if len(p.AutoAddresses) > 0 {
		sentTo = p.AutoAddresses
	}
	if len(p.FolderIDs) > 0 {
		inFolders = p.FolderIDs
	}
	attrs := map[string]any{"zimbraPrefFromDisplay": p.FromName, "zimbraPrefFromAddress": p.FromAddress,
		"zimbraPrefReplyToEnabled": yesNo(p.ReplyToAddress != ""), "zimbraPrefReplyToDisplay": p.ReplyToName, "zimbraPrefReplyToAddress": p.ReplyToAddress,
		"zimbraPrefDefaultSignatureId": p.SignatureID, "zimbraPrefForwardReplySignatureId": p.ReplySignatureID,
		"zimbraPrefWhenSentToEnabled": yesNo(p.AutoReply), "zimbraPrefWhenSentToAddresses": sentTo,
		"zimbraPrefWhenInFoldersEnabled": yesNo(p.FolderRule), "zimbraPrefWhenInFolderIds": inFolders}
	identity := map[string]any{"_attrs": attrs}
	request := "ModifyIdentity"
	switch {
	case p.ID == "":
		request, identity["name"] = "CreateIdentity", p.Name
	case p.Default:
		identity["id"] = p.ID
	default:
		identity["id"], attrs["zimbraPrefIdentityName"] = p.ID, p.Name
	}
	err := s.call(ctx, request, map[string]any{"_jsns": nsAccount, "identity": identity}, nil)
	return existsError(err, "account.IDENTITY_EXISTS")
}

// DeletePersona removes a persona.
func (s *Store) DeletePersona(ctx context.Context, id string) error {
	return s.call(ctx, "DeleteIdentity", map[string]any{"_jsns": nsAccount, "identity": map[string]any{"id": id}}, nil)
}

func existsError(err error, code string) error {
	var fault *Fault
	if errors.As(err, &fault) && fault.Code == code {
		return mail.ErrExistsAlready
	}
	return err
}

type signatureZ struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	CID  un[struct {
		Content string `json:"_content"`
	}] `json:"cid"`
	Content []struct {
		Type    string `json:"type"`
		Content string `json:"_content"`
	} `json:"content"`
}

func (z signatureZ) html() string {
	text := ""
	for _, c := range z.Content {
		switch c.Type {
		case "text/html":
			return c.Content
		case "text/plain":
			text = c.Content
		}
	}
	if text == "" {
		return ""
	}
	return "<p>" + strings.ReplaceAll(escape(text), "\n", "<br>") + "</p>"
}

// Signatures lists the signatures, by name.
func (s *Store) Signatures(ctx context.Context) ([]mail.Signature, error) {
	var info struct {
		Signatures struct {
			Signature []signatureZ `json:"signature"`
		} `json:"signatures"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "sigs", "rights": ""}, &info); err != nil {
		return nil, err
	}
	out := make([]mail.Signature, 0, len(info.Signatures.Signature))
	for _, z := range info.Signatures.Signature {
		out = append(out, mail.Signature{ID: z.ID, Name: z.Name, HTML: z.html(), ContactID: strings.TrimSpace(z.CID.V.Content)})
	}
	slices.SortStableFunc(out, func(a, b mail.Signature) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// SaveSignature writes both forms: a message in plain text would otherwise keep the old text.
func (s *Store) SaveSignature(ctx context.Context, sig mail.Signature) error {
	signature := map[string]any{"name": sig.Name, "content": []any{
		map[string]any{"type": "text/plain", "_content": textOfHTML(sig.HTML)}, map[string]any{"type": "text/html", "_content": sig.HTML}}}
	request := "CreateSignature"
	if sig.ID != "" {
		request, signature["id"] = "ModifySignature", sig.ID
	}
	// The card goes with it, or none: an empty cid takes it off a signature that had one.
	if sig.ContactID != "" || sig.ID != "" {
		signature["cid"] = map[string]any{"_content": sig.ContactID}
	}
	err := s.call(ctx, request, map[string]any{"_jsns": nsAccount, "signature": signature}, nil)
	return existsError(err, "account.SIGNATURE_EXISTS")
}

// DeleteSignature removes a signature.
func (s *Store) DeleteSignature(ctx context.Context, id string) error {
	return s.call(ctx, "DeleteSignature", map[string]any{"_jsns": nsAccount, "signature": map[string]any{"id": id}}, nil)
}

// SendAddresses reads what the server accepts as a From address: the account, its aliases and what
// the administrator allowed.
func (s *Store) SendAddresses(ctx context.Context) (mail.SendAddresses, error) {
	var info struct {
		Name  string `json:"name"`
		Attrs struct {
			Attrs struct {
				Aliases valuesPref `json:"zimbraMailAlias"`
				Allowed valuesPref `json:"zimbraAllowFromAddress"`
				Any     string     `json:"zimbraAllowAnyFromAddress"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": nsAccount, "sections": "attrs", "rights": ""}, &info); err != nil {
		return mail.SendAddresses{}, err
	}
	a := info.Attrs.Attrs
	out := mail.SendAddresses{Addresses: []string{info.Name}, Any: strings.EqualFold(a.Any, "TRUE")}
	for _, address := range slices.Concat(a.Aliases, a.Allowed) {
		if !slices.ContainsFunc(out.Addresses, func(x string) bool { return strings.EqualFold(x, address) }) {
			out.Addresses = append(out.Addresses, address)
		}
	}
	return out, nil
}

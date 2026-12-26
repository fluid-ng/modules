// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The identities of the account (RFC 8621, 6) are its personas and its signatures: an address, a display name, a reply address,
// and one signature. The core keeps the signature in both forms, as given, and does not derive the text of the HTML.
var (
	errIdentityAddressFixed = mail.Say(i18n.New("The sending address of an identity cannot change: create another identity."))
	errIdentityAddress      = mail.Say(i18n.New("The server does not accept this sending address."))
	errIdentityName         = mail.Say(i18n.New("The server does not accept this display name."))
	errIdentityReplyTo      = mail.Say(i18n.New("The server does not accept this reply address."))
	errIdentitySignature    = mail.Say(i18n.New("The server does not accept this signature."))
	errIdentityMain         = mail.Say(i18n.New("The main identity cannot be deleted."))
)

// IdentityBased tells the pages that a persona here is an identity of the core.
func (s *Store) IdentityBased() bool { return true }

type identityAddress struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

type identityRow struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Email         string            `json:"email"`
	ReplyTo       []identityAddress `json:"replyTo"`
	Bcc           []identityAddress `json:"bcc"`
	TextSignature string            `json:"textSignature"`
	HTMLSignature string            `json:"htmlSignature"`
	MayDelete     *bool             `json:"mayDelete"`
}

// coreIdentities reads every identity of the account, and the address the account signs in with.
func (s *Store) coreIdentities(ctx context.Context) ([]identityRow, string, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return nil, "", err
	}
	_, rs, err := s.api(ctx, []string{capCore, capMail, capSubmission},
		call("Identity/get", map[string]any{"accountId": j.mailAccount()}, "i"))
	if err != nil {
		return nil, "", notOffered(err)
	}
	var got struct {
		List []identityRow `json:"list"`
	}
	if err := decode(rs[0], "Identity/get", &got); err != nil {
		return nil, "", notOffered(err)
	}
	return got.List, j.Username, nil
}

// persona reads an identity. The account's own is the one the core says cannot be deleted (mayDelete false): the address it signed in with
// may be an alias, so it is not the main address.
func (r identityRow) persona() mail.Persona {
	p := mail.Persona{ID: r.ID, FromName: r.Name, FromAddress: r.Email, Default: r.MayDelete != nil && !*r.MayDelete}
	if len(r.ReplyTo) > 0 {
		p.ReplyToName, p.ReplyToAddress = r.ReplyTo[0].Name, r.ReplyTo[0].Email
	}
	for _, b := range r.Bcc {
		p.Bcc = append(p.Bcc, b.Email)
	}
	if r.HTMLSignature != "" || r.TextSignature != "" {
		p.SignatureID, p.ReplySignatureID = r.ID, r.ID
	}
	return p
}

// Personas lists the identities, the account's own first.
func (s *Store) Personas(ctx context.Context) ([]mail.Persona, error) {
	rows, _, err := s.coreIdentities(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]mail.Persona, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.persona())
	}
	slices.SortStableFunc(out, func(a, b mail.Persona) int {
		switch {
		case a.Default && !b.Default:
			return -1
		case b.Default && !a.Default:
			return 1
		}
		return 0
	})
	return out, nil
}

// Signatures lists the signature of each identity: its ID is the identity's, and it has no name of its own.
func (s *Store) Signatures(ctx context.Context) ([]mail.Signature, error) {
	rows, _, err := s.coreIdentities(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]mail.Signature, 0, len(rows))
	for _, r := range rows {
		name := r.Email
		if r.Name != "" {
			name = r.Name + " <" + r.Email + ">"
		}
		out = append(out, mail.Signature{ID: r.ID, Name: name, HTML: r.HTMLSignature, Text: r.TextSignature})
	}
	return out, nil
}

// SendAddresses are the addresses of the identities, the main address first: the core sends from no other.
func (s *Store) SendAddresses(ctx context.Context) (mail.SendAddresses, error) {
	rows, login, err := s.coreIdentities(ctx)
	if err != nil {
		return mail.SendAddresses{}, err
	}
	// The main address first (the identity the core keeps), then the others; without one the core marks, the address of the login.
	main := login
	for _, r := range rows {
		if r.MayDelete != nil && !*r.MayDelete {
			main = r.Email
			break
		}
	}
	out := mail.SendAddresses{Addresses: []string{main}}
	for _, r := range rows {
		if !slices.ContainsFunc(out.Addresses, func(a string) bool { return strings.EqualFold(a, r.Email) }) {
			out.Addresses = append(out.Addresses, r.Email)
		}
	}
	return out, nil
}

// Senders lists the addresses to write from: the identities, the account's own first. A delegation is not offered here.
func (s *Store) Senders(ctx context.Context) ([]mail.Sender, error) {
	personas, err := s.Personas(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]mail.Sender, 0, len(personas))
	for i := range personas {
		out = append(out, mail.Sender{Name: personas[i].FromName, Email: personas[i].FromAddress, Persona: &personas[i]})
	}
	return out, nil
}

func replyToOf(name, email string) []identityAddress {
	if email == "" {
		return nil
	}
	return []identityAddress{{Name: name, Email: email}}
}

// SavePersona creates an identity, or updates the one with this ID: only what changed is sent (the name and the reply address;
// the address of an identity does not change, and the signatures are written by SaveSignature).
func (s *Store) SavePersona(ctx context.Context, p mail.Persona) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	args := map[string]any{"accountId": j.mailAccount()}
	key := "n"
	if p.ID == "" {
		args["create"] = map[string]any{key: map[string]any{"email": p.FromAddress, "name": p.FromName, "replyTo": replyToOf(p.ReplyToName, p.ReplyToAddress)}}
	} else {
		rows, _, err := s.coreIdentities(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(rows, func(r identityRow) bool { return r.ID == p.ID })
		if i < 0 {
			return mail.ErrNotFound
		}
		stored := rows[i]
		if !strings.EqualFold(stored.Email, p.FromAddress) {
			return errIdentityAddressFixed
		}
		change := map[string]any{}
		if stored.Name != p.FromName {
			change["name"] = p.FromName
		}
		was := stored.persona()
		if was.ReplyToAddress != p.ReplyToAddress || (p.ReplyToAddress != "" && was.ReplyToName != p.ReplyToName) {
			change["replyTo"] = replyToOf(p.ReplyToName, p.ReplyToAddress)
		}
		if len(change) == 0 {
			return nil
		}
		key = p.ID
		args["update"] = map[string]any{key: change}
	}
	return s.identitySet(ctx, args, key)
}

// DeletePersona destroys an identity; the core keeps the account's own.
func (s *Store) DeletePersona(ctx context.Context, id string) error {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	return s.identitySet(ctx, map[string]any{"accountId": j.mailAccount(), "destroy": []string{id}}, id)
}

// SaveSignature writes the signature of an identity, in both forms. A signature of no identity is not offered; the name stays the identity's.
func (s *Store) SaveSignature(ctx context.Context, sig mail.Signature) error {
	return s.writeSignature(ctx, sig.ID, sig.HTML, sig.Text)
}

// DeleteSignature empties the signature of an identity.
func (s *Store) DeleteSignature(ctx context.Context, id string) error {
	return s.writeSignature(ctx, id, "", "")
}

func (s *Store) writeSignature(ctx context.Context, id, html, text string) error {
	if id == "" {
		return mail.ErrNotOffered
	}
	rows, _, err := s.coreIdentities(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rows, func(r identityRow) bool { return r.ID == id })
	if i < 0 {
		return mail.ErrNotFound
	}
	change := map[string]any{}
	if rows[i].HTMLSignature != html {
		change["htmlSignature"] = html
	}
	if rows[i].TextSignature != text {
		change["textSignature"] = text
	}
	if len(change) == 0 {
		return nil
	}
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return err
	}
	return s.identitySet(ctx, map[string]any{"accountId": j.mailAccount(), "update": map[string]any{id: change}}, id)
}

// identitySet calls Identity/set and says what the core refused for this key. The core sends no description with invalidProperties:
// the properties tell which.
func (s *Store) identitySet(ctx context.Context, args map[string]any, key string) error {
	_, rs, err := s.api(ctx, []string{capCore, capMail, capSubmission}, call("Identity/set", args, "s"))
	if err != nil {
		return notOffered(err)
	}
	var got struct {
		NotCreated   map[string]setRefusal `json:"notCreated"`
		NotUpdated   map[string]setRefusal `json:"notUpdated"`
		NotDestroyed map[string]setRefusal `json:"notDestroyed"`
	}
	if err := decode(rs[0], "Identity/set", &got); err != nil {
		return setError(err)
	}
	for _, list := range []map[string]setRefusal{got.NotCreated, got.NotUpdated} {
		if r, bad := list[key]; bad {
			return identityRefusal(r)
		}
	}
	if r, bad := got.NotDestroyed[key]; bad {
		if r.Type == "forbidden" {
			return errIdentityMain
		}
		return r.err()
	}
	return nil
}

func identityRefusal(r setRefusal) error {
	switch r.Type {
	case "forbiddenFrom":
		return errForbiddenFrom
	case "invalidProperties":
		switch {
		case slices.Contains(r.Properties, "email"):
			return errIdentityAddress
		case slices.Contains(r.Properties, "name"):
			return errIdentityName
		case slices.Contains(r.Properties, "replyTo"):
			return errIdentityReplyTo
		case slices.Contains(r.Properties, "htmlSignature"), slices.Contains(r.Properties, "textSignature"):
			return errIdentitySignature
		}
	}
	return r.err()
}

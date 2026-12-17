// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

const demoAccountID = "compte-demo"

func demoSignatures(main string) []mail.Signature {
	return []mail.Signature{
		{ID: "sig-principale", Name: "Principale", HTML: main},
		{ID: "sig-remplacement", Name: "Remplacement", HTML: "<p>Service de remplacement<br>Tours</p>"},
	}
}

func demoPersonas() []mail.Persona {
	return []mail.Persona{
		{ID: demoAccountID, Name: "DEFAULT", Default: true, FromName: meDemo.Name, FromAddress: meDemo.Email,
			SignatureID: "sig-principale", ReplySignatureID: "sig-principale"},
		{ID: "persona-remplacement", Name: "Remplacement", FromName: "Service de remplacement", FromAddress: "remplacement@exemple.fr",
			SignatureID: "sig-remplacement", ReplySignatureID: "sig-remplacement", AutoReply: true, AutoAddresses: []string{"remplacement@exemple.fr"}},
	}
}

// Personas lists the personas, the account's own first.
func (s *Store) Personas(context.Context) ([]mail.Persona, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.personas), nil
}

// SavePersona creates or updates a persona.
func (s *Store) SavePersona(_ context.Context, p mail.Persona) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.personas {
		if e.ID != p.ID && strings.EqualFold(e.Name, p.Name) {
			return mail.ErrExistsAlready
		}
	}
	if i := slices.IndexFunc(s.personas, func(e mail.Persona) bool { return e.ID == p.ID }); i >= 0 {
		s.personas[i] = p
		return nil
	}
	s.next++
	p.ID = "persona-" + strconv.Itoa(s.next)
	s.personas = append(s.personas, p)
	slices.SortStableFunc(s.personas[1:], func(a, b mail.Persona) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return nil
}

// DeletePersona removes a persona.
func (s *Store) DeletePersona(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.personas = slices.DeleteFunc(s.personas, func(e mail.Persona) bool { return e.ID == id })
	return nil
}

// Signatures lists the signatures.
func (s *Store) Signatures(context.Context) ([]mail.Signature, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.signatures), nil
}

// SaveSignature creates or updates a signature.
func (s *Store) SaveSignature(_ context.Context, sig mail.Signature) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.signatures {
		if e.ID != sig.ID && strings.EqualFold(e.Name, sig.Name) {
			return mail.ErrExistsAlready
		}
	}
	if i := slices.IndexFunc(s.signatures, func(e mail.Signature) bool { return e.ID == sig.ID }); i >= 0 {
		s.signatures[i] = sig
		return nil
	}
	s.next++
	sig.ID = "sig-" + strconv.Itoa(s.next)
	s.signatures = append(s.signatures, sig)
	return nil
}

// DeleteSignature removes a signature.
func (s *Store) DeleteSignature(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signatures = slices.DeleteFunc(s.signatures, func(e mail.Signature) bool { return e.ID == id })
	return nil
}

// SendAddresses lists what the demo account may send from.
func (s *Store) SendAddresses(context.Context) (mail.SendAddresses, error) {
	return mail.SendAddresses{Addresses: []string{meDemo.Email, "remplacement@exemple.fr", "accueil@exemple.fr"}}, nil
}

func (s *Store) ownSignature() string {
	for _, sig := range s.signatures {
		if sig.ID == s.personas[0].SignatureID {
			return sig.HTML
		}
	}
	return ""
}

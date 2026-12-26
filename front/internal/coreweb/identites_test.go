// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"errors"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func identityWorld(f *fakeCore) {
	gestesWorld(f)
	f.Identities = []map[string]any{
		{"id": "i2", "name": "Team", "email": "team@example.org", "replyTo": []any{map[string]any{"name": "Desk", "email": "desk@example.org"}},
			"bcc": []any{map[string]any{"email": "archive@example.org"}}, "htmlSignature": "<p>Team</p>", "textSignature": "Team", "mayDelete": true},
		{"id": "i1", "name": "Alice A", "email": "a@example.org", "htmlSignature": "", "textSignature": "", "mayDelete": false},
	}
}

func TestPersonasAreTheIdentitiesTheAccountOwnFirst(t *testing.T) {
	s, f, ctx := loggedIn(t)
	identityWorld(f)
	got, err := s.Personas(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("Personas = %v, %v", got, err)
	}
	own, team := got[0], got[1]
	if own.ID != "i1" || !own.Default || team.Default {
		t.Errorf("the account's own identity is first and the default: %+v", got)
	}
	if team.FromName != "Team" || team.FromAddress != "team@example.org" || team.ReplyToAddress != "desk@example.org" || team.ReplyToName != "Desk" {
		t.Errorf("identity read: %+v", team)
	}
	if len(team.Bcc) != 1 || team.Bcc[0] != "archive@example.org" {
		t.Errorf("bcc = %v", team.Bcc)
	}
	if team.SignatureID != "i2" || team.ReplySignatureID != "i2" || own.SignatureID != "" {
		t.Errorf("a signature is the identity's, and only when there is one: %q %q / %q", team.SignatureID, team.ReplySignatureID, own.SignatureID)
	}
	if !s.IdentityBased() || !mail.IsIdentityBased(s) {
		t.Error("the core's personas are identities")
	}
}

func TestSendersAndAddressesAreTheIdentities(t *testing.T) {
	s, f, ctx := loggedIn(t)
	identityWorld(f)
	senders, err := s.Senders(ctx)
	if err != nil || len(senders) != 2 || senders[0].Email != "a@example.org" || senders[1].Email != "team@example.org" || senders[1].Persona == nil || senders[1].Delegate {
		t.Fatalf("Senders = %+v, %v", senders, err)
	}
	a, err := s.SendAddresses(ctx)
	if err != nil || a.Any || len(a.Addresses) != 2 || a.Addresses[0] != "a@example.org" || !a.Allows("TEAM@example.org") || a.Allows("other@example.org") {
		t.Errorf("SendAddresses = %+v, %v", a, err)
	}
}

func TestSignaturesAreThoseOfTheIdentities(t *testing.T) {
	s, f, ctx := loggedIn(t)
	identityWorld(f)
	sigs, err := s.Signatures(ctx)
	if err != nil || len(sigs) != 2 {
		t.Fatalf("Signatures = %v, %v", sigs, err)
	}
	var team mail.Signature
	for _, g := range sigs {
		if g.ID == "i2" {
			team = g
		}
	}
	if team.HTML != "<p>Team</p>" || team.Text != "Team" || !strings.Contains(team.Name, "team@example.org") {
		t.Errorf("signature = %+v", team)
	}
}

func TestSavePersonaCreatesAnIdentityWithItsAddress(t *testing.T) {
	s, f, ctx := loggedIn(t)
	identityWorld(f)
	err := s.SavePersona(ctx, mail.Persona{FromName: "Sales", FromAddress: "sales@example.org", ReplyToAddress: "boss@example.org", ReplyToName: "Boss"})
	if err != nil {
		t.Fatal(err)
	}
	row := f.Identities[len(f.Identities)-1]
	if row["email"] != "sales@example.org" || row["name"] != "Sales" {
		t.Errorf("created = %v", row)
	}
	c := f.IdentitySets[0]["create"].(map[string]any)["n"].(map[string]any)
	if _, has := c["htmlSignature"]; has {
		t.Errorf("a creation does not write a signature: %v", c)
	}
}

func TestSavePersonaAnAddressTheCoreForbidsIsSaid(t *testing.T) {
	s, f, ctx := loggedIn(t)
	identityWorld(f)
	f.ForbidFrom = []string{"boss@other.org"}
	n := len(f.Identities)
	err := s.SavePersona(ctx, mail.Persona{FromAddress: "boss@other.org"})
	if !errors.Is(err, errForbiddenFrom) || len(f.Identities) != n {
		t.Errorf("forbiddenFrom: %v", err)
	}
	if err := s.SavePersona(ctx, mail.Persona{FromName: strings.Repeat("é", 129), FromAddress: "x@example.org"}); !errors.Is(err, errIdentityName) {
		t.Errorf("a name over 256 octets: %v", err)
	}
	var said *mail.Said
	if !errors.As(errIdentityName, &said) {
		t.Error("what the core refuses is said in the front's words")
	}
}

func TestSavePersonaUpdatesOnlyWhatChanged(t *testing.T) {
	s, f, ctx := loggedIn(t)
	identityWorld(f)
	team := mail.Persona{ID: "i2", FromName: "Team", FromAddress: "team@example.org", ReplyToName: "Desk", ReplyToAddress: "desk@example.org"}
	if err := s.SavePersona(ctx, team); err != nil || len(f.IdentitySets) != 0 {
		t.Fatalf("nothing changed: err %v, calls %d", err, len(f.IdentitySets))
	}
	team.FromName = "The team"
	if err := s.SavePersona(ctx, team); err != nil {
		t.Fatal(err)
	}
	u := f.IdentitySets[0]["update"].(map[string]any)["i2"].(map[string]any)
	if len(u) != 1 || u["name"] != "The team" {
		t.Errorf("update = %v: only the name", u)
	}
	if f.Identities[0]["htmlSignature"] != "<p>Team</p>" || f.Identities[0]["bcc"] == nil {
		t.Errorf("the signature and the copy stay: %v", f.Identities[0])
	}
	team.ReplyToAddress, team.ReplyToName = "", ""
	if err := s.SavePersona(ctx, team); err != nil {
		t.Fatal(err)
	}
	if got := f.Identities[0]["replyTo"]; got != nil {
		t.Errorf("an emptied reply address leaves none: %v", got)
	}
	team.FromAddress = "other@example.org"
	if err := s.SavePersona(ctx, team); !errors.Is(err, errIdentityAddressFixed) {
		t.Errorf("the address does not change: %v", err)
	}
	if err := s.SavePersona(ctx, mail.Persona{ID: "gone", FromAddress: "x@example.org"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("an identity that is gone: %v", err)
	}
}

func TestDeletePersonaKeepsTheAccountsOwn(t *testing.T) {
	s, f, ctx := loggedIn(t)
	identityWorld(f)
	if err := s.DeletePersona(ctx, "i1"); !errors.Is(err, errIdentityMain) || len(f.Identities) != 2 {
		t.Errorf("the main identity stays: %v", err)
	}
	if err := s.DeletePersona(ctx, "i2"); err != nil || len(f.Identities) != 1 {
		t.Errorf("another goes: %v", err)
	}
}

func TestSaveSignatureWritesBothFormsAndNotTheName(t *testing.T) {
	s, f, ctx := loggedIn(t)
	identityWorld(f)
	if err := s.SaveSignature(ctx, mail.Signature{ID: "i2", Name: "ignored", HTML: "<p>New</p>", Text: "New"}); err != nil {
		t.Fatal(err)
	}
	u := f.IdentitySets[0]["update"].(map[string]any)["i2"].(map[string]any)
	if u["htmlSignature"] != "<p>New</p>" || u["textSignature"] != "New" || len(u) != 2 {
		t.Errorf("update = %v", u)
	}
	if f.Identities[0]["name"] != "Team" {
		t.Errorf("the name of the identity is not the signature's: %v", f.Identities[0]["name"])
	}
	if err := s.SaveSignature(ctx, mail.Signature{HTML: "<p>x</p>"}); !errors.Is(err, mail.ErrNotOffered) {
		t.Errorf("a signature of no identity is not offered: %v", err)
	}
	if err := s.SaveSignature(ctx, mail.Signature{ID: "gone", HTML: "x"}); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("a signature of an identity that is gone: %v", err)
	}
	if err := s.SaveSignature(ctx, mail.Signature{ID: "i2", HTML: strings.Repeat("x", 65537), Text: "x"}); !errors.Is(err, errIdentitySignature) {
		t.Errorf("a signature over the bound: %v", err)
	}
	if err := s.DeleteSignature(ctx, "i2"); err != nil || f.Identities[0]["htmlSignature"] != "" || f.Identities[0]["textSignature"] != "" {
		t.Errorf("deleting empties both forms: %v %v", err, f.Identities[0])
	}
	if f.Identities[0]["email"] != "team@example.org" {
		t.Error("deleting a signature keeps the identity")
	}
}

// The login may be an alias: the account's own identity is the one the core says cannot be deleted, not the one at the login's address.
func TestTheMainIdentityIsTheOneTheCoreKeeps(t *testing.T) {
	s, f, ctx := loggedIn(t)
	gestesWorld(f)
	f.Identities = []map[string]any{
		{"id": "i1", "name": "Alias", "email": "a@example.org", "mayDelete": true},
		{"id": "i0", "name": "Alice", "email": "main@example.org", "mayDelete": false},
	}
	got, err := s.Personas(ctx)
	if err != nil || len(got) != 2 || got[0].ID != "i0" || !got[0].Default || got[1].Default {
		t.Fatalf("Personas = %+v, %v", got, err)
	}
	a, _ := s.SendAddresses(ctx)
	if len(a.Addresses) != 2 || a.Addresses[0] != "main@example.org" || !a.Allows("a@example.org") {
		t.Errorf("SendAddresses = %+v: the main address first, the alias still allowed", a)
	}
	if err := s.DeletePersona(ctx, "i1"); err != nil || len(f.Identities) != 1 {
		t.Errorf("the alias's identity goes: %v", err)
	}
	if err := s.DeletePersona(ctx, "i0"); !errors.Is(err, errIdentityMain) {
		t.Errorf("the main one stays: %v", err)
	}
}

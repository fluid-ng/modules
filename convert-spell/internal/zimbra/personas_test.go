// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"slices"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func identities() map[string]any {
	return map[string]any{"name": "moi@exemple.test", "identities": map[string]any{"identity": []any{
		map[string]any{"name": "Zoe", "id": "z", "_attrs": map[string]any{"zimbraPrefFromAddress": "zoe@exemple.test"}},
		map[string]any{"name": "alpha", "id": "a", "_attrs": map[string]any{"zimbraPrefFromAddress": "alpha@exemple.test", "zimbraPrefFromDisplay": "Alpha",
			"zimbraPrefReplyToEnabled": "TRUE", "zimbraPrefReplyToAddress": "r@exemple.test", "zimbraPrefReplyToDisplay": "R",
			"zimbraPrefDefaultSignatureId": "s1", "zimbraPrefForwardReplySignatureId": "s2",
			"zimbraPrefWhenSentToEnabled": "TRUE", "zimbraPrefWhenSentToAddresses": []any{"a@exemple.test", "b@exemple.test"},
			"zimbraPrefWhenInFoldersEnabled": "TRUE", "zimbraPrefWhenInFolderIds": []any{"30", "31"}}},
		map[string]any{"name": "DEFAULT", "id": "compte", "_attrs": map[string]any{"zimbraPrefReplyToEnabled": "FALSE", "zimbraPrefReplyToAddress": "ignoree@exemple.test",
			"zimbraPrefWhenSentToEnabled": "FALSE", "zimbraPrefWhenSentToAddresses": "seule@exemple.test",
			"zimbraPrefWhenInFoldersEnabled": "FALSE", "zimbraPrefWhenInFolderIds": "30"}},
	}}}
}

func TestPersonas(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(identities())})
	l, err := s.Personas(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 || l[0].ID != "compte" || l[1].Name != "alpha" || l[2].Name != "Zoe" {
		t.Fatalf("the account's own first, then by name: %+v", l)
	}
	own, a := l[0], l[1]
	if !own.Default || own.FromAddress != "moi@exemple.test" || own.ReplyToAddress != "" || own.AnswersTo("seule@exemple.test") {
		t.Errorf("%+v", own)
	}
	if a.FromName != "Alpha" || a.ReplyToAddress != "r@exemple.test" || a.ReplyToName != "R" || a.SignatureID != "s1" || a.ReplySignatureID != "s2" {
		t.Errorf("%+v", a)
	}
	if !a.AnswersTo("B@exemple.test") || a.AnswersTo("c@exemple.test") {
		t.Errorf("rule: %+v", a)
	}
	if !a.RulesFolder("31") || a.RulesFolder("2") || own.RulesFolder("30") {
		t.Errorf("folder rule: %+v, %+v", a, own)
	}
}

func TestSavePersona(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateIdentity": fixed(map[string]any{}), "ModifyIdentity": fixed(map[string]any{}), "DeleteIdentity": fixed(map[string]any{})})
	p := mail.Persona{Name: "Support", FromName: "Moi", FromAddress: "support@exemple.test", AutoReply: true, AutoAddresses: []string{"support@exemple.test"},
		FolderRule: true, FolderIDs: []string{"30"}}
	if err := s.SavePersona(ctxSession, p); err != nil {
		t.Fatal(err)
	}
	created := f.last("CreateIdentity").Body["identity"].(map[string]any)
	attrs := created["_attrs"].(map[string]any)
	if created["name"] != "Support" || attrs["zimbraPrefFromAddress"] != "support@exemple.test" || attrs["zimbraPrefWhenSentToEnabled"] != "TRUE" {
		t.Errorf("%+v", created)
	}
	if l, ok := attrs["zimbraPrefWhenSentToAddresses"].([]any); !ok || len(l) != 1 {
		t.Errorf("%+v", attrs["zimbraPrefWhenSentToAddresses"])
	}
	if l, ok := attrs["zimbraPrefWhenInFolderIds"].([]any); !ok || len(l) != 1 || attrs["zimbraPrefWhenInFoldersEnabled"] != "TRUE" {
		t.Errorf("%+v", attrs)
	}
	if attrs["zimbraPrefReplyToEnabled"] != "FALSE" {
		t.Errorf("reply-to: %+v", attrs)
	}
	p.ID, p.AutoAddresses, p.AutoReply, p.FolderIDs, p.FolderRule = "z", nil, false, nil, false
	s.SavePersona(ctxSession, p)
	modified := f.last("ModifyIdentity").Body["identity"].(map[string]any)
	attrs = modified["_attrs"].(map[string]any)
	if modified["id"] != "z" || attrs["zimbraPrefIdentityName"] != "Support" || attrs["zimbraPrefWhenSentToAddresses"] != "" ||
		attrs["zimbraPrefWhenInFolderIds"] != "" || attrs["zimbraPrefWhenInFoldersEnabled"] != "FALSE" {
		t.Errorf("%+v", modified)
	}
	p.ID, p.Default = "compte", true
	s.SavePersona(ctxSession, p)
	attrs = f.last("ModifyIdentity").Body["identity"].(map[string]any)["_attrs"].(map[string]any)
	if _, renamed := attrs["zimbraPrefIdentityName"]; renamed {
		t.Error("the account's own identity keeps its name")
	}
	s.DeletePersona(ctxSession, "z")
	if f.last("DeleteIdentity").Body["identity"].(map[string]any)["id"] != "z" {
		t.Error("delete by id")
	}
}

func TestNamesTaken(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"CreateIdentity":  fixed(newFault("account.IDENTITY_EXISTS")),
		"CreateSignature": fixed(newFault("account.SIGNATURE_EXISTS")),
	})
	if err := s.SavePersona(ctxSession, mail.Persona{Name: "x"}); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("%v", err)
	}
	if err := s.SaveSignature(ctxSession, mail.Signature{Name: "x"}); !errors.Is(err, mail.ErrExistsAlready) {
		t.Errorf("%v", err)
	}
}

func TestSignatures(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetInfo": fixed(map[string]any{"signatures": map[string]any{"signature": []any{
			map[string]any{"id": "2", "name": "zèbre", "content": []any{map[string]any{"type": "text/plain", "_content": "a & b\nc"}}},
			map[string]any{"id": "1", "name": "Alpha", "content": []any{map[string]any{"type": "text/plain", "_content": "t"}, map[string]any{"type": "text/html", "_content": "<b>h</b>"}}},
			map[string]any{"id": "3", "name": "vide"},
		}}}),
		"CreateSignature": fixed(map[string]any{}), "ModifySignature": fixed(map[string]any{}),
	})
	l, err := s.Signatures(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 || l[0].HTML != "<b>h</b>" || l[2].ID != "2" || l[2].HTML != "<p>a &amp; b<br>c</p>" || l[1].HTML != "" {
		t.Fatalf("%+v", l)
	}
	s.SaveSignature(ctxSession, mail.Signature{Name: "n", HTML: "<p>Moi</p>"})
	body := f.last("CreateSignature").Body["signature"].(map[string]any)
	if c := body["content"].([]any); len(c) != 2 || c[0].(map[string]any)["_content"] != "Moi" {
		t.Errorf("both forms: %+v", body)
	}
	s.SaveSignature(ctxSession, mail.Signature{ID: "1", Name: "n"})
	if f.last("ModifySignature").Body["signature"].(map[string]any)["id"] != "1" {
		t.Error("update by id")
	}
}

func TestSendAddresses(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"name": "moi@exemple.test", "attrs": map[string]any{"_attrs": map[string]any{
		"zimbraMailAlias": []any{"alias@exemple.test", "MOI@exemple.test"}, "zimbraAllowFromAddress": "autre@exemple.test"}}})})
	a, err := s.SendAddresses(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.Addresses, []string{"moi@exemple.test", "alias@exemple.test", "autre@exemple.test"}) || a.Any {
		t.Errorf("%+v", a)
	}
	if !a.Allows("ALIAS@exemple.test") || a.Allows("non@exemple.test") {
		t.Errorf("%+v", a)
	}
}

func TestMessageCarriesThePersona(t *testing.T) {
	m := messageZ(&mail.Compose{From: &mail.Sender{Name: "S", Email: "s@exemple.test",
		Persona: &mail.Persona{ID: "p", ReplyToName: "R", ReplyToAddress: "r@exemple.test"}}})
	if m["idnt"] != "p" {
		t.Errorf("%+v", m)
	}
	found := false
	for _, e := range m["e"].([]map[string]any) {
		found = found || (e["t"] == "r" && e["a"] == "r@exemple.test" && e["p"] == "R")
	}
	if !found {
		t.Errorf("%+v", m["e"])
	}
	if m := messageZ(&mail.Compose{}); m["idnt"] != nil {
		t.Errorf("%+v", m)
	}
}

// A signature's card: its cid, given alone or in an array; written with the signature, and on a
// change an empty cid takes it off; a new signature without one sends none.
func TestSignatureCard(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetInfo": fixed(map[string]any{"signatures": map[string]any{"signature": []any{
			map[string]any{"id": "1", "name": "A", "cid": []any{map[string]any{"_content": "280"}}},
			map[string]any{"id": "2", "name": "B", "cid": map[string]any{"_content": " 281 "}},
			map[string]any{"id": "3", "name": "C"},
		}}}),
		"CreateSignature": fixed(map[string]any{}), "ModifySignature": fixed(map[string]any{}),
	})
	l, err := s.Signatures(ctxSession)
	if err != nil || len(l) != 3 || l[0].ContactID != "280" || l[1].ContactID != "281" || l[2].ContactID != "" {
		t.Fatalf("%+v %v", l, err)
	}
	cid := func(request string) any { return f.last(request).Body["signature"].(map[string]any)["cid"] }
	s.SaveSignature(ctxSession, mail.Signature{Name: "n", ContactID: "280"})
	if c, ok := cid("CreateSignature").(map[string]any); !ok || c["_content"] != "280" {
		t.Errorf("création avec carte : %v", cid("CreateSignature"))
	}
	s.SaveSignature(ctxSession, mail.Signature{Name: "m"})
	if cid("CreateSignature") != nil {
		t.Errorf("création sans carte : %v", cid("CreateSignature"))
	}
	s.SaveSignature(ctxSession, mail.Signature{ID: "1", Name: "A"})
	if c, ok := cid("ModifySignature").(map[string]any); !ok || c["_content"] != "" {
		t.Errorf("carte retirée : %v", cid("ModifySignature"))
	}
}

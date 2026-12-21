// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestSend(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SendMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "900"}}})})
	err := s.Send(ctxSession, &mail.Compose{ID: "850", Token: "abc", To: []mail.Address{{Name: "Marc", Email: "marc@exemple.fr"}},
		Cc: []mail.Address{{Email: "rh@exemple.fr"}}, Bcc: []mail.Address{{Email: "archive@exemple.fr"}}, Subject: "Re: Contrat", HTML: "<p>Oui</p>", Text: "Oui",
		Origin: "712", ReplyType: "r", InReplyTo: "<id@exemple.fr>", Attachments: []string{"a1", "a2"}, Reuses: []mail.Reuse{{Msg: "712", Part: "2"}}})
	if err != nil {
		t.Fatal(err)
	}
	r := f.last("SendMsg").Body
	if r["suid"] != "abc" {
		t.Errorf("suid : %v", r["suid"])
	}
	m := r["m"].(map[string]any)
	if m["did"] != "850" || m["origid"] != "712" || m["rt"] != "r" {
		t.Errorf("rattachement : %v", m)
	}
	if m["su"].(map[string]any)["_content"] != "Re: Contrat" || m["irt"].(map[string]any)["_content"] != "<id@exemple.fr>" {
		t.Errorf("objet ou In-Reply-To : %v", m)
	}
	b, _ := json.Marshal(m["e"])
	if !strings.Contains(string(b), `{"a":"marc@exemple.fr","p":"Marc","t":"t"}`) || !strings.Contains(string(b), `{"a":"rh@exemple.fr","t":"c"}`) ||
		!strings.Contains(string(b), `{"a":"archive@exemple.fr","t":"b"}`) {
		t.Errorf("destinataires : %s", b)
	}
	mp := m["mp"].([]any)[0].(map[string]any)
	parts := mp["mp"].([]any)
	if mp["ct"] != "multipart/alternative" || parts[0].(map[string]any)["ct"] != "text/plain" || parts[1].(map[string]any)["ct"] != "text/html" {
		t.Errorf("corps : %v", mp)
	}
	attached := m["attach"].(map[string]any)
	if attached["aid"] != "a1,a2" {
		t.Errorf("pièces : %v", attached)
	}
	if p := attached["mp"].([]any)[0].(map[string]any); p["mid"] != "712" || p["part"] != "2" {
		t.Errorf("reprise : %v", p)
	}
}

// A new message with nothing to attach must not send empty fields.
func TestSendSimple(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SendMsg": fixed(map[string]any{})})
	if err := s.Send(ctxSession, &mail.Compose{To: []mail.Address{{Email: "x@exemple.fr"}}, Subject: "x"}); err != nil {
		t.Fatal(err)
	}
	m := f.last("SendMsg").Body["m"].(map[string]any)
	for _, field := range []string{"did", "origid", "rt", "irt", "attach"} {
		if _, present := m[field]; present {
			t.Errorf("champ inutile : %s", field)
		}
	}
}

func TestSave(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SaveDraft": fixed(map[string]any{"m": []any{map[string]any{"id": "851"}}})})
	id, err := s.Save(ctxSession, &mail.Compose{Subject: "x"})
	if err != nil || id != "851" {
		t.Fatalf("%q %v", id, err)
	}
	if _, present := f.last("SaveDraft").Body["m"].(map[string]any)["id"]; present {
		t.Error("un nouveau brouillon n'a pas d'identifiant")
	}
	when := time.UnixMilli(1893456000000)
	if _, err = s.Save(ctxSession, &mail.Compose{ID: "851", Subject: "x", Send: when}); err != nil {
		t.Fatal(err)
	}
	m := f.last("SaveDraft").Body["m"].(map[string]any)
	if m["id"] != "851" || m["autoSendTime"] != float64(1893456000000) {
		t.Errorf("%v", m)
	}
}

func TestAbandon(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"MsgAction": fixed(map[string]any{})})
	if err := s.Abandon(ctxSession, "851"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("MsgAction").Body["action"].(map[string]any); a["op"] != "trash" || a["id"] != "851" {
		t.Errorf("%v", a)
	}
}

func TestContacts(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"AutoComplete": fixed(map[string]any{"match": []any{
		map[string]any{"email": `"Claire Martin" <claire@exemple.fr>`, "type": "gal"},
		map[string]any{"email": "sans.nom@exemple.fr", "full": "Sans Nom"},
		map[string]any{"email": `"Équipe" <equipe@exemple.fr>`, "isGroup": true},
		map[string]any{"display": "Groupe local", "isGroup": true},
	}})})
	l, err := s.Contacts(ctxSession, "cl")
	if err != nil {
		t.Fatal(err)
	}
	if f.last("AutoComplete").Body["name"] != "cl" {
		t.Error("requête")
	}
	if len(l) != 3 || l[0] != (mail.Address{Name: "Claire Martin", Email: "claire@exemple.fr"}) ||
		l[1] != (mail.Address{Name: "Sans Nom", Email: "sans.nom@exemple.fr"}) || !l[2].Group {
		t.Errorf("%+v", l)
	}
}

func TestUpload(t *testing.T) {
	var received, disposition, token string
	response := `200,'null',[{"aid":"abc:def","ct":"text/plain","filename":"note.txt","s":7}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		received, disposition = string(b), r.Header.Get("Content-Disposition")
		if c, err := r.Cookie("ZM_AUTH_TOKEN"); err == nil {
			token = c.Value
		}
		_, _ = w.Write([]byte(response))
	}))
	defer srv.Close()
	s := New(NewClient(srv.URL))
	aid, err := s.Upload(ctxSession, "note d'été.txt", "text/plain", strings.NewReader("contenu"))
	if err != nil {
		t.Fatal(err)
	}
	if aid != "abc:def" || received != "contenu" || token != "jeton-de-test" || !strings.Contains(disposition, "attachment") {
		t.Errorf("aid %q, reçu %q, jeton %q, disposition %q", aid, received, token, disposition)
	}
	response = "413,'null'"
	if _, err = s.Upload(ctxSession, "x", "", strings.NewReader("x")); !errors.Is(err, mail.ErrTooLarge) {
		t.Errorf("trop gros : %v", err)
	}
	response = "401,'null'"
	if _, err = s.Upload(ctxSession, "x", "", strings.NewReader("x")); !errors.Is(err, mail.ErrSession) {
		t.Errorf("session : %v", err)
	}
	response = "500,'null'"
	if _, err = s.Upload(ctxSession, "x", "", strings.NewReader("x")); err == nil {
		t.Error("une autre réponse doit rester une erreur")
	}
}

func TestIdentity(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"name": "moi@exemple.fr",
		"identities": map[string]any{"identity": []any{map[string]any{"_attrs": map[string]any{"zimbraPrefFromDisplay": "Moi Même", "zimbraPrefDefaultSignatureId": "s2"}}}},
		"signatures": map[string]any{"signature": []any{
			map[string]any{"id": "s1", "content": []any{map[string]any{"type": "text/plain", "_content": "Autre"}}},
			map[string]any{"id": "s2", "content": []any{map[string]any{"type": "text/plain", "_content": "Moi & co\nTours"}}},
		}},
	})})
	i, err := s.Identity(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if i.Name != "Moi Même" || i.Email != "moi@exemple.fr" || i.Signature != "<p>Moi &amp; co<br>Tours</p>" {
		t.Errorf("%+v", i)
	}
	if f.last("GetInfo").Body["sections"] != "idents,sigs" {
		t.Errorf("sections : %v", f.last("GetInfo").Body)
	}
}

// GetMsg must give what is needed to reply: Reply-To first, Message-ID, structured lists.
func TestMessageForReply(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "801", "l": "2", "su": "Contrat", "mid": "<id@x>",
		"e": []any{
			map[string]any{"a": "from@x.fr", "p": "De", "t": "f"},
			map[string]any{"a": "reply@x.fr", "t": "r"},
			map[string]any{"a": "a@x.fr", "t": "t"},
			map[string]any{"a": "c@x.fr", "t": "c"},
			map[string]any{"a": "b@x.fr", "t": "b"},
		}}}})})
	m, err := s.Message(ctxSession, "801")
	if err != nil {
		t.Fatal(err)
	}
	if m.ReplyTo.Email != "reply@x.fr" || m.MessageID != "<id@x>" || m.Subject != "Contrat" || len(m.ListTo) != 1 || len(m.ListCc) != 1 ||
		len(m.ListBcc) != 1 || m.ListBcc[0].Email != "b@x.fr" {
		t.Errorf("%+v", m)
	}
}

// ModifyFilterRules replaces the whole list: an additional rule must never erase the others.
func TestCreateRuleKeepsOthers(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetFilterRules": fixed(map[string]any{"filterRules": []any{map[string]any{"filterRule": []any{
			map[string]any{"name": "Existante", "active": true, "filterActions": []any{map[string]any{"actionKeep": []any{map[string]any{"index": 0}}}}},
		}}}}),
		"ModifyFilterRules": fixed(map[string]any{}),
	})
	if err := s.CreateRule(ctxSession, "Étiqueter", "compta@exemple.fr", "Finance"); err != nil {
		t.Fatal(err)
	}
	rules := f.last("ModifyFilterRules").Body["filterRules"].([]any)[0].(map[string]any)["filterRule"].([]any)
	if len(rules) != 2 {
		t.Fatalf("%d règles, attendu 2 : %v", len(rules), rules)
	}
	if rules[0].(map[string]any)["name"] != "Existante" {
		t.Errorf("la règle existante doit rester en tête : %v", rules[0])
	}
	b, _ := json.Marshal(rules[1])
	for _, expected := range []string{`"header":"from"`, `"value":"compta@exemple.fr"`, `"tagName":"Finance"`, `"condition":"anyof"`} {
		if !strings.Contains(string(b), expected) {
			t.Errorf("absent %s : %s", expected, b)
		}
	}
}

func TestDatesOfSearch(t *testing.T) {
	got := translate("facture avant:12/11/2026 de:compta")
	if !strings.HasPrefix(got, "facture* before:") || !strings.HasSuffix(got, " from:compta") || strings.Contains(got, "/") {
		t.Errorf("%q", got)
	}
	if got := translate("après:nimporte"); got != "after:nimporte" {
		t.Errorf("une date inconnue passe telle quelle : %q", got)
	}
}

// The search is as usable in English: Zimbra's words, with the dates and sizes read as in French.
func TestSearchInEnglish(t *testing.T) {
	got := translate("invoice after:2026-11-12 size:>2MB is:unread has:attachment")
	if !strings.HasPrefix(got, "invoice* after:") || strings.Contains(got, "-") || !strings.Contains(got, " larger:2097152 is:unread has:attachment") {
		t.Errorf("%q", got)
	}
	if got := translate("before:yesterday"); strings.Contains(got, "yesterday") {
		t.Errorf("a date in English is read: %q", got)
	}
}

func TestDeleteRuleKeepsOthers(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetFilterRules": fixed(map[string]any{"filterRules": []any{map[string]any{"filterRule": []any{
			map[string]any{"name": "A", "active": true}, map[string]any{"name": "B", "active": false},
		}}}}),
		"ModifyFilterRules": fixed(map[string]any{}),
	})
	if l, err := s.Rules(ctxSession, mail.Incoming); err != nil || len(l) != 2 || l[1].Name != "B" {
		t.Fatalf("%v %v", l, err)
	}
	if err := s.DeleteRule(ctxSession, mail.Incoming, "A"); err != nil {
		t.Fatal(err)
	}
	rules := f.last("ModifyFilterRules").Body["filterRules"].([]any)[0].(map[string]any)["filterRule"].([]any)
	if len(rules) != 1 || rules[0].(map[string]any)["name"] != "B" {
		t.Errorf("%v", rules)
	}
}

func TestFolderAndRead(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateFolder": fixed(map[string]any{}), "FolderAction": fixed(map[string]any{})})
	if err := s.CreateFolder(ctxSession, "Clients", "", ""); err != nil {
		t.Fatal(err)
	}
	if c := f.last("CreateFolder").Body["folder"].(map[string]any); c["name"] != "Clients" || c["l"] != "1" {
		t.Errorf("%v", c)
	}
	if err := s.MarkRead(ctxSession, "2"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("FolderAction").Body["action"].(map[string]any); a["op"] != "read" || a["id"] != "2" {
		t.Errorf("%v", a)
	}
}

func TestActionsFolder(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"FolderAction": fixed(map[string]any{})})
	if err := s.RenameFolder(ctxSession, "300", "Clients"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("FolderAction").Body["action"].(map[string]any); a["op"] != "rename" || a["id"] != "300" || a["name"] != "Clients" {
		t.Errorf("renommer : %v", a)
	}
	for op, expected := range map[mail.OpFolder]map[string]any{
		mail.FolderTrash:    {"op": "trash"},
		mail.FolderRestore:  {"op": "move", "l": "1"},
		mail.RestoreToFiles: {"op": "move", "l": "16"},
		mail.FolderDestroy:  {"op": "delete"},
		mail.FolderEmpty:    {"op": "empty", "recursive": false},
	} {
		if err := s.ActFolder(ctxSession, "300", op); err != nil {
			t.Fatal(err)
		}
		a := f.last("FolderAction").Body["action"].(map[string]any)
		for k, v := range expected {
			if a[k] != v {
				t.Errorf("%s : %s = %v, attendu %v", op, k, a[k], v)
			}
		}
	}
	// The trash leaves with its folders; another folder keeps its subfolders, as Classic empties it.
	for id, recursive := range map[string]bool{"3": true, "4": false, "257": false} {
		if err := s.ActFolder(ctxSession, id, mail.FolderEmpty); err != nil {
			t.Fatal(err)
		}
		if a := f.last("FolderAction").Body["action"].(map[string]any); a["recursive"] != recursive {
			t.Errorf("vider %s : recursive = %v", id, a["recursive"])
		}
	}
}

// A label is marked read by TagAction, a folder by FolderAction; a label's identifier is a number.
func TestMarkReadLabel(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"TagAction": fixed(map[string]any{}), "FolderAction": fixed(map[string]any{})})
	if err := s.MarkRead(ctxSession, "t-64"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("TagAction").Body["action"].(map[string]any); a["id"] != "64" || a["op"] != "read" {
		t.Errorf("étiquette : %v", a)
	}
	if err := s.MarkRead(ctxSession, "257"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("FolderAction").Body["action"].(map[string]any); a["id"] != "257" || a["op"] != "read" {
		t.Errorf("dossier : %v", a)
	}
	f.mu.Lock()
	asked := len(f.queries)
	f.mu.Unlock()
	for _, id := range []string{"t-", "t-Planning", "t-64,65", "t-1 OR 2"} {
		if err := s.MarkRead(ctxSession, id); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q : %v", id, err)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) != asked {
		t.Error("rien n'est demandé pour une étiquette illisible")
	}
}

// A mail gives its conversation, negative for a mail alone, for « Afficher la conversation ».
func TestMessageConversation(t *testing.T) {
	for cid, want := range map[string]string{"-31": "-31", "257": "257", "": ""} {
		m := map[string]any{"id": "31", "l": "2", "su": "Objet", "d": 1793869200000}
		if cid != "" {
			m["cid"] = cid
		}
		s, _ := mount(t, map[string]func(map[string]any) any{"GetMsg": fixed(map[string]any{"m": []any{m}})})
		got, err := s.Message(ctxSession, "31")
		if err != nil || got.ConvID != want {
			t.Errorf("%q : %+v %v", cid, got, err)
		}
	}
}

// A folder moves under another, or to the root (1); the places the server refuses come back as
// ErrRefused, a taken name as ErrExistsAlready.
func TestMoveFolder(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"FolderAction": fixed(map[string]any{})})
	for parent, l := range map[string]string{"301": "301", "": "1"} {
		if err := s.MoveFolder(ctxSession, "300", parent); err != nil {
			t.Fatal(err)
		}
		if a := f.last("FolderAction").Body["action"].(map[string]any); a["op"] != "move" || a["id"] != "300" || a["l"] != l {
			t.Errorf("vers %q : %v", parent, a)
		}
	}
	for code, expected := range map[string]error{"mail.CANNOT_CONTAIN": mail.ErrRefused, "mail.IMMUTABLE_OBJECT": mail.ErrRefused,
		"service.PERM_DENIED": mail.ErrRefused, "mail.ALREADY_EXISTS": mail.ErrExistsAlready} {
		f.responses["FolderAction"] = fixed(newFault(code))
		if err := s.MoveFolder(ctxSession, "300", "301"); !errors.Is(err, expected) {
			t.Errorf("%s : %v", code, err)
		}
	}
	f.responses["FolderAction"] = fixed(newFault("service.FAILURE"))
	if err := s.MoveFolder(ctxSession, "300", "301"); err == nil || errors.Is(err, mail.ErrRefused) {
		t.Errorf("une autre panne reste une panne : %v", err)
	}
}

func TestErrorFolder(t *testing.T) {
	for code, expected := range map[string]error{"mail.ALREADY_EXISTS": mail.ErrExistsAlready, "mail.INVALID_NAME": mail.ErrNameRefused} {
		if err := errorFolder(fmt.Errorf("appel : %w", &Fault{Code: code})); !errors.Is(err, expected) {
			t.Errorf("%s : %v", code, err)
		}
	}
	other := &Fault{Code: "service.FAILURE"}
	if err := errorFolder(other); !errors.Is(err, other) {
		t.Errorf("une autre panne reste telle quelle : %v", err)
	}
}

func TestTags(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateTag": fixed(map[string]any{}), "TagAction": fixed(map[string]any{})})
	if err := s.CreateTag(ctxSession, "Urgent"); err != nil {
		t.Fatal(err)
	}
	if c := f.last("CreateTag").Body["tag"].(map[string]any); c["name"] != "Urgent" || c["color"] == nil {
		t.Errorf("créer : %v", c)
	}
	if err := s.RenameTag(ctxSession, "t-64", "Priorité"); err != nil {
		t.Fatal(err)
	}
	// Renaming touches neither the color nor a free one: TagAction carries the name alone.
	if a := f.last("TagAction").Body["action"].(map[string]any); a["op"] != "rename" || a["id"] != "64" || a["name"] != "Priorité" || len(a) != 3 {
		t.Errorf("renommer : %v", a)
	}
	if err := s.DeleteTag(ctxSession, "t-64"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("TagAction").Body["action"].(map[string]any); a["op"] != "delete" || a["id"] != "64" {
		t.Errorf("supprimer : %v", a)
	}
}

func TestTagsOf(t *testing.T) {
	got := tagsOf("Planning,Inconnue", map[string]mail.Tag{"Planning": {Name: "Planning", Color: "bleu", RGB: "#3366ff"}})
	// A label the account does not list takes Classic's default, orange.
	if len(got) != 2 || got[0] != (mail.Tag{Name: "Planning", Color: "bleu", RGB: "#3366ff"}) || got[1] != (mail.Tag{Name: "Inconnue", Color: "orange"}) {
		t.Errorf("%+v", got)
	}
	if got := tagsOf("", nil); len(got) != 0 {
		t.Errorf("aucune étiquette : %+v", got)
	}
}

func TestShare(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"FolderAction": fixed(accessGranted), "SendShareNotification": fixed(map[string]any{})})
	if err := s.Share(ctxSession, "2", "rh@exemple.test", mail.ReadRight); err != nil {
		t.Fatal(err)
	}
	a := f.last("FolderAction").Body["action"].(map[string]any)
	g := a["grant"].(map[string]any)
	if a["op"] != "grant" || a["id"] != "2" || g["gt"] != "usr" || g["d"] != "rh@exemple.test" || g["perm"] != "r" {
		t.Errorf("droit : %v", a)
	}
	// The message is NotifyShare's, unless the account asks for none.
	for _, q := range f.queries {
		if q.Name == "SendShareNotification" {
			t.Errorf("Share ne prévient pas : %v", q.Body)
		}
	}
	if err := s.RemoveAccess(ctxSession, "2", "zid-1"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("FolderAction").Body["action"].(map[string]any); a["op"] != "!grant" || a["zid"] != "zid-1" {
		t.Errorf("retrait : %v", a)
	}
}

var accessGranted = map[string]any{"action": map[string]any{"id": "2", "op": "grant", "zid": "0b7c4ba4-3f7e-4d0e-9a3f-1f2d3c4b5a69"}}

// An unknown address causes no error: Zimbra opens a guest access to the address itself. It must be
// taken back, and nobody notified.
func TestShareAddressUnknown(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"FolderAction": func(c map[string]any) any {
		if c["action"].(map[string]any)["op"] == "grant" {
			return map[string]any{"action": map[string]any{"id": "2", "op": "grant", "zid": "x@ailleurs.test"}}
		}
		return map[string]any{}
	}})
	if err := s.Share(ctxSession, "2", "x@ailleurs.test", "r"); !errors.Is(err, mail.ErrUnknown) {
		t.Fatalf("erreur : %v", err)
	}
	if a := f.last("FolderAction").Body["action"].(map[string]any); a["op"] != "!grant" || a["zid"] != "x@ailleurs.test" {
		t.Errorf("l'accès d'invité doit être repris : %v", a)
	}
	for _, n := range f.names() {
		if n == "SendShareNotification" {
			t.Error("personne ne doit être prévenu")
		}
	}
}

// The failure of the notification message does not cancel the access granted.
func TestShareWithoutNotice(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"FolderAction": fixed(accessGranted), "SendShareNotification": fixed(newFault("service.FAILURE"))})
	if err := s.Share(ctxSession, "2", "x@exemple.test", "r"); err != nil {
		t.Errorf("erreur : %v", err)
	}
}

func TestAccessFolder(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "2", "acl": map[string]any{
		"grant": []any{map[string]any{"gt": "usr", "d": "rh@exemple.test", "zid": "z1", "perm": "rwidx"}, map[string]any{"gt": "grp", "zid": "z2", "perm": "r"}}}}}})})
	l, err := s.Access(ctxSession, "2")
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0] != (mail.Access{Name: "rh@exemple.test", ID: "z1", Rights: "rwidx", Type: mail.GranteeUser}) || l[1].Name != "z2" {
		t.Errorf("%+v", l)
	}
	if c := f.last("GetFolder").Body; c["folder"].(map[string]any)["l"] != "2" {
		t.Errorf("requête : %v", c)
	}
}

func TestSharesReceived(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetShareInfo": fixed(map[string]any{"share": []any{
			map[string]any{"ownerId": "z1", "ownerEmail": "a@exemple.test", "ownerName": "Anne", "folderId": 2, "folderPath": "/Inbox", "view": "message", "rights": "r"},
			map[string]any{"ownerId": "z2", "ownerEmail": "b@exemple.test", "folderId": "10", "folderPath": "/Calendar", "view": "appointment", "rights": "rwidx"},
		}}),
		"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "link": []any{map[string]any{"id": "300", "zid": "z2", "rid": 10}}}}}),
	})
	l, err := s.SharesReceived(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || l[0].IDFolder != "2" || l[0].Mounted || !l[1].Mounted || l[1].IDFolder != "10" {
		t.Errorf("%+v", l)
	}
}

func TestMount(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateMountpoint": fixed(map[string]any{})})
	if err := s.Mount(ctxSession, mail.ShareReceived{IDOwner: "z1", IDFolder: "2", Path: "/Inbox", View: "message", NameOwner: "Anne"}); err != nil {
		t.Fatal(err)
	}
	l := f.last("CreateMountpoint").Body["link"].(map[string]any)
	if l["l"] != "1" || l["zid"] != "z1" || l["rid"] != "2" || l["name"] != "Inbox (Anne)" || l["view"] != "message" {
		t.Errorf("%v", l)
	}
}

func TestSenders(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetInfo": fixed(map[string]any{"name": "moi@exemple.test", "identities": map[string]any{"identity": []any{
			map[string]any{"_attrs": map[string]any{"zimbraPrefFromAddress": "moi@exemple.test", "zimbraPrefFromDisplay": "Moi"}},
			map[string]any{"_attrs": map[string]any{"zimbraPrefFromAddress": "alias@exemple.test", "zimbraPrefFromDisplay": "Alias"}},
		}}}),
		"DiscoverRights": fixed(map[string]any{"targets": []any{
			map[string]any{"right": "sendAs", "target": []any{map[string]any{"d": "RH", "email": []any{map[string]any{"addr": "rh@exemple.test"}}}}},
			map[string]any{"right": "sendOnBehalfOf", "target": []any{map[string]any{"name": "dir@exemple.test", "email": []any{map[string]any{"addr": "dir@exemple.test"}}}}},
		}}),
	})
	l, err := s.Senders(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 4 || l[0].Email != "moi@exemple.test" || l[2] != (mail.Sender{Name: "RH", Email: "rh@exemple.test"}) || !l[3].Delegate {
		t.Errorf("%+v", l)
	}
	if d := f.last("DiscoverRights").Body["right"].([]any); len(d) != 2 {
		t.Errorf("droits demandés : %v", d)
	}
}

// Without the right to read delegations, one still writes under one's own addresses.
func TestSendersWithoutDelegation(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetInfo":        fixed(map[string]any{"name": "moi@exemple.test"}),
		"DiscoverRights": fixed(newFault("service.FAILURE")),
	})
	if l, err := s.Senders(ctxSession); err != nil || len(l) != 1 {
		t.Errorf("%+v, %v", l, err)
	}
}

func TestSendOnBehalfOf(t *testing.T) {
	r := &mail.Compose{Me: "moi@exemple.test", From: &mail.Sender{Name: "RH", Email: "rh@exemple.test", Delegate: true}, To: []mail.Address{{Email: "a@exemple.test"}}}
	e := messageZ(r)["e"].([]map[string]any)
	if len(e) != 3 || e[0]["t"] != "f" || e[0]["a"] != "rh@exemple.test" || e[1]["t"] != "s" || e[1]["a"] != "moi@exemple.test" {
		t.Errorf("%v", e)
	}
	r.From.Delegate = false
	if e := messageZ(r)["e"].([]map[string]any); len(e) != 2 || e[0]["t"] != "f" {
		t.Errorf("en tant que : %v", e)
	}
}

func TestListContacts(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"Search": fixed(map[string]any{"cn": []any{
		map[string]any{"id": "280", "l": "7", "fileAsStr": "Martin, Claire", "_attrs": map[string]any{"firstName": "Claire", "lastName": "Martin", "email": "c@exemple.test", "email2": "c2@exemple.test", "company": "ACME", "workPhone": []any{"01", "02"}}},
		map[string]any{"id": "281", "l": "7", "fileAsStr": "Bureau", "_attrs": map[string]any{"type": "group", "nickname": "Bureau"}},
		map[string]any{"id": "282", "l": "7", "fileAsStr": "Sans Attribut", "_attrs": map[string]any{}},
	}})})
	l, err := s.ListContacts(ctxSession, "7", "cla", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 || l[0].Label() != "Claire Martin" || len(l[0].Emails) != 2 || l[0].Phone("workPhone") != "01" || len(l[0].Phones) != 2 || l[0].Company != "ACME" {
		t.Fatalf("%+v", l)
	}
	if !l[1].Group || l[1].Label() != "Bureau" || l[2].Label() != "Sans Attribut" {
		t.Errorf("%+v", l)
	}
	c := f.last("Search").Body
	if c["types"] != "contact" || c["query"] != `inid:7 contact:"cla"` || c["sortBy"] != "nameAsc" {
		t.Errorf("requête : %v", c)
	}
	for _, fake := range []string{"7 OR in:inbox", "gal2", `x:1"`} {
		if _, err := s.ListContacts(ctxSession, fake, "", 0, 10); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q : %v", fake, err)
		}
	}
}

func TestContactAndMembers(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetContacts": fixed(map[string]any{"cn": []any{map[string]any{"id": "281", "l": "7", "_attrs": map[string]any{"type": "group", "nickname": "Bureau", "email": "liste@exemple.test"},
		"m": []any{
			map[string]any{"type": "I", "value": `"Anne" <anne@exemple.test>`},
			map[string]any{"type": "C", "value": "280", "cn": []any{map[string]any{"id": "280", "_attrs": map[string]any{"firstName": "Claire", "lastName": "Martin", "email": "c@exemple.test"}}}},
		}}}})})
	c, err := s.Contact(ctxSession, "7", "281")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Emails) != 0 {
		t.Errorf("un groupe n'a pas les champs d'une personne : %v", c.Emails)
	}
	if len(c.Members) != 2 || c.Members[0].Name != "Anne" || c.Members[0].Email != "anne@exemple.test" || c.Members[1] != (mail.Member{Name: "Claire Martin", Email: "c@exemple.test", Type: "C", Value: "280"}) {
		t.Errorf("%+v", c.Members)
	}
	if r := f.last("GetContacts").Body; r["derefGroupMember"] != float64(1) {
		t.Errorf("%v", r)
	}
}

// A record read by its identifier says the folder it is in, not the address book asked for.
func TestContactKeepsItsFolder(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetContacts": fixed(map[string]any{"cn": []any{map[string]any{"id": "512", "l": "260", "_attrs": map[string]any{"firstName": "Lou"}}}})})
	if c, err := s.Contact(ctxSession, "7", "512"); err != nil || c.AddressBookID != "260" || c.FirstName != "Lou" {
		t.Errorf("%+v %v", c, err)
	}
}

func cardContact(attrs map[string]any, members ...any) func(map[string]any) any {
	return fixed(map[string]any{"cn": []any{map[string]any{"id": "300", "l": "7", "_attrs": attrs, "m": members}}})
}

func TestWriteContact(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateContact": fixed(map[string]any{"cn": []any{map[string]any{"id": "300"}}}), "ModifyContact": fixed(map[string]any{}),
		"GetContacts": cardContact(map[string]any{"firstName": "Inès", "lastName": "Garcia", "email": "i@exemple.test", "workPhone": []any{"01", "02"}})})
	id, err := s.CreateContact(ctxSession, mail.Contact{AddressBookID: "7", FirstName: "Inès", Emails: []string{"i@exemple.test"}})
	if err != nil || id != "300" {
		t.Fatal(id, err)
	}
	r := f.last("CreateContact").Body
	cn := r["cn"].(map[string]any)
	if cn["l"] != "7" || len(cn["a"].([]any)) != 2 {
		t.Errorf("création, attributs renseignés seulement : %v", cn)
	}
	if _, ok := r["verbose"]; ok {
		t.Error("verbose=0 renvoie l'id en nombre, que le décodage refuse alors que la fiche existe")
	}
	// Only what changes is sent: the phones, two values of one attribute on the server, are not
	// rewritten.
	if err := s.EditContact(ctxSession, mail.Contact{ID: "300", AddressBookID: "7", FirstName: "Inès", Phones: []mail.Phone{{Kind: "workPhone", Number: "01"}, {Kind: "workPhone", Number: "02"}}, Emails: []string{"i@exemple.test"}}); err != nil {
		t.Fatal(err)
	}
	r = f.last("ModifyContact").Body
	if r["replace"] != float64(0) {
		t.Errorf("le mode fusion garde ce que le front ne connaît pas : %v", r["replace"])
	}
	seen := map[string]any{}
	for _, x := range r["cn"].(map[string]any)["a"].([]any) {
		e := x.(map[string]any)
		seen[e["n"].(string)] = e["_content"]
	}
	if len(seen) != 1 || seen["lastName"] != "" {
		t.Errorf("seul le champ vidé doit partir, vide pour être retiré : %v", seen)
	}
}

func TestContactUnchanged(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyContact": fixed(map[string]any{}),
		"GetContacts": cardContact(map[string]any{"firstName": "Inès", "workPhone": []any{"01", "02"}})})
	if err := s.EditContact(ctxSession, mail.Contact{ID: "300", AddressBookID: "7", FirstName: "Inès", Phones: []mail.Phone{{Kind: "workPhone", Number: "01"}, {Kind: "workPhone", Number: "02"}}}); err != nil {
		t.Fatal(err)
	}
	for _, n := range f.names() {
		if n == "ModifyContact" {
			t.Error("rien n'a changé : rien à écrire")
		}
	}
}

// A record's lists, read as Classic writes them: numbered by kind, in Classic's order of kinds, a
// multi-valued attribute giving all its values; the attributes the front leaves are not read.
func TestContactLists(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetContacts": cardContact(map[string]any{
		"firstName": "Inès", "namePrefix": "Mme", "middleName": "Maria", "nameSuffix": "Jr", "maidenName": "Lopez", "nickname": "Iné",
		"email": "i@exemple.test", "email2": "i2@exemple.test", "workEmail1": "pro@exemple.test",
		"workPhone": []any{"01", "02"}, "workPhone3": "03", "mobilePhone": "06", "imAddress1": "xmpp://i",
		"otherPhone10": "c", "otherPhone": "a", "otherPhone2": "b", "pager": "", "carPhone": []any{"", "07"}, "email3": []any{"x@exemple.test", "y@exemple.test"},
		"workStreet2": "2 rue B", "workStreet": "1 rue A", "workCity": "Lyon", "homeCity": "Paris", "homePostalCode": "75011", "homeStreet": []any{"Bât. 1", "1 rue C"},
		"workURL2": "https://deux.exemple.test", "homeURL": "https://un.exemple.test",
		"anniversary": "2010-06-01", "birthday": "--03-12", "custom2": "deux", "custom1": "un", "custom": "sans numéro",
	})})
	c, err := s.Contact(ctxSession, "7", "300")
	if err != nil {
		t.Fatal(err)
	}
	want := mail.Contact{ID: "300", AddressBookID: "7", FirstName: "Inès", Prefix: "Mme", Middle: "Maria", Suffix: "Jr", Maiden: "Lopez", Nickname: "Iné",
		Emails: []string{"i@exemple.test", "i2@exemple.test", "x@exemple.test", "y@exemple.test"},
		Phones: []mail.Phone{{Kind: "mobilePhone", Number: "06"}, {Kind: "workPhone", Number: "01"}, {Kind: "workPhone", Number: "02"}, {Kind: "workPhone", Number: "03"},
			{Kind: "carPhone", Number: "07"}, {Kind: "otherPhone", Number: "a"}, {Kind: "otherPhone", Number: "b"}, {Kind: "otherPhone", Number: "c"}},
		Addresses: []mail.PostalAddress{{Kind: "home", Street: "Bât. 1\n1 rue C", PostalCode: "75011", City: "Paris"}, {Kind: "work", Street: "1 rue A", City: "Lyon"}, {Kind: "work", Street: "2 rue B"}},
		Sites:     []mail.Site{{Kind: "homeURL", URL: "https://un.exemple.test"}, {Kind: "workURL", URL: "https://deux.exemple.test"}},
		Dates:     []mail.ContactDate{{Kind: "birthday", Date: "--03-12"}, {Kind: "anniversary", Date: "2010-06-01"}},
		Others:    []string{"un", "deux"}}
	if !reflect.DeepEqual(*c, want) {
		t.Errorf("lu :\n%+v\nattendu :\n%+v", *c, want)
	}
	if c.FullName() != "Mme Inès Maria, Jr" {
		t.Errorf("nom complet : %q", c.FullName())
	}
}

// A new record's lists, numbered as Classic numbers them: workPhone, workPhone2; homeStreet,
// homeStreet2; custom1, custom2. Empty rows are left out.
func TestContactListsCreate(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateContact": fixed(map[string]any{"cn": []any{map[string]any{"id": "300"}}})})
	_, err := s.CreateContact(ctxSession, mail.Contact{AddressBookID: "7", FirstName: "Inès", Emails: []string{"a@exemple.test", "", "b@exemple.test"},
		Phones:    []mail.Phone{{Kind: "workPhone", Number: "01"}, {Kind: "mobilePhone", Number: "06"}, {Kind: "workPhone", Number: "02"}, {Kind: "workFax", Number: " "}},
		Addresses: []mail.PostalAddress{{Kind: "home", Street: "1 rue A", City: "Paris"}, {Kind: "home"}, {Kind: "home", City: "Lyon"}},
		Sites:     []mail.Site{{Kind: "workURL", URL: "https://exemple.test"}},
		Dates:     []mail.ContactDate{{Kind: "birthday", Date: "--03-12"}},
		Others:    []string{"un", "", "deux"}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, x := range f.last("CreateContact").Body["cn"].(map[string]any)["a"].([]any) {
		e := x.(map[string]any)
		got[e["n"].(string)] = e["_content"]
	}
	want := map[string]any{"firstName": "Inès", "email": "a@exemple.test", "email2": "b@exemple.test", "workPhone": "01", "mobilePhone": "06", "workPhone2": "02",
		"homeStreet": "1 rue A", "homeCity": "Paris", "homeCity2": "Lyon", "workURL": "https://exemple.test", "birthday": "--03-12", "custom1": "un", "custom2": "deux"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("écrit :\n%v\nattendu :\n%v", got, want)
	}
}

// A list that changes is rewritten whole, over every name the server has for it: the second of two
// values of workPhone removed, workPhone3 comes to workPhone2, and workPhone3 goes. What the front
// does not manage (instant messaging, a work address of Outlook) is never sent.
func TestContactListsEdit(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyContact": fixed(map[string]any{}), "GetContacts": cardContact(map[string]any{
		"firstName": "Inès", "workPhone": []any{"01", "02"}, "workPhone3": "03", "mobilePhone": "06", "imAddress1": "xmpp://i", "workEmail1": "pro@exemple.test",
		"homeStreet": "1 rue A", "homeCity": "Paris",
	})})
	sent := func() map[string]any {
		got := map[string]any{}
		for _, x := range f.last("ModifyContact").Body["cn"].(map[string]any)["a"].([]any) {
			e := x.(map[string]any)
			got[e["n"].(string)] = e["_content"]
		}
		return got
	}
	c := mail.Contact{ID: "300", AddressBookID: "7", FirstName: "Inès",
		Phones:    []mail.Phone{{Kind: "mobilePhone", Number: "06"}, {Kind: "workPhone", Number: "01"}, {Kind: "workPhone", Number: "03"}},
		Addresses: []mail.PostalAddress{{Kind: "home", Street: "1 rue A", City: "Paris"}}}
	if err := s.EditContact(ctxSession, c); err != nil {
		t.Fatal(err)
	}
	if got, want := sent(), map[string]any{"mobilePhone": "06", "workPhone": "01", "workPhone2": "03", "workPhone3": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("téléphones :\n%v\nattendu :\n%v", got, want)
	}
	// The address moves to work: home's fields go, work's come; the phones, unchanged, stay.
	c.Phones = []mail.Phone{{Kind: "mobilePhone", Number: "06"}, {Kind: "workPhone", Number: "01"}, {Kind: "workPhone", Number: "02"}, {Kind: "workPhone", Number: "03"}}
	c.Addresses = []mail.PostalAddress{{Kind: "work", Street: "1 rue A", City: "Paris"}}
	if err := s.EditContact(ctxSession, c); err != nil {
		t.Fatal(err)
	}
	if got, want := sent(), map[string]any{"homeStreet": "", "homeCity": "", "workStreet": "1 rue A", "workCity": "Paris"}; !reflect.DeepEqual(got, want) {
		t.Errorf("adresse :\n%v\nattendu :\n%v", got, want)
	}
	// Numbers with a gap on the server (workPhone, workPhone5): the one that changes takes the next
	// number, and the old name goes.
	f.responses["GetContacts"] = cardContact(map[string]any{"firstName": "Inès", "workPhone": "01", "workPhone5": "05"})
	c = mail.Contact{ID: "300", AddressBookID: "7", FirstName: "Inès", Phones: []mail.Phone{{Kind: "workPhone", Number: "01"}, {Kind: "workPhone", Number: "06"}}}
	if err := s.EditContact(ctxSession, c); err != nil {
		t.Fatal(err)
	}
	if got, want := sent(), map[string]any{"workPhone": "01", "workPhone2": "06", "workPhone5": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("numéros avec un trou :\n%v\nattendu :\n%v", got, want)
	}
}

// A reference to a record or to the directory remains a reference when the group is saved.
func TestGroupKeepsItsReferences(t *testing.T) {
	group := cardContact(map[string]any{"type": "group", "nickname": "G"},
		map[string]any{"type": "C", "value": "280", "cn": []any{map[string]any{"id": "280", "_attrs": map[string]any{"firstName": "Claire", "email": "c@exemple.test"}}}},
		map[string]any{"type": "I", "value": "a@exemple.test"})
	s, f := mount(t, map[string]func(map[string]any) any{"GetContacts": group, "ModifyContact": fixed(map[string]any{})})
	if err := s.EditContact(ctxSession, mail.Contact{ID: "300", AddressBookID: "7", Group: true, NameFull: "G", Members: []mail.Member{
		{Name: "Claire", Email: "C@exemple.test"}, {Email: "nouveau@exemple.test"}, {Name: "Lou", Email: "lou@exemple.test", Type: "C", Value: "281"}}}); err != nil {
		t.Fatal(err)
	}
	m := f.last("ModifyContact").Body["cn"].(map[string]any)["m"].([]any)
	if len(m) != 4 || m[0].(map[string]any)["op"] != "reset" {
		t.Fatalf("%v", m)
	}
	if r := m[1].(map[string]any); r["op"] != "+" || r["type"] != "C" || r["value"] != "280" {
		t.Errorf("référence : %v", r)
	}
	if r := m[2].(map[string]any); r["type"] != "I" || r["value"] != "nouveau@exemple.test" {
		t.Errorf("nouveau membre : %v", r)
	}
	// A record added to the group: a reference to it, as Classic's « Ajouter au groupe ».
	if r := m[3].(map[string]any); r["type"] != "C" || r["value"] != "281" {
		t.Errorf("fiche ajoutée : %v", r)
	}
}

// A new group made of records refers to them, as Classic's; an address stays an address.
func TestNewGroupOfRecords(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateContact": fixed(map[string]any{"cn": []any{map[string]any{"id": "400"}}})})
	if _, err := s.CreateContact(ctxSession, mail.Contact{AddressBookID: "7", Group: true, NameFull: "G", Members: []mail.Member{
		{Name: "Lou", Email: "lou@exemple.test", Type: "C", Value: "281"}, {Email: "a@exemple.test"}}}); err != nil {
		t.Fatal(err)
	}
	m := f.last("CreateContact").Body["cn"].(map[string]any)["m"].([]any)
	if len(m) != 2 || m[0].(map[string]any)["type"] != "C" || m[0].(map[string]any)["value"] != "281" ||
		m[1].(map[string]any)["type"] != "I" || m[1].(map[string]any)["value"] != "a@exemple.test" {
		t.Errorf("%v", m)
	}
}

func TestDirectoryZimbra(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SearchGal": fixed(map[string]any{"cn": []any{
		map[string]any{"ref": "uid=a", "_attrs": map[string]any{"fullName": "Anne", "email": "anne@exemple.test"}},
		map[string]any{"ref": "uid=r", "_attrs": map[string]any{"fullName": "Salle sans adresse"}},
	}})})
	l, err := s.ListContacts(ctxSession, mail.AddressBookDirectory, "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 1 || l[0].ID != "anne@exemple.test" || l[0].Label() != "Anne" {
		t.Errorf("%+v", l)
	}
	if c := f.last("SearchGal").Body; c["name"] != "." || c["_jsns"] != "urn:zimbraAccount" {
		t.Errorf("%v", c)
	}
	c, err := s.Contact(ctxSession, mail.AddressBookDirectory, "ANNE@exemple.test")
	if err != nil || c.Label() != "Anne" {
		t.Errorf("%+v %v", c, err)
	}
	if _, err := s.Contact(ctxSession, mail.AddressBookDirectory, "bob@exemple.test"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("%v", err)
	}
}

func TestAddressBooksZimbra(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT",
		"folder": []any{
			map[string]any{"id": "7", "name": "Contacts", "view": "contact"},
			map[string]any{"id": "300", "name": "Clients", "view": "contact"},
			map[string]any{"id": "301", "name": "Courrier", "view": "message"},
		},
		"link": []any{map[string]any{"id": "302", "name": "RH", "view": "contact", "owner": "rh@exemple.test", "perm": "r"}},
	}}})})
	l, err := s.AddressBooks(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range l {
		names = append(names, c.ID)
		if c.View != "contact" {
			t.Errorf("%+v", c)
		}
	}
	if strings.Join(names, ",") != "7,13,300,302,gal,3" {
		t.Errorf("%v", names)
	}
	if c := f.last("GetFolder").Body; c["view"] != "contact" {
		t.Errorf("%v", c)
	}
}

func TestCreateAddressBook(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"CreateFolder": fixed(map[string]any{})})
	if err := s.CreateFolder(ctxSession, "Clients", "", "contact"); err != nil {
		t.Fatal(err)
	}
	if c := f.last("CreateFolder").Body["folder"].(map[string]any); c["view"] != "contact" {
		t.Errorf("%v", c)
	}
}

func TestContactAction(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ContactAction": fixed(map[string]any{}), "CreateContact": fixed(map[string]any{})})
	if err := s.ActContact(ctxSession, "280", mail.ContactMove, "300"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("ContactAction").Body["action"].(map[string]any); a["op"] != "move" || a["l"] != "300" || a["id"] != "280" {
		t.Errorf("%v", a)
	}
	if err := s.ImportVCard(ctxSession, "7", "BEGIN:VCARD\nEND:VCARD"); err != nil {
		t.Fatal(err)
	}
	if cn := f.last("CreateContact").Body["cn"].(map[string]any); cn["l"] != "7" || cn["vcard"].(map[string]any)["_content"] == "" {
		t.Errorf("%v", cn)
	}
}

func prefsParis() func(map[string]any) any {
	return fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Europe/Paris"}})
}

func TestEventsZimbra(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "Search": fixed(map[string]any{"appt": []any{
		map[string]any{"id": "500", "invId": "500-499", "l": "10", "name": "Point", "loc": "Salle", "dur": 3600000, "isOrg": true, "recur": true, "ptst": "AC", "fba": "B",
			"inst": []any{
				map[string]any{"s": 1793865600000, "ridZ": "20261105T090000Z"},
				map[string]any{"s": 1794470400000, "ridZ": "20261112T090000Z", "name": "Point déplacé", "invId": "500-600", "dur": 1800000},
			}},
		// A whole day: tzo on the event alone, ridZ even without a series, s at 23:00 UTC the day
		// before.
		map[string]any{"id": "501", "invId": "501-500", "l": "abc:10", "name": "Férié", "allDay": 1, "dur": 86400000, "tzo": 3600000,
			"inst": []any{map[string]any{"s": 1793833200000, "ridZ": "20261105"}}},
	}})})
	calendars := []mail.Folder{{ID: "10", Color: "bleu"}, {ID: "300", Color: "rose", Remote: "abc:10"}}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	l, err := s.Events(ctxSession, calendars, start, start.AddDate(0, 0, 30))
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 3 {
		t.Fatalf("%+v", l)
	}
	if a := l[0]; a.ID != "500-499" || a.Occurrence != "20261105T090000Z" || !a.Recurring || !a.Organizer || a.Color != "bleu" || a.End.Sub(a.Start) != time.Hour {
		t.Errorf("%+v", a)
	}
	if b := l[1]; b.Title != "Point déplacé" || b.ID != "500-499" || !strings.HasSuffix(b.Occurrence, "|500-600") || b.End.Sub(b.Start) != 30*time.Minute || b.Location != "Salle" {
		t.Errorf("une exception ne porte que ce qui change : %+v", b)
	}
	c := l[2]
	if c.CalendarID != "300" || c.Color != "rose" || !c.WholeDay || c.Occurrence != "" {
		t.Errorf("agenda partagé : %+v", c)
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	if !c.Start.Equal(time.Date(2026, 11, 5, 0, 0, 0, 0, paris)) || !c.End.Equal(time.Date(2026, 11, 6, 0, 0, 0, 0, paris)) {
		t.Errorf("journée entière : %v %v", c.Start, c.End)
	}
	r := f.last("Search").Body
	if r["types"] != "appointment" || r["query"] != "inid:10 OR inid:300" || r["calExpandInstStart"] != float64(start.UnixMilli()) {
		t.Errorf("requête : %v", r)
	}
	if l, err := s.Events(ctxSession, nil, start, start); err != nil || l != nil {
		t.Errorf("aucun agenda : %v %v", l, err)
	}
}

func TestCardEventZimbra(t *testing.T) {
	comp := map[string]any{"name": "Comité", "loc": "Salle", "fb": "B", "class": "PRI", "isOrg": true, "ciFolder": "10", "ptst": "AC",
		"s": []any{map[string]any{"d": "20261105T100000", "tz": "Europe/Paris", "u": 1793869200000}}, "e": map[string]any{"d": "20261105T110000", "tz": "Europe/Paris"},
		"or": map[string]any{"a": "moi@exemple.test", "d": "Moi"}, "at": []any{map[string]any{"a": "b@exemple.test", "d": "Bob", "ptst": "DE"}},
		"recur": []any{map[string]any{"add": []any{map[string]any{"rule": []any{map[string]any{"freq": "WEE"}}}}}},
		"alarm": []any{map[string]any{"trigger": []any{map[string]any{"rel": []any{map[string]any{"m": 15, "neg": 1}}}}}}}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "499",
		"inv": []any{map[string]any{"comp": []any{comp}}}, "mp": []any{map[string]any{"ct": "multipart/alternative", "mp": []any{map[string]any{"ct": "text/plain", "content": "Ordre du jour"}}}}}}})})
	e, err := s.Event(ctxSession, "500-499", "")
	if err != nil {
		t.Fatal(err)
	}
	if e.Title != "Comité" || !e.Private || !e.Organizer || e.Frequence != "WEE" || e.Reminder != 15 || e.Description != "Ordre du jour" || e.CalendarID != "10" || e.OrganizerName != "Moi" {
		t.Errorf("%+v", e)
	}
	if len(e.Participants) != 1 || e.Participants[0].Response != "DE" {
		t.Errorf("%+v", e.Participants)
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	if !e.End.Equal(time.Date(2026, 11, 5, 11, 0, 0, 0, paris)) {
		t.Errorf("fin : %v", e.End)
	}
}

func TestAllDayInclusive(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	c := compZ{AllDay: true, Name: "x"}
	c.S.V, c.E.V = dtZ{D: "20261105"}, dtZ{D: "20261106"}
	e := c.toEvent("1", paris)
	if !e.Start.Equal(time.Date(2026, 11, 5, 0, 0, 0, 0, paris)) || !e.End.Equal(time.Date(2026, 11, 7, 0, 0, 0, 0, paris)) {
		t.Errorf("deux jours : %v %v", e.Start, e.End)
	}
	r := component(&e, paris)
	if r["e"].(map[string]any)["d"] != "20261106" || r["allDay"] != true {
		t.Errorf("retour vers Zimbra, dernier jour inclus : %v", r)
	}
}

func TestWriteEvent(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CreateAppointment": fixed(map[string]any{}), "ModifyAppointment": fixed(map[string]any{}),
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"inv": []any{map[string]any{"comp": []any{map[string]any{"name": "Ancien", "s": map[string]any{"d": "20261105T100000", "tz": "Europe/Paris"}, "e": map[string]any{"d": "20261105T110000", "tz": "Europe/Paris"}}}}}}}}), "CreateAppointmentException": fixed(map[string]any{})})
	e := mail.Event{Title: "Comité", Location: "Salle", CalendarID: "10", Description: "Texte", Start: time.Date(2026, 11, 5, 10, 0, 0, 0, paris), End: time.Date(2026, 11, 5, 11, 0, 0, 0, paris),
		OrganizerEmail: "moi@exemple.test", OrganizerName: "Moi", Participants: []mail.Participant{{Name: "Bob", Email: "b@exemple.test"}}, Frequence: "WEE", Reminder: 30, Private: true}
	if err := s.CreateEvent(ctxSession, e); err != nil {
		t.Fatal(err)
	}
	m := f.last("CreateAppointment").Body["m"].(map[string]any)
	c := m["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if m["l"] != "10" || m["e"].([]any)[0].(map[string]any)["a"] != "b@exemple.test" {
		t.Errorf("message : %v", m)
	}
	if s0 := c["s"].(map[string]any); s0["d"] != "20261105T100000" || s0["tz"] != "Europe/Paris" {
		t.Errorf("début : %v", s0)
	}
	if c["class"] != "PRI" || c["name"] != "Comité" || c["recur"].(map[string]any)["add"].(map[string]any)["rule"].(map[string]any)["freq"] != "WEE" {
		t.Errorf("composant : %v", c)
	}
	if a := c["at"].([]any)[0].(map[string]any); a["a"] != "b@exemple.test" || a["ptst"] != "NE" || a["d"] != "Bob" {
		t.Errorf("participant : %v", a)
	}
	if r := c["alarm"].(map[string]any)["trigger"].(map[string]any)["rel"].(map[string]any); r["m"] != float64(30) || r["related"] != "START" {
		t.Errorf("rappel : %v", r)
	}
	e.ID = "500-499"
	if err := s.EditEvent(ctxSession, e); err != nil {
		t.Fatal(err)
	}
	if r := f.last("ModifyAppointment").Body; r["id"] != "500-499" || r["comp"] != float64(0) {
		t.Errorf("modifier : %v", r)
	}
	e.Occurrence = "20261105T090000Z"
	if err := s.EditOccurrence(ctxSession, e); err != nil {
		t.Fatal(err)
	}
	c = f.last("CreateAppointmentException").Body["m"].(map[string]any)["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)
	if c["exceptId"].(map[string]any)["d"] != "20261105T090000Z" || c["recur"] != nil {
		t.Errorf("exception : %v", c)
	}
}

func TestDeleteEventNotifies(t *testing.T) {
	comp := map[string]any{"name": "Comité", "isOrg": true, "s": map[string]any{"u": 1793869200000}, "e": map[string]any{"u": 1793872800000},
		"or": map[string]any{"a": "moi@exemple.test"}, "at": []any{map[string]any{"a": "b@exemple.test"}}}
	s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "CancelAppointment": fixed(map[string]any{}),
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"inv": []any{map[string]any{"comp": []any{comp}}}}}})})
	if err := s.DeleteEvent(ctxSession, "500-499", "20261105T090000Z"); err != nil {
		t.Fatal(err)
	}
	r := f.last("CancelAppointment").Body
	if r["id"] != "500-499" || r["inst"].(map[string]any)["d"] != "20261105T090000Z" || r["m"].(map[string]any)["e"].([]any)[0].(map[string]any)["a"] != "b@exemple.test" {
		t.Errorf("%v", r)
	}
}

func TestCalendarsZimbra(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"id": "1", "name": "USER_ROOT",
		"folder": []any{
			map[string]any{"id": "10", "name": "Calendar", "view": "appointment", "f": "#", "color": 1},
			map[string]any{"id": "300", "name": "Perso", "view": "appointment", "color": 9, "f": "b"},
			map[string]any{"id": "303", "name": "Vacances", "view": "appointment", "rgb": "#14B8A6"},
			map[string]any{"id": "304", "name": "Sans couleur", "view": "appointment"},
			map[string]any{"id": "2", "name": "Inbox", "view": "message"},
		},
		"link": []any{
			map[string]any{"id": "301", "name": "Direction", "view": "appointment", "owner": "d@exemple.test", "zid": "z1", "rid": 10, "perm": "r", "f": "#", "rgb": "#7744dd"},
			map[string]any{"id": "302", "name": "Parti", "view": "appointment", "broken": true},
		},
	}}})})
	l, err := s.Calendars(ctxSession)
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 5 {
		t.Fatalf("%+v", l)
	}
	if a := l[0]; a.Name != "Agenda" || !a.Ticked || a.Color != "bleu" || a.Icon != "cal" || a.RGB != "" || a.NoFreeBusy {
		t.Errorf("%+v", a)
	}
	if b := l[1]; b.Ticked || b.Color != "orange" || !b.NoFreeBusy {
		t.Errorf("%+v", b)
	}
	// A free color is kept as is, with the closest palette color for the grid; none, a calendar is blue.
	if v := l[2]; v.RGB != "#14b8a6" || v.Color != "cyan" {
		t.Errorf("couleur libre : %+v", v)
	}
	if n := l[3]; n.Color != "bleu" || n.RGB != "" {
		t.Errorf("sans couleur : %+v", n)
	}
	if c := l[4]; !c.Share || !c.Link || c.Remote != "z1:10" || !c.Ticked || c.Writable() || c.RGB != "#7744dd" || c.Color != "violet" {
		t.Errorf("%+v", c)
	}
}

func TestResponseAndAvailabilities(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SendInviteReply": fixed(map[string]any{}), "FolderAction": fixed(map[string]any{}),
		"GetFreeBusy": fixed(map[string]any{"usr": []any{map[string]any{"id": "a@exemple.test", "b": []any{map[string]any{"s": 1000, "e": 2000}}, "u": []any{map[string]any{"s": 3000, "e": 4000}}}}})})
	if err := s.RespondInvitation(ctxSession, "499", "", "ACCEPT", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	if r := f.last("SendInviteReply").Body; r["id"] != "499" || r["verb"] != "ACCEPT" || r["compNum"] != float64(0) {
		t.Errorf("%v", r)
	}
	if err := s.TickCalendar(ctxSession, "10", false); err != nil {
		t.Fatal(err)
	}
	if a := f.last("FolderAction").Body["action"].(map[string]any); a["op"] != "!check" {
		t.Errorf("%v", a)
	}
	// As Classic's folder properties: FolderAction fb, excludeFreeBusy 1 or 0.
	for excluded, flag := range map[bool]string{true: "1", false: "0"} {
		if err := s.ExcludeFreeBusy(ctxSession, "300", excluded); err != nil {
			t.Fatal(err)
		}
		if a := f.last("FolderAction").Body["action"].(map[string]any); a["op"] != "fb" || a["id"] != "300" || a["excludeFreeBusy"] != flag || len(a) != 3 {
			t.Errorf("%v : %v", excluded, a)
		}
	}
	m, err := s.Availabilities(ctxSession, []string{"a@exemple.test", "b@exemple.test"}, time.UnixMilli(0), time.UnixMilli(5000), "")
	if err != nil {
		t.Fatal(err)
	}
	if l := m["a@exemple.test"]; len(l) != 2 || l[0].State != "b" || l[1].State != "u" {
		t.Errorf("%+v", l)
	}
	if n := f.last("GetFreeBusy").Body["name"]; n != "a@exemple.test,b@exemple.test" {
		t.Errorf("%v", n)
	}
}

func TestTimezone(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis()})
	if l := s.Timezone(ctxSession); l.String() != "Europe/Paris" {
		t.Errorf("%v", l)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Nulle/Part"}})})
	if l := s.Timezone(ctxSession); l != time.Local {
		t.Errorf("repli : %v", l)
	}
}

func TestInvitationInMessage(t *testing.T) {
	comp := map[string]any{"name": "Comité", "method": "REQUEST", "s": map[string]any{"u": 1793869200000}, "e": map[string]any{"u": 1793872800000}, "or": map[string]any{"a": "c@exemple.test", "d": "Claire"}}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "499", "l": "2",
		"inv": []any{map[string]any{"comp": []any{comp}}}}}})})
	m, err := s.Message(ctxSession, "499")
	if err != nil {
		t.Fatal(err)
	}
	if m.Invitation == nil || m.Invitation.ID != "499" || !m.Invitation.Invite() {
		t.Errorf("%+v", m.Invitation)
	}
}

// An invitation message does not say what was replied: the reply is read on the event.
func TestInvitationFindsResponse(t *testing.T) {
	comp := map[string]any{"name": "Comité", "calItemId": "520", "s": map[string]any{"u": 1793869200000}, "e": map[string]any{"u": 1793872800000}, "or": map[string]any{"a": "c@exemple.test"}}
	message := fixed(map[string]any{"m": []any{map[string]any{"id": "499", "l": "2", "inv": []any{map[string]any{"comp": []any{comp}}}}}})
	var query map[string]any
	for name, c := range map[string]struct {
		rep      any
		expected string
	}{
		"sur l'occurrence": {map[string]any{"appt": []any{map[string]any{"ptst": "NE", "inst": []any{map[string]any{"ptst": "AC"}}}}}, "AC"},
		"sur l'événement":  {map[string]any{"appt": []any{map[string]any{"ptst": "DE", "inst": []any{map[string]any{"s": 1793869200000}}}}}, "DE"},
		"introuvable":      {map[string]any{}, ""},
	} {
		s, _ := mount(t, map[string]func(map[string]any) any{"GetPrefs": prefsParis(), "GetMsg": message,
			"Search": func(r map[string]any) any { query = r; return c.rep }})
		m, err := s.Message(ctxSession, "499")
		if err != nil {
			t.Fatal(name, err)
		}
		if m.Invitation.Response != c.expected {
			t.Errorf("%s : %q", name, m.Invitation.Response)
		}
		if query["query"] != "item:520" || query["types"] != "appointment" {
			t.Errorf("%s : %v", name, query)
		}
	}
}

func TestResponseToDate(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"SendInviteReply": fixed(map[string]any{})})
	if err := s.RespondInvitation(ctxSession, "500-499", "20261110T080000Z", "DECLINE", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	r := f.last("SendInviteReply").Body
	if x, _ := r["exceptId"].(map[string]any); r["id"] != "500-499" || x["d"] != "20261110T080000Z" {
		t.Errorf("une date de la série : %v", r)
	}
	// A date already modified has its own invitation: the server itself reads there which one it
	// is.
	if err := s.RespondInvitation(ctxSession, "500-499", "20261110T080000Z|520-519", "ACCEPT", mail.InviteReply{}); err != nil {
		t.Fatal(err)
	}
	r = f.last("SendInviteReply").Body
	if _, x := r["exceptId"]; r["id"] != "520-519" || x {
		t.Errorf("une date déjà modifiée : %v", r)
	}
}

func TestShareExternal(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"FolderAction": fixed(map[string]any{"action": map[string]any{"zid": "x@ailleurs.test"}}), "SendShareNotification": fixed(map[string]any{})})
	if err := s.ShareExternal(ctxSession, "257", "x@ailleurs.test", ""); err != nil {
		t.Fatal(err)
	}
	g := f.last("FolderAction").Body["action"].(map[string]any)["grant"].(map[string]any)
	if g["gt"] != "guest" || g["d"] != "x@ailleurs.test" || g["perm"] != "r" {
		t.Errorf("%v", g)
	}
	if n := f.last("SendShareNotification").Body; n["item"].(map[string]any)["id"] != "257" {
		t.Errorf("%v", n)
	}
	// Without the mail, the guest has no way in: the access is taken back.
	s, f = mount(t, map[string]func(map[string]any) any{"FolderAction": fixed(map[string]any{}), "SendShareNotification": func(map[string]any) any {
		return newFault("service.FAILURE")
	}})
	if err := s.ShareExternal(ctxSession, "257", "x@ailleurs.test", ""); err == nil {
		t.Fatal("erreur attendue")
	}
	if a := f.last("FolderAction").Body["action"].(map[string]any); a["op"] != "!grant" || a["zid"] != "x@ailleurs.test" {
		t.Errorf("%v", a)
	}
}

// A guest carries their address as identifier: it is the grant's type that distinguishes them.
func TestAccessExternal(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{"GetFolder": fixed(map[string]any{"folder": []any{map[string]any{"acl": map[string]any{"grant": []any{
		map[string]any{"gt": "guest", "d": "x@ailleurs.test", "zid": "x@ailleurs.test", "perm": "r"},
		map[string]any{"gt": "usr", "d": "c@exemple.test", "zid": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "perm": "rwidx"}}}}}})})
	l, err := s.Access(ctxSession, "257")
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 2 || !l[0].External || l[1].External {
		t.Errorf("%+v", l)
	}
}

func TestAttachDocument(t *testing.T) {
	m := messageZ(&mail.Compose{To: []mail.Address{{Email: "a@exemple.test"}}, Documents: []string{"501", "z1:502"}})
	attached, ok := m["attach"].(map[string]any)
	if !ok {
		t.Fatalf("%v", m)
	}
	docs := attached["doc"].([]map[string]any)
	if len(docs) != 2 || docs[0]["id"] != "501" || docs[1]["id"] != "z1:502" || attached["aid"] != nil {
		t.Errorf("%v", attached)
	}
}

// A contact attached alone, as a vCard the server writes (ParseMimeMessage: attach.cn).
func TestAttachContact(t *testing.T) {
	m := messageZ(&mail.Compose{To: []mail.Address{{Email: "a@exemple.test"}}, Contacts: []string{"280", "z1:281"}})
	attached, ok := m["attach"].(map[string]any)
	if !ok {
		t.Fatalf("%v", m)
	}
	cards := attached["cn"].([]map[string]any)
	if len(cards) != 2 || cards[0]["id"] != "280" || cards[1]["id"] != "z1:281" || attached["aid"] != nil || attached["m"] != nil {
		t.Errorf("%v", attached)
	}
}

// The body images of a forwarded message: a multipart/related around the HTML, and one part per
// image that the server copies from the original, inline, under its Content-ID (ParseMimeMessage:
// setContent, then handleAttachments with the <mp>'s ci).
func TestSendKeepsInlineImages(t *testing.T) {
	m := messageZ(&mail.Compose{HTML: "corps", Text: "texte",
		Inline: []mail.InlineReuse{{Reuse: mail.Reuse{Msg: "257", Part: "2"}, CID: "logo@exemple"}}})
	want := `[{"ct":"multipart/alternative","mp":[{"content":{"_content":"texte"},"ct":"text/plain"},` +
		`{"ct":"multipart/related","mp":[{"content":{"_content":"corps"},"ct":"text/html"},` +
		`{"attach":{"mp":[{"mid":"257","part":"2"}]},"ci":"logo@exemple"}]}]}]`
	if got := mustJSON(t, m["mp"]); got != want {
		t.Errorf("%s", got)
	}
	if m["attach"] != nil {
		t.Error("an inline image is not an attachment of the message")
	}
	if m := messageZ(&mail.Compose{Plain: true, Text: "texte", Inline: []mail.InlineReuse{{CID: "x"}}}); strings.Contains(mustJSON(t, m["mp"]), "related") {
		t.Error("a plain-text message has no body image")
	}
}

// A message forwarded as an attachment goes whole (attach.m); a redirection is BounceMsg, the
// account's address nowhere, of a message alone: an invitation, an appointment, are not sent.
func TestAttachMessageAndRedirect(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"SendMsg":   fixed(map[string]any{"m": []any{map[string]any{"id": "901"}}}),
		"BounceMsg": fixed(map[string]any{}),
		"GetItem": func(b map[string]any) any {
			if id, _ := b["item"].(map[string]any)["id"].(string); id == "712" {
				return map[string]any{"m": []any{map[string]any{"id": "712"}}}
			}
			return map[string]any{"appt": []any{map[string]any{"id": "258"}}}
		},
	})
	if err := s.Send(ctxSession, &mail.Compose{To: []mail.Address{{Email: "marc@exemple.fr"}}, Subject: "Fwd: Contrat", HTML: "<p>Pour info</p>",
		Origin: "712", ReplyType: "w", Messages: []string{"712"}}); err != nil {
		t.Fatal(err)
	}
	attached := f.last("SendMsg").Body["m"].(map[string]any)["attach"].(map[string]any)
	if b, _ := json.Marshal(attached); string(b) != `{"m":[{"id":"712"}]}` {
		t.Errorf("pièce : %s", b)
	}
	if err := s.Redirect(ctxSession, "712", []mail.Address{{Email: "marc@exemple.fr"}, {Name: "Claire", Email: "claire@exemple.fr"}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(f.last("BounceMsg").Body["m"]); string(b) != `{"e":[{"a":"marc@exemple.fr","t":"t"},{"a":"claire@exemple.fr","p":"Claire","t":"t"}],"id":"712"}` {
		t.Errorf("BounceMsg : %s", b)
	}
	for _, id := range []string{"258-257", "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26:258-257", "258", ""} {
		if err := s.Redirect(ctxSession, id, []mail.Address{{Email: "marc@exemple.fr"}}); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q redirigé : %v", id, err)
		}
	}
	if n := slices.Index(f.names(), "BounceMsg"); n < 0 || slices.Contains(f.names()[n+1:], "BounceMsg") {
		t.Errorf("BounceMsg : %v", f.names())
	}
}

// The guest access is asked back twice before the address is said unknown; past that, the error
// says it stayed.
func TestShareGuestAccessTakenBack(t *testing.T) {
	for fails, want := range map[int]error{1: mail.ErrUnknown, 2: mail.ErrGuestLeft} {
		removals := 0
		s, _ := mount(t, map[string]func(map[string]any) any{"FolderAction": func(c map[string]any) any {
			if c["action"].(map[string]any)["op"] == "grant" {
				return map[string]any{"action": map[string]any{"id": "2", "op": "grant", "zid": "x@ailleurs.test"}}
			}
			if removals++; removals <= fails {
				return newFault("service.FAILURE")
			}
			return map[string]any{}
		}})
		err := s.Share(ctxSession, "2", "x@ailleurs.test", "r")
		if !errors.Is(err, want) || removals != 2 {
			t.Errorf("%d échecs : %v, %d retraits", fails, err, removals)
		}
	}
}

// RemoveAttachments names the parts of the message, and reads the new message the server wrote.
func TestRemoveAttachmentsRequest(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"RemoveAttachments": fixed(map[string]any{"m": []any{map[string]any{"id": "901", "cid": "-901", "l": "2"}}}),
	})
	msg, conv, err := s.RemoveAttachments(ctxSession, "512", []string{"2", "3.1"})
	if err != nil || msg != "901" || conv != "-901" {
		t.Fatalf("%q %q %v", msg, conv, err)
	}
	if m := f.last("RemoveAttachments").Body["m"].(map[string]any); m["id"] != "512" || m["part"] != "2,3.1" {
		t.Errorf("%v", m)
	}
	for _, empty := range []any{map[string]any{}, map[string]any{"m": []any{map[string]any{"cid": "1"}}}} {
		f.responses["RemoveAttachments"] = fixed(empty)
		if _, _, err := s.RemoveAttachments(ctxSession, "512", []string{"2"}); err == nil {
			t.Errorf("an answer without a message is an error: %v", empty)
		}
	}
	f.responses["RemoveAttachments"] = fixed(newFault("service.PERM_DENIED"))
	if _, _, err := s.RemoveAttachments(ctxSession, "512", []string{"2"}); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("refused: %v", err)
	}
}

// Both image preferences are read in one GetPrefs, with the delay before read; « TRUE » in any case
// is always, anything else or nothing is not. The choice is written alone.
func TestImagePolicy(t *testing.T) {
	for raw, always := range map[string]bool{"TRUE": true, "true": true, "FALSE": false, "": false} {
		attrs := map[string]any{prefTrustedSenders: "exemple.fr"}
		if raw != "" {
			attrs["zimbraPrefDisplayExternalImages"] = raw
		}
		s, f := mount(t, map[string]func(map[string]any) any{"GetPrefs": fixed(map[string]any{"_attrs": attrs})})
		p, err := s.ImagePolicy(ctxSession)
		if err != nil || p.Always != always || !reflect.DeepEqual(p.Trusted, []string{"exemple.fr"}) {
			t.Errorf("%q : %+v %v", raw, p, err)
		}
		if b, _ := json.Marshal(f.last("GetPrefs").Body["pref"]); string(b) != `[{"name":"zimbraPrefMailTrustedSenderList"},{"name":"zimbraPrefDisplayExternalImages"},{"name":"zimbraPrefMarkMsgRead"}]` {
			t.Errorf("GetPrefs : %s", b)
		}
	}
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{})})
	for _, always := range []bool{true, false} {
		if err := s.WriteDisplayImages(ctxSession, always); err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{true: "TRUE", false: "FALSE"}[always]
		if a := f.last("ModifyPrefs").Body["_attrs"].(map[string]any); a["zimbraPrefDisplayExternalImages"] != want || len(a) != 1 {
			t.Errorf("%v : %v", always, a)
		}
	}
}

// A color is written by its number, as Classic's menu: TagAction for a label, FolderAction for a
// folder, 0 for none. No rgb is ever sent.
func TestColorFolder(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"TagAction": fixed(map[string]any{}), "FolderAction": fixed(map[string]any{})})
	if err := s.ColorFolder(ctxSession, "t-64", "vert"); err != nil {
		t.Fatal(err)
	}
	if a := f.last("TagAction").Body["action"].(map[string]any); a["id"] != "64" || a["op"] != "color" || a["color"] != float64(3) || len(a) != 3 {
		t.Errorf("étiquette : %v", a)
	}
	for color, n := range map[string]float64{"orange": 9, "bleu": 1, "": 0} {
		if err := s.ColorFolder(ctxSession, "257", color); err != nil {
			t.Fatal(err)
		}
		if a := f.last("FolderAction").Body["action"].(map[string]any); a["id"] != "257" || a["op"] != "color" || a["color"] != n || len(a) != 3 {
			t.Errorf("dossier %q : %v", color, a)
		}
	}
}

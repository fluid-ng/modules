// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// By message (zimbraPrefGroupMailBy=message): SearchRequest asks for messages, each one a row
// under its own identifier, with its own flags and labels.
func TestListByMessage(t *testing.T) {
	results := map[string]any{"m": []any{
		map[string]any{"id": "712", "cid": "702", "l": "2", "d": "1730800000000", "f": "uaf", "su": "Formation",
			"fr": "Jeudi 14 h", "tn": "Finance", "e": []any{map[string]any{"t": "f", "a": "sarah@exemple.fr", "p": "Sarah Benali"}}},
		map[string]any{"id": "713", "cid": "702", "l": "2", "d": 1730700000000, "f": "", "su": "",
			"e": []any{map[string]any{"t": "f", "a": "julien@exemple.fr"}}},
	}}
	s, f := mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "Search": fixed(results)})
	rows, err := s.List(mail.WithMessages(ctxSession, true), "2", "", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if q := f.last("Search").Body; q["types"] != "message" {
		t.Errorf("SearchRequest : %v", q)
	}
	if len(rows) != 2 {
		t.Fatalf("lignes : %+v", rows)
	}
	r := rows[0]
	if r.ID != "712" || r.Count != 1 || !r.Unread || !r.HasAtt || !r.Flagged || r.From != "Sarah Benali" ||
		len(r.Tags) != 1 || r.Tags[0].Name != "Finance" || r.FolderID != "2" {
		t.Errorf("ligne d'un message : %+v", r)
	}
	if rows[1].Subject != "(sans objet)" || rows[1].Unread {
		t.Errorf("message sans objet : %+v", rows[1])
	}
	if _, err := s.List(ctxSession, "2", "", 0, 50); err != nil || f.last("Search").Body["types"] != "conversation" {
		t.Error("par conversation, la recherche reste par conversation")
	}
}

// Found by a search, a message's row says its folder as the server does: in a share, its owner's,
// after its owner's account; never cut to a number that names one of the account's own (2: the
// account's inbox). A conversation's row already does.
func TestSearchRowByMessageKeepsTheOwnersFolder(t *testing.T) {
	const owner = "aea84ae7-0000-4000-8000-000000000001"
	results := map[string]any{"m": []any{
		map[string]any{"id": owner + ":257", "cid": owner + ":-257", "l": owner + ":2", "d": 1730800000000, "su": "Du propriétaire",
			"e": []any{map[string]any{"t": "f", "a": "partage@exemple.test"}}},
		map[string]any{"id": "712", "cid": "702", "l": "5", "d": 1730700000000, "su": "Envoyé",
			"e": []any{map[string]any{"t": "f", "a": "moi@exemple.fr"}}},
	}}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetTag": fixed(tags), "GetPrefs": fixed(map[string]any{"_attrs": map[string]any{}}),
		"Search": fixed(results)})
	rows, err := s.Search(mail.WithMessages(ctxSession, true), "propriétaire", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != owner+":257" || rows[0].FolderID != owner+":2" || rows[1].FolderID != "5" {
		t.Errorf("lignes : %+v", rows)
	}
}

// By message, a message opens alone (GetMsg, never GetConv), and the actions go to MsgAction,
// without the target constraint: a sent message must be able to leave Sent. A final delete keeps
// « t »: the server deletes only what is in the trash, whatever the browser said of its folder.
func TestOpenAndActByMessage(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetMsg": fixed(map[string]any{"m": []any{map[string]any{"id": "712", "l": "5", "d": 1730800000000, "f": "sf", "su": "Re: Formation",
			"e": []any{map[string]any{"t": "f", "a": "moi@exemple.fr"}}, "mp": []any{map[string]any{"ct": "text/plain", "body": true, "content": "Merci"}}}}}),
		"MsgAction": fixed(map[string]any{"action": map[string]any{"id": "712", "op": "trash"}}),
	})
	ctx := mail.WithMessages(ctxSession, true)
	thread, err := s.Thread(ctx, "712", "")
	if err != nil {
		t.Fatal(err)
	}
	if thread.ID != "712" || thread.FolderID != "5" || len(thread.Messages) != 1 || !thread.Messages[0].Charge || !thread.Flagged ||
		thread.Subject != "Re: Formation" {
		t.Errorf("message seul : %+v", thread.Conversation)
	}
	for _, c := range []struct {
		a      mail.Action
		target string
		op     string
	}{{mail.Trash, "", "trash"}, {mail.Move, "257", "move"}, {mail.Spam, "", "spam"}, {mail.Read, "", "read"}, {mail.Destroy, "", "delete"}} {
		if err := s.Act(ctx, "712", c.a, c.target); err != nil {
			t.Fatal(err)
		}
		action := f.last("MsgAction").Body["action"].(map[string]any)
		tcon, ok := action["tcon"]
		if want := c.a == mail.Destroy; ok != want || (want && tcon != "t") || action["op"] != c.op || action["id"] != "712" {
			t.Errorf("%s : %v", c.a, action)
		}
	}
	for _, name := range f.names() {
		if name == "GetConv" || name == "ConvAction" {
			t.Errorf("par message, %s ne doit pas partir", name)
		}
	}
}

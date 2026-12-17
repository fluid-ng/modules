// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A wait tells the unread messages that came in, with their sender and subject only, outside the
// junk, the trash, the sent, the drafts and the shared folders; and the inbox's unread count when
// a notification gives it.
func TestWaitForChangeArrivals(t *testing.T) {
	answers := []string{
		`{"Header":{"context":{"session":{"id":"s1"},"notify":[{"seq":7,"created":{"m":[` +
			`{"id":"300","l":"2","f":"u","su":"Formation","e":[{"a":"julien.roux@exemple.fr","p":"Julien Roux","t":"f"},{"a":"moi@exemple.fr","t":"t"}],"fr":"le texte, jamais montré"},` +
			`{"id":"301","l":"2","f":"","su":"Déjà lu","e":[{"a":"a@exemple.fr","t":"f"}]},` +
			`{"id":"302","l":"4","f":"u","su":"Pourriel","e":[{"a":"b@exemple.fr","t":"f"}]},` +
			`{"id":"303","l":"6","f":"u","su":"Brouillon"},` +
			`{"id":"304","l":"abcd:2","f":"u","su":"Partagé"},` +
			`{"id":"305","l":"17","f":"fu","su":"Projets","e":[{"a":"claire@exemple.fr","t":"f"}]}]},` +
			`"modified":{"folder":[{"id":"2","u":4},{"id":"17","u":1}]}}]}},"Body":{"NoOpResponse":{}}}`,
		`{"Header":{"context":{"session":{"id":"s1"},"notify":[{"seq":8,"modified":{"folder":[{"id":"2","n":9}]}}]}},"Body":{"NoOpResponse":{}}}`,
	}
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(answers[i]))
		i++
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	st := mail.WaitState{Session: "s1"}
	changed, err := c.WaitForChange(t.Context(), "j", &st)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	want := []mail.Arrival{{ID: "300", Folder: "2", From: "Julien Roux", Subject: "Formation"}, {ID: "305", Folder: "17", From: "claire@exemple.fr", Subject: "Projets"}}
	if !reflect.DeepEqual(st.Arrived, want) || !st.InboxKnown || st.InboxUnread != 4 {
		t.Errorf("%+v", st)
	}
	// The next wait starts afresh; a folder change without its count tells none.
	if _, err := c.WaitForChange(t.Context(), "j", &st); err != nil || st.Arrived != nil || st.InboxKnown {
		t.Errorf("%v %+v", err, st)
	}
}

// The notices' preferences are Classic's four, read and written together; the inbox is counted
// alone, and an absent count is none.
func TestNoticePrefs(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetPrefs": fixed(map[string]any{"_attrs": map[string]any{"zimbraPrefMailToasterEnabled": "TRUE",
			"zimbraPrefMailFlashTitle": "FALSE", "zimbraPrefMailSoundsEnabled": "TRUE"}}),
		"ModifyPrefs": fixed(map[string]any{}),
		"GetFolder":   fixed(map[string]any{"folder": []any{map[string]any{"id": "2", "n": 12}}}),
	})
	p, err := s.NoticePrefs(ctxSession)
	if err != nil || p != (mail.NoticePrefs{Desktop: true, Sound: true}) {
		t.Errorf("%v %+v", err, p)
	}
	if err := s.WriteNoticePrefs(ctxSession, mail.NoticePrefs{Title: true, AllFolders: true}); err != nil {
		t.Fatal(err)
	}
	a := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
	if a["zimbraPrefMailToasterEnabled"] != "FALSE" || a["zimbraPrefMailFlashTitle"] != "TRUE" || a["zimbraPrefMailSoundsEnabled"] != "FALSE" ||
		a["zimbraPrefShowAllNewMailNotifications"] != "TRUE" {
		t.Errorf("%v", a)
	}
	n, err := s.InboxUnread(ctxSession)
	body := f.last("GetFolder").Body
	if err != nil || n != 0 || body["depth"] != float64(0) || body["folder"].(map[string]any)["l"] != "2" {
		t.Errorf("%v %d %v", err, n, body)
	}
}

// The notice by message: the feature, both preferences and the account's addresses in one GetInfo;
// both preferences written together.
func TestMailNotice(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"GetInfo": fixed(map[string]any{"name": "camille@exemple.fr",
			"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureNewMailNotificationEnabled": "TRUE", "zimbraMailAlias": []any{"c@exemple.fr"}}},
			"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefNewMailNotificationEnabled": "TRUE", "zimbraPrefNewMailNotificationAddress": " moi@ailleurs.test "}}}),
		"ModifyPrefs": fixed(map[string]any{}),
	})
	n, err := s.MailNotice(ctxSession)
	if err != nil || !n.Offered || !n.Enabled || n.Address != "moi@ailleurs.test" || strings.Join(n.Own, ",") != "camille@exemple.fr,c@exemple.fr" {
		t.Fatalf("%+v %v", n, err)
	}
	if b := f.last("GetInfo").Body; b["sections"] != "attrs,prefs" {
		t.Errorf("GetInfo : %v", b)
	}
	if err := s.WriteMailNotice(ctxSession, false, "moi@ailleurs.test"); err != nil {
		t.Fatal(err)
	}
	a := f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
	if a["zimbraPrefNewMailNotificationEnabled"] != "FALSE" || a["zimbraPrefNewMailNotificationAddress"] != "moi@ailleurs.test" || len(a) != 2 {
		t.Errorf("ModifyPrefs : %v", a)
	}
	f.responses["GetInfo"] = fixed(map[string]any{"name": "camille@exemple.fr"})
	if n, _ = s.MailNotice(ctxSession); n.Offered || n.Enabled {
		t.Errorf("sans attribut : %+v", n)
	}
	f.responses["GetInfo"] = fixed(map[string]any{"name": "camille@exemple.fr",
		"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureNewMailNotificationEnabled": "FALSE"}},
		"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefNewMailNotificationEnabled": "FALSE"}}})
	if n, _ = s.MailNotice(ctxSession); n.Offered || n.Enabled {
		t.Errorf("à faux : %+v", n)
	}
}

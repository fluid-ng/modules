// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

func TestExternalSettings(t *testing.T) {
	for _, c := range []struct {
		attrs map[string]any
		want  mail.ExternalSettings
	}{
		{map[string]any{}, mail.ExternalSettings{POP: true, IMAP: true}},
		{map[string]any{"zimbraFeaturePop3DataSourceEnabled": "FALSE"}, mail.ExternalSettings{IMAP: true}},
		{map[string]any{"zimbraFeatureImapDataSourceEnabled": "FALSE"}, mail.ExternalSettings{POP: true}},
		{map[string]any{"zimbraFeaturePop3DataSourceEnabled": "TRUE", "zimbraFeatureImapDataSourceEnabled": "FALSE"}, mail.ExternalSettings{POP: true}},
	} {
		s, f := mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": c.attrs}})})
		if got, err := s.ExternalSettings(ctxSession); err != nil || got != c.want {
			t.Errorf("%v : %+v %v", c.attrs, got, err)
		}
		if b := f.last("GetInfo").Body; b["sections"] != "attrs" {
			t.Errorf("GetInfo : %v", b)
		}
	}
}

// As ToXML.encodeDataSource writes them: the interval in milliseconds and only when set, the
// failure's date in seconds, its text as an element.
func TestExternalAccounts(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"GetDataSources": fixed(map[string]any{
		"pop3": []any{map[string]any{"id": "ds-a", "name": "Ancienne", "l": "2", "isEnabled": true, "importOnly": false, "leaveOnServer": false,
			"host": "pop.exemple.fr", "port": "110", "connectionType": "cleartext", "username": "camille", "pollingInterval": 600000,
			"failingSince": 1793865600, "lastError": []any{map[string]any{"_content": "Connexion refusée"}}}},
		"imap": map[string]any{"id": "ds-b", "name": "Bureau", "l": "300", "isEnabled": false, "importOnly": true,
			"host": "imap.exemple.fr", "port": 993, "connectionType": "ssl", "username": "c@exemple.fr"},
		"rss": []any{map[string]any{"id": "ds-c", "name": "Flux"}},
	})})
	l, err := s.ExternalAccounts(ctxSession)
	if err != nil || len(l) != 2 {
		t.Fatalf("%+v %v", l, err)
	}
	want := []mail.ExternalAccount{
		{ID: "ds-a", Name: "Ancienne", Kind: mail.ExternalPOP, Host: "pop.exemple.fr", Port: 110, Security: mail.SecurityClear, Username: "camille",
			Folder: "2", Enabled: true, Interval: 10 * time.Minute, LastError: "Connexion refusée", FailingSince: time.Unix(1793865600, 0)},
		{ID: "ds-b", Name: "Bureau", Kind: mail.ExternalIMAP, Host: "imap.exemple.fr", Port: 993, Security: mail.SecuritySSL, Username: "c@exemple.fr", Folder: "300"},
	}
	for i := range want {
		if l[i] != want[i] {
			t.Errorf("%d :\n%+v\n%+v", i, l[i], want[i])
		}
	}
	if b := f.last("GetDataSources").Body; b["_jsns"] != nsMail {
		t.Errorf("GetDataSources : %v", b)
	}
	// IMAP in both directions: importOnly off.
	s, _ = mount(t, map[string]func(map[string]any) any{"GetDataSources": fixed(map[string]any{"imap": []any{map[string]any{"id": "x", "importOnly": false}}})})
	if l, _ := s.ExternalAccounts(ctxSession); len(l) != 1 || !l[0].TwoWay {
		t.Errorf("deux sens : %+v", l)
	}
}

// The test carries what was typed, and never an identifier: with one, the server would take the
// stored password, and send it wherever the request says.
func TestTestExternal(t *testing.T) {
	answer := map[string]any{"pop3": map[string]any{"success": true}}
	s, f := mount(t, map[string]func(map[string]any) any{"TestDataSource": func(map[string]any) any { return answer }})
	a := mail.ExternalAccount{ID: "ds-a", Name: "Ancienne", Kind: mail.ExternalPOP, Host: "pop.exemple.fr", Port: 995, Security: mail.SecuritySSL,
		Username: "camille", Folder: "2", Enabled: true, LeaveOnServer: true}
	if err := s.TestExternal(ctxSession, a, "secret"); err != nil {
		t.Fatal(err)
	}
	b := f.last("TestDataSource").Body
	if got := mustJSON(t, b["pop3"]); got != `{"connectionType":"ssl","host":"pop.exemple.fr","leaveOnServer":true,"password":"secret","port":"995","username":"camille"}` {
		t.Errorf("TestDataSource : %s", got)
	}
	if b["_jsns"] != nsMail || len(b) != 2 {
		t.Errorf("TestDataSource : %v", b)
	}
	for text, want := range map[string]error{
		"javax.net.ssl.SSLHandshakeException: PKIX path building failed": mail.ErrExternalTLS,
		"Unable to connect to mail server: STARTTLS failed":              mail.ErrExternalTLS,
		"Login failed: -ERR invalid user or password":                    mail.ErrExternalLogin,
		"AUTHENTICATE failed":                           mail.ErrExternalLogin,
		"java.net.ConnectException: Connection refused": mail.ErrExternalUnreachable,
		"java.net.UnknownHostException: pop.exemple.fr": mail.ErrExternalUnreachable,
		"Read timed out":                                mail.ErrExternalUnreachable,
		"mystère":                                       mail.ErrExternalFailed,
	} {
		answer = map[string]any{"pop3": []any{map[string]any{"success": false, "error": text}}}
		if err := s.TestExternal(ctxSession, a, "secret"); !errors.Is(err, want) {
			t.Errorf("%q : %v, attendu %v", text, err, want)
		}
	}
	// IMAP: the direction is sent, as at creation.
	a.Kind, a.TwoWay = mail.ExternalIMAP, false
	answer = map[string]any{"imap": map[string]any{"success": true}}
	if err := s.TestExternal(ctxSession, a, "secret"); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("TestDataSource").Body["imap"]); got != `{"connectionType":"ssl","host":"pop.exemple.fr","importOnly":true,"password":"secret","port":"995","username":"camille"}` {
		t.Errorf("TestDataSource imap : %s", got)
	}
	answer = map[string]any{}
	if err := s.TestExternal(ctxSession, a, "secret"); err == nil {
		t.Error("une réponse vide passe pour un succès")
	}
}

// Created in a new folder of the server's making (l=-1), and only with the known fields: no SMTP,
// OAuth, import class nor interval.
func TestSaveExternal(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{
		"CreateDataSource": fixed(map[string]any{"imap": []any{map[string]any{"id": "ds-new", "l": "301"}}}),
		"ModifyDataSource": fixed(map[string]any{}),
	})
	a := mail.ExternalAccount{Name: "Bureau", Kind: mail.ExternalIMAP, Host: "imap.exemple.fr", Port: 993, Security: mail.SecuritySSL,
		Username: "c@exemple.fr", Enabled: true, Interval: time.Minute, Folder: "2"}
	id, err := s.SaveExternal(ctxSession, a, "secret")
	if err != nil || id != "ds-new" {
		t.Fatalf("%q %v", id, err)
	}
	if got := mustJSON(t, f.last("CreateDataSource").Body["imap"]); got != `{"connectionType":"ssl","host":"imap.exemple.fr","importOnly":true,"isEnabled":true,"l":"-1","name":"Bureau","password":"secret","port":"993","username":"c@exemple.fr"}` {
		t.Errorf("CreateDataSource : %s", got)
	}
	a.TwoWay = true
	if _, err := s.SaveExternal(ctxSession, a, "secret"); err != nil {
		t.Fatal(err)
	}
	if got := f.last("CreateDataSource").Body["imap"].(map[string]any)["importOnly"]; got != false {
		t.Errorf("deux sens : importOnly %v", got)
	}
	// A change: its identifier, no folder nor direction, and no password when none was typed.
	a.ID, a.Name = "ds-b", "Bureau 2"
	if id, err := s.SaveExternal(ctxSession, a, ""); err != nil || id != "ds-b" {
		t.Fatalf("%q %v", id, err)
	}
	if got := mustJSON(t, f.last("ModifyDataSource").Body["imap"]); got != `{"connectionType":"ssl","host":"imap.exemple.fr","id":"ds-b","isEnabled":true,"name":"Bureau 2","port":"993","username":"c@exemple.fr"}` {
		t.Errorf("ModifyDataSource : %s", got)
	}
	p := mail.ExternalAccount{ID: "ds-a", Name: "Ancienne", Kind: mail.ExternalPOP, Host: "pop.exemple.fr", Port: 995, Security: mail.SecurityStartTLS, Username: "camille"}
	if _, err := s.SaveExternal(ctxSession, p, "neuf"); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("ModifyDataSource").Body["pop3"]); got != `{"connectionType":"tls","host":"pop.exemple.fr","id":"ds-a","isEnabled":false,"leaveOnServer":false,"name":"Ancienne","password":"neuf","port":"995","username":"camille"}` {
		t.Errorf("ModifyDataSource pop3 : %s", got)
	}
	for code, want := range map[string]error{"account.TOO_MANY_DATA_SOURCES": mail.ErrTooManyExternal, "account.DATA_SOURCE_EXISTS": mail.ErrExistsAlready} {
		s, _ := mount(t, map[string]func(map[string]any) any{"CreateDataSource": fixed(namedFault{code, "refusé"})})
		if _, err := s.SaveExternal(ctxSession, mail.ExternalAccount{Name: "x", Kind: mail.ExternalPOP}, "p"); !errors.Is(err, want) {
			t.Errorf("%s : %v", code, err)
		}
	}
}

func TestDeleteAndImportExternal(t *testing.T) {
	sources := fixed(map[string]any{"pop3": []any{map[string]any{"id": "ds-a"}}, "imap": []any{map[string]any{"id": "ds-b"}}})
	s, f := mount(t, map[string]func(map[string]any) any{"GetDataSources": sources, "DeleteDataSource": fixed(map[string]any{}),
		"ImportData": fixed(map[string]any{}), "GetImportStatus": fixed(map[string]any{
			"pop3": []any{map[string]any{"id": "ds-a", "isRunning": false, "success": false, "error": "Login failed"}},
			"imap": []any{map[string]any{"id": "ds-b", "isRunning": true}, map[string]any{"id": "ds-c", "success": true, "error": "ignorée"}}})})
	if err := s.DeleteExternal(ctxSession, "ds-b"); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("DeleteDataSource").Body); got != `{"_jsns":"urn:zimbraMail","imap":{"id":"ds-b"}}` {
		t.Errorf("DeleteDataSource : %s", got)
	}
	if err := s.ImportExternal(ctxSession, "ds-a"); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("ImportData").Body); got != `{"_jsns":"urn:zimbraMail","pop3":{"id":"ds-a"}}` {
		t.Errorf("ImportData : %s", got)
	}
	if err := s.ImportExternal(ctxSession, "ds-z"); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("source inconnue : %v", err)
	}
	if st, err := s.ImportStatus(ctxSession, "ds-a"); err != nil || st.Running || st.Success || !errors.Is(st.Failure, mail.ErrExternalLogin) {
		t.Errorf("ds-a : %+v %v", st, err)
	}
	if st, err := s.ImportStatus(ctxSession, "ds-b"); err != nil || !st.Running || st.Failure != nil {
		t.Errorf("ds-b : %+v %v", st, err)
	}
	if st, err := s.ImportStatus(ctxSession, "ds-c"); err != nil || !st.Success || st.Failure != nil {
		t.Errorf("ds-c : %+v %v", st, err)
	}
	if st, err := s.ImportStatus(ctxSession, "ds-z"); err != nil || st != (mail.ImportStatus{}) {
		t.Errorf("ds-z : %+v %v", st, err)
	}
}

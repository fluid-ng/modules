// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The page nginx puts in the place of a SOAP answer, as seen on a real refusal.
const nginxPage = "<html>\r\n<head><title>500 Internal Server Error</title></head>\r\n" +
	"<body>\r\n<center><h1>500 Internal Server Error</h1></center>\r\n" +
	"<hr><center>nginx</center>\r\n</body>\r\n</html>\r\n"

// A draft or a sending that Zimbra answers with an HTML page leaves a journal line that says the
// operation, the HTTP code and the start of the body, cleaned: no markup, no line breaks, bounded,
// and nothing of the message.
func TestUnreadableAnswerKeepsItsStart(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(nginxPage))
	}))
	defer srv.Close()
	s := New(NewClient(srv.URL))
	red := &mail.Compose{To: []mail.Address{{Email: "claire@exemple.fr"}}, Subject: "SUJET-A-NE-PAS-JOURNALISER", Text: "CORPS-A-NE-PAS-JOURNALISER"}

	_, errSave := s.Save(ctxSession, red)
	errSend := s.Send(ctxSession, red)
	for _, c := range []struct {
		name string
		err  error
		op   string
	}{{"brouillon", errSave, "SaveDraftRequest"}, {"envoi", errSend, "SendMsgRequest"}} {
		if c.err == nil {
			t.Fatalf("%s : une page HTML n'est pas une réponse", c.name)
		}
		got := c.err.Error()
		for _, want := range []string{c.op, "HTTP 500", "500 Internal Server Error nginx"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s : %q manque dans %q", c.name, want, got)
			}
		}
		if strings.ContainsAny(got, "\r\n") || strings.Contains(got, "<html") || strings.Contains(got, "</") || strings.Contains(got, "NE-PAS-JOURNALISER") {
			t.Errorf("%s : balises, sauts de ligne ou contenu du message dans %q", c.name, got)
		}
	}
	if len(asked) != 2 {
		t.Errorf("deux appels attendus : %v", asked)
	}
}

// The start kept is short, and cut on a character: « a » then « € » (three bytes) puts the limit
// inside the sign, so a cut by bytes would leave a broken character, written as \x in the error.
func TestUnreadableAnswerStartIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(strings.Repeat("a", answerStartMax-1) + "€€€ fin"))
	}))
	defer srv.Close()
	err := NewClient(srv.URL).Call(ctxSession, "jeton", "SendMsg", map[string]any{}, nil)
	if err == nil {
		t.Fatal("une réponse sans enveloppe est une erreur")
	}
	got := err.Error()
	if !strings.Contains(got, strings.Repeat("a", answerStartMax-1)+`"`) || strings.Contains(got, "€") || strings.Contains(got, `\x`) || !utf8.ValidString(got) {
		t.Errorf("début non borné, ou coupé au milieu d'un caractère : %q", got)
	}
}

// A body that starts like JSON is data, a SOAP envelope cut short with the message in it: it says
// nothing of why, and stays out of the journal.
func TestUnreadableJSONStartStaysOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"Body":{"SendMsgResponse":{"m":[{"su":"SUJET-A-NE-PAS-JOURNALISER"`))
	}))
	defer srv.Close()
	err := NewClient(srv.URL).Call(ctxSession, "jeton", "SendMsg", map[string]any{}, nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") || strings.Contains(err.Error(), "NE-PAS-JOURNALISER") || strings.Contains(err.Error(), "début de la réponse") || strings.Contains(err.Error(), "start of the response") {
		t.Errorf("le début d'un corps JSON est entré dans l'erreur : %v", err)
	}
}

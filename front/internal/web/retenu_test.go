// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// holder is a source that holds what it sends: it keeps what it was given, and gives back what it is asked.
type holder struct {
	*recording
	window  time.Duration
	held    *mail.Compose
	heldFor time.Duration
	token   string
	back    string
	backErr error
}

func (h *holder) UndoWindow(context.Context) time.Duration { return h.window }
func (h *holder) SendHeld(_ context.Context, r *mail.Compose, hold time.Duration) (string, error) {
	c := *r
	h.held, h.heldFor = &c, hold
	return h.token, nil
}
func (h *holder) CancelSend(_ context.Context, token string) (string, error) {
	if token != h.token {
		return "", mail.ErrNotFound
	}
	return h.back, h.backErr
}

var heldForm = url.Values{"a": {"julien.roux@exemple.fr|Julien Roux"}, "objet": {"Vu"}, "texte": {"Vu."}, "format": {"texte"}}

// A page that asks for it has its message held by the source: nothing goes by the browser's delay, the answer names what takes it
// back and for how long. Without the asking, or with the archiving or a proposal to follow, it is sent as it always was.
func TestAMessageIsHeldByTheSourceWhenThePageAsks(t *testing.T) {
	st := &holder{recording: newRecording(), window: 10 * time.Second, token: "sub1"}
	h := serverWith(t, st)
	form := url.Values{}
	for k, v := range heldForm {
		form[k] = v
	}
	form.Set("retenu", "1")
	res, _ := sendForm(t, h, "/ng/redaction/envoyer", form)
	if res.StatusCode != http.StatusNoContent || res.Header.Get("X-Undo") != "sub1" || res.Header.Get("X-Undo-Delay") != "10" ||
		st.held == nil || st.heldFor != 10*time.Second || st.sent != nil {
		t.Fatalf("held: %d %q %q, held %v, sent %v", res.StatusCode, res.Header.Get("X-Undo"), res.Header.Get("X-Undo-Delay"), st.held != nil, st.sent != nil)
	}
	for name, extra := range map[string]url.Values{"not asked": {"retenu": {"0"}}, "archiving": {"retenu": {"1"}, "archiver": {"1"}, "origine": {"1"}, "rt": {"r"}},
		"a proposal": {"retenu": {"1"}, "proposition": {"3"}}} {
		st.held, st.sent = nil, nil
		f := url.Values{}
		for k, v := range heldForm {
			f[k] = v
		}
		for k, v := range extra {
			f[k] = v
		}
		res, _ := sendForm(t, h, "/ng/redaction/envoyer", f)
		if res.Header.Get("X-Undo") != "" || st.held != nil {
			t.Errorf("%s: held (%d)", name, res.StatusCode)
		}
	}
	// A source that holds nothing sends as it always did.
	st.window, st.held, st.sent = 0, nil, nil
	if res, _ := sendForm(t, h, "/ng/redaction/envoyer", form); res.Header.Get("X-Undo") != "" || st.held != nil || st.sent == nil {
		t.Errorf("a source that holds none: %d", res.StatusCode)
	}
}

// The composer says how long the source holds a message, so that it sends at once, and says nothing for a source that holds none.
func TestTheComposerKnowsWhetherTheSourceHolds(t *testing.T) {
	for window, want := range map[time.Duration]bool{10 * time.Second: true, 0: false} {
		h := serverWith(t, &holder{recording: newRecording(), window: window})
		_, body := get(t, h, "/ng/nouveau", map[string]string{"HX-Request": "true"})
		if has := strings.Contains(body, `data-retenu="10"`); has != want {
			t.Errorf("window %v: data-retenu %v", window, has)
		}
	}
}

// Taken back, the message returns to its draft, which the composer takes as its own; once released, the sentence says so, as a 422.
func TestTakingAMessageBack(t *testing.T) {
	st := &holder{recording: newRecording(), window: 10 * time.Second, token: "sub1", back: "d7"}
	h := serverWith(t, st)
	res, body := sendForm(t, h, "/ng/redaction/annuler", url.Values{"undo": {"sub1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `"id":"d7"`) {
		t.Errorf("taken back: %d %s", res.StatusCode, body)
	}
	st.backErr = mail.Say(i18n.New("The message has already left: it can no longer be taken back."))
	res, body = sendForm(t, h, "/ng/redaction/annuler", url.Values{"undo": {"sub1"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "déjà parti") {
		t.Errorf("released: %d %s", res.StatusCode, body)
	}
	if res, _ := sendForm(t, h, "/ng/redaction/annuler", url.Values{"undo": {"other"}}); res.StatusCode != http.StatusNotFound {
		t.Errorf("a token that is none: %d", res.StatusCode)
	}
	// A source that holds nothing has nothing to take back.
	plain := serverWith(t, newRecording())
	if res, _ := sendForm(t, plain, "/ng/redaction/annuler", url.Values{"undo": {"sub1"}}); res.StatusCode != http.StatusNotImplemented {
		t.Errorf("a source that holds none: %d", res.StatusCode)
	}
}

// The quick reply is held by the source as the composer's message is: it goes at once, and the browser can be closed during the
// delay without losing it. The form says so only when the source holds; the archiving keeps the browser's delay.
func TestTheQuickReplyIsHeldByTheSource(t *testing.T) {
	st := &holder{recording: newRecording(), window: 10 * time.Second, token: "sub2"}
	h := serverWith(t, st)
	form := url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Merci."}, "retenu": {"1"}}
	res, _ := sendForm(t, h, "/ng/redaction/rapide", form)
	if res.StatusCode != http.StatusNoContent || res.Header.Get("X-Undo") != "sub2" || res.Header.Get("X-Undo-Delay") != "10" || st.held == nil || st.sent != nil {
		t.Fatalf("held: %d %q, held %v, sent %v", res.StatusCode, res.Header.Get("X-Undo"), st.held != nil, st.sent != nil)
	}
	if !strings.Contains(st.held.Text, "Merci.") || st.held.ReplyType != "r" || st.held.Origin != "33" || st.held.ID != "" {
		t.Errorf("what was held: %+v", st.held)
	}
	// Taken back, the reply is in a draft the form names: sent again, it replaces it.
	st.held, st.sent = nil, nil
	again := url.Values{"m": {"33"}, "type": {"r"}, "texte": {"Merci."}, "retenu": {"1"}, "id": {"d7"}}
	if res, _ := sendForm(t, h, "/ng/redaction/rapide", again); res.StatusCode != http.StatusNoContent || st.held == nil || st.held.ID != "d7" {
		t.Errorf("sent again: %d, held %+v", res.StatusCode, st.held)
	}
	st.held, st.sent = nil, nil
	form.Set("archiver", "1")
	if res, _ := sendForm(t, h, "/ng/redaction/rapide", form); res.Header.Get("X-Undo") != "" || st.held != nil {
		t.Errorf("with the archiving: held (%d)", res.StatusCode)
	}
	// The page says whether the source holds, on the quick reply's form.
	for window, want := range map[time.Duration]bool{10 * time.Second: true, 0: false} {
		page := serverWith(t, &holder{recording: newRecording(), window: window})
		_, body := get(t, page, "/ng/d/2/m/3", nil)
		if has := strings.Contains(body, `data-envoi="rapide" method="post" action="/ng/redaction/rapide" data-retenu="10"`); has != want {
			t.Errorf("window %v: data-retenu on the quick reply %v", window, has)
		}
	}
}

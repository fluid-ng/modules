// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// While the mail server is cut (an update, a few minutes), what a person asked for is answered « unavailable, try again »,
// not as a failure of the page: 503 with a Retry-After, in words that say to wait.
func TestACutMailServerIsAnsweredUnavailableWithAdviceToWait(t *testing.T) {
	var journal bytes.Buffer
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(&journal, nil)))
	if err != nil {
		t.Fatal(err)
	}
	fr, _ := i18n.Lookup("fr")
	cut := i18n.Errorf("%w (connection refused)", mail.ErrUnreached)
	for name, headers := range map[string]map[string]string{"whole page": nil, "interface request": {"HX-Request": "true"}} {
		req := httptest.NewRequest(http.MethodGet, "/ng/", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		s.failure(w, req, cut)
		body, _ := io.ReadAll(w.Result().Body)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: code %d, want 503", name, w.Code)
		}
		if got := journal.String(); !strings.Contains(got, "code=503") || !strings.Contains(got, "path=/ng/") || !strings.Contains(got, "connection refused") {
			t.Errorf("%s: the cause is not in the log: %q", name, got)
		}
		journal.Reset()
		if w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: no Retry-After", name)
		}
		if want := fr.T("The mail server does not answer. Try again in a moment."); !strings.Contains(string(body), want) {
			t.Errorf("%s: the answer does not say to wait: %.200s", name, body)
		}
	}
}

// A draft that could not be written during a cut is written again by itself, without a keystroke: the person who waited
// for the mail server to come back finds « Draft saved », not « Draft not saved » for ever.
func TestADraftNotSavedIsTriedAgainByItself(t *testing.T) {
	js, err := os.ReadFile("static/redaction.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	i := strings.Index(src, "function write(withAttachments)")
	if i < 0 {
		t.Fatal("write() not found")
	}
	end := strings.Index(src[i:], "// « Cancel the scheduled sending »")
	if end < 0 {
		t.Fatal("end of write() not found")
	}
	if !strings.Contains(src[i:i+end], "retrySoon(") {
		t.Error("write() leaves a failed draft as it is: no retry of its own")
	}
}

// An address the mail server suspends (its filter of failed sign-ins) is told to wait a long while, not « a moment »: the suspension is not
// a cut, though it counts as an unreached server for the calls that never left.
func TestASuspendedAddressIsToldToWaitLong(t *testing.T) {
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	fr, _ := i18n.Lookup("fr")
	w := httptest.NewRecorder()
	s.failure(w, httptest.NewRequest(http.MethodGet, "/ng/", nil), mail.ErrAddressSuspended)
	body, _ := io.ReadAll(w.Result().Body)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "" {
		t.Errorf("code %d, Retry-After %q: want 503 and no advice to retry soon", w.Code, w.Header().Get("Retry-After"))
	}
	if want := fr.T(addressSuspended); !strings.Contains(string(body), "<title>"+want) {
		t.Errorf("the answer does not say to wait long: %.300s", body)
	}
}

// A draft refused because the sign-in ended (401, or a redirect to the sign-in page) is said, and not tried again.
func TestADraftRefusedForAnEndedSignInIsSaidAndNotTriedAgain(t *testing.T) {
	js, err := os.ReadFile("static/redaction.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	i := strings.Index(src, "function write(withAttachments)")
	end := strings.Index(src[i:], "// « Cancel the scheduled sending »")
	if i < 0 || end < 0 {
		t.Fatal("write() not found")
	}
	body := src[i : i+end]
	j := strings.Index(body, "r.status === 401 || r.redirected")
	if j < 0 {
		t.Fatal("write() does not look at a sign-in that ended")
	}
	if rest := body[j:]; strings.Index(rest, "retrySoon(") >= 0 && strings.Index(rest, "retrySoon(") < strings.Index(rest, "return false") {
		t.Error("an ended sign-in is tried again")
	}
}

// An automatic save leaves the files out and clears "modified": closing the panel must still join them.
func TestClosingADraftJoinsTheFilesAnAutomaticSaveLeftOut(t *testing.T) {
	js, err := os.ReadFile("static/redaction.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	i := strings.Index(src, "function closeIt()")
	if i < 0 {
		t.Fatal("closeIt() not found")
	}
	body := src[i:]
	if end := strings.Index(body, "\n  }\n"); end >= 0 {
		body = body[:end]
	}
	if !strings.Contains(body, "!modified && !hasUnjoined(form)") {
		t.Error("closing a panel that is not modified skips the files still to join")
	}
	if strings.Index(body, "modified = true") > strings.Index(body, "save(true)") || !strings.Contains(body, "modified = true") {
		t.Error("closing does not mark the draft modified before saving with the files")
	}
}

// What an automatic save leaves out is said, and leaving the page is not silent either.
func TestAFileNotYetSavedWithTheDraftIsSaidAndWarnedAbout(t *testing.T) {
	js, err := os.ReadFile("static/redaction.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, want := range []string{
		"Draft saved at %s; the attachments are not saved yet",
		"window.addEventListener('beforeunload'",
		"sendingPending || !form || !(hasUnjoined(form) || sendsInProgress > 0)",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("redaction.js lacks %q", want)
		}
	}
}

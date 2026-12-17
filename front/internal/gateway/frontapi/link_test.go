// SPDX-License-Identifier: AGPL-3.0-or-later

package frontapi

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
)

func linkBody(session, id string) map[string]string {
	return map[string]string{"session": session, "client": "198.51.100.7", "id": id}
}

// A link of the tools opens, for the session's account, to the message's identifier in the account;
// the browser's address goes on to mailboxd. Nothing is written: not the audit log, not the link,
// not the message.
func TestLink(t *testing.T) {
	f := newFixture(t, nil)
	link := f.ids.Seal(opaque.Message, "acc-a", "257")
	w := f.post(PathLink, linkBody(sessA, link))
	if w.Code != http.StatusOK || w.Body.String() != `{"message":"257"}`+"\n" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	calls := f.mail.asked()
	if len(calls) != 1 || calls[0].name != "GetInfo" || calls[0].token != sessA || calls[0].ip != "198.51.100.7" {
		t.Errorf("%+v", calls)
	}
	if trail, err := os.ReadFile(f.trail); err == nil && len(trail) > 0 {
		t.Errorf("audit log written: %s", trail)
	}
	for _, said := range []string{link, "257"} {
		if strings.Contains(f.logs.String(), said) {
			t.Errorf("%q in the log", said)
		}
	}
	// The longest identifier opens: the bound is the opaque package's.
	long := strings.Repeat("9", opaque.MaxCoreID)
	link = f.ids.Seal(opaque.Message, "acc-a", long)
	if len(link) != MaxLink {
		t.Fatalf("%d, MaxLink %d", len(link), MaxLink)
	}
	if w := f.post(PathLink, linkBody(sessA, link)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), long) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// A link that does not open for the session's account answers link_not_found, the same whatever
// the reason, after mailboxd named the account; a request that cannot be a link is invalid, and
// mailboxd is not asked.
func TestLinkRefused(t *testing.T) {
	f := newFixture(t, nil)
	link := f.ids.Seal(opaque.Message, "acc-a", "257")
	other, err := opaque.New([]byte(strings.Repeat("o", opaque.KeySize)))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		session, id string
		status      int
		code        string
		asked       int
	}{
		"another account":      {sessB, link, http.StatusNotFound, CodeLinkNotFound, 1},
		"another installation": {sessA, other.Seal(opaque.Message, "acc-a", "257"), http.StatusNotFound, CodeLinkNotFound, 1},
		"forged":               {sessA, "msg_" + strings.Repeat("A", 40), http.StatusNotFound, CodeLinkNotFound, 1},
		"cut":                  {sessA, link[:len(link)-1], http.StatusNotFound, CodeLinkNotFound, 1},
		"a conversation":       {sessA, "msg_" + strings.TrimPrefix(f.ids.Seal(opaque.Thread, "acc-a", "257"), "thr_"), http.StatusNotFound, CodeLinkNotFound, 1},
		"session refused":      {"0_unknown", link, http.StatusUnauthorized, CodeSessionRefused, 1},
		"another kind":         {sessA, f.ids.Seal(opaque.Folder, "acc-a", "2"), http.StatusBadRequest, CodeInvalid, 0},
		"no identifier":        {sessA, "", http.StatusBadRequest, CodeInvalid, 0},
		"too long":             {sessA, link + strings.Repeat("A", MaxLink-len(link)+1), http.StatusBadRequest, CodeInvalid, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f.mail.mu.Lock()
			f.mail.calls = nil
			f.mail.mu.Unlock()
			w := f.post(PathLink, linkBody(c.session, c.id))
			if w.Code != c.status || !strings.Contains(w.Body.String(), `"error":"`+c.code+`"`) {
				t.Errorf("%d %s", w.Code, w.Body)
			}
			if strings.Contains(w.Body.String(), "257") {
				t.Errorf("the message in a refusal: %s", w.Body)
			}
			if got := len(f.mail.asked()); got != c.asked {
				t.Errorf("mailboxd asked %d times", got)
			}
		})
	}
	if w := f.do(http.MethodGet, PathLink, ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
	if w := f.do(http.MethodPost, PathLink, `{"session":"`+sessA+`","client":"198.51.100.7","id":"`+link+`","account":"acc-b"}`); w.Code != http.StatusBadRequest {
		t.Errorf("an unknown field: %d", w.Code)
	}
	if trail, err := os.ReadFile(f.trail); err == nil && len(trail) > 0 {
		t.Errorf("audit log written: %s", trail)
	}
	if strings.Contains(f.logs.String(), link) {
		t.Error("the link in the log")
	}
}

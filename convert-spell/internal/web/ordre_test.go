// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var messageLink = regexp.MustCompile(`/msg/(\d+)`)

// shownOrder gives the messages of the reading pane in the order shown, and where the quick reply
// sits: « haut » above them, « bas » below.
func shownOrder(body string) ([]string, string) {
	var ids []string
	for _, chunk := range strings.Split(body, `<details class="msg`)[1:] {
		if m := messageLink.FindStringSubmatch(chunk); m != nil {
			ids = append(ids, m[1])
		}
	}
	reply, msgs := strings.Index(body, `class="rapide"`), strings.Index(body, `<div class="msgs">`)
	switch {
	case reply < 0 || msgs < 0:
		return ids, ""
	case reply < msgs:
		return ids, "haut"
	}
	return ids, "bas"
}

// A conversation shows its most recent message first, the quick reply above, as the server's
// default and Classic do; « ancien » shows it as it was written, the reply below.
func TestConversationOrder(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/d/2/m/3", nil)
	if ids, reply := shownOrder(body); strings.Join(ids, ",") != "33,32,31" || reply != "haut" {
		t.Errorf("par défaut : %v, réponse %s", ids, reply)
	}
	_, body = submit(t, h, http.MethodGet, "/ng/d/2/m/3", map[string]string{cookieOrder: "ancien"}, nil, nil)
	if ids, reply := shownOrder(body); strings.Join(ids, ",") != "31,32,33" || reply != "bas" {
		t.Errorf("ancien : %v, réponse %s", ids, reply)
	}
	// The reply goes to the most recent, whatever the order.
	if !strings.Contains(body, `<input type="hidden" name="m" value="33">`) {
		t.Error("la réponse rapide ne vise pas le plus récent")
	}
}

// Réglages › Général › Conversations: written for Classic too, kept in the cookie, refused unknown.
func TestConversationOrderSetting(t *testing.T) {
	account, h := serverAccount(t)
	if _, page := get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `name="ordre" value="recent" checked`) {
		t.Fatal("carte absente, ou sans le défaut du serveur")
	}
	res, _ := settingsPost(t, h, "ordre", url.Values{"ordre": {"ancien"}})
	info, _ := account.Info(t.Context())
	if c, _ := cookieOf(res, cookieOrder); res.StatusCode != http.StatusSeeOther || c != "ancien" || info.NewestFirst {
		t.Errorf("enregistrement : %d, cookie %q, %+v", res.StatusCode, c, info.NewestFirst)
	}
	if _, page := get(t, h, "/ng/reglages/general", nil); !strings.Contains(page, `name="ordre" value="ancien" checked`) {
		t.Error("relu sans le choix enregistré")
	}
	if res, _ = settingsPost(t, h, "ordre", url.Values{"ordre": {"dateAsc"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("choix inconnu : %d", res.StatusCode)
	}
	if info, _ = account.Info(t.Context()); info.NewestFirst {
		t.Error("un refus a écrit")
	}
}

// A session opened before the order was kept reads it once, then keeps it; the order read applies
// to that very page.
func TestConversationOrderReadOnce(t *testing.T) {
	account, h := serverAccount(t)
	if err := account.WriteNewestFirst(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	res, body := submit(t, h, http.MethodGet, "/ng/d/2/m/3", map[string]string{cookieView: "conversation", cookieAfter: "next"}, nil, nil)
	if c, _ := cookieOf(res, cookieOrder); c != "ancien" {
		t.Errorf("cookie : %q", c)
	}
	if ids, _ := shownOrder(body); strings.Join(ids, ",") != "31,32,33" {
		t.Errorf("dès cette page : %v", ids)
	}
}

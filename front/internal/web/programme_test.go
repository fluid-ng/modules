// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A draft the server sends later says so when it is read, and a draft saved again without a time
// no longer does.
func TestScheduledDraftIsSaid(t *testing.T) {
	_, h := serverAccount(t)
	draft := func(form url.Values) string {
		res, body := sendForm(t, h, "/ng/redaction/brouillon", form)
		var out map[string]string
		if res.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatalf("brouillon : %d %s", res.StatusCode, body)
		}
		return out["id"]
	}
	const notice = "Ce message doit partir le"
	plain := draft(url.Values{"objet": {"Libre"}, "format": {"html"}, "corps": {"<p>Pas de date</p>"}})
	if _, page := get(t, h, "/ng/d/6/m/"+plain, nil); strings.Contains(page, notice) {
		t.Error("un brouillon ordinaire n'est pas programmé")
	}
	at := time.Now().Add(48 * time.Hour)
	id := draft(url.Values{"objet": {"Programmé"}, "format": {"html"}, "corps": {"<p>Demain</p>"}, "quand": {at.Format("2006-01-02T15:04")}})
	_, page := get(t, h, "/ng/d/6/m/"+id, nil)
	if !strings.Contains(page, notice) || !strings.Contains(page, "Reprendre ce brouillon") || !strings.Contains(page, "Annuler la programmation") ||
		!strings.Contains(page, "/ng/nouveau?type=brouillon&m="+id+"&annuler=1") {
		i := max(strings.Index(page, notice), 0)
		t.Errorf("brouillon programmé : %.500s", page[i:])
	}
	// The button opens the draft marked for an immediate save; resuming it does not.
	own := map[string]string{"Cookie": cookieCSRF + "=" + tokenTest, "X-CSRF-Token": tokenTest}
	if _, form := get(t, h, "/ng/nouveau?type=brouillon&m="+id+"&annuler=1", own); !strings.Contains(form, "data-annuler-programmation") {
		t.Error("l'annulation ouvre le brouillon avec l'enregistrement immédiat")
	}
	// A link followed from elsewhere carries no token: nothing is written.
	for _, headers := range []map[string]string{nil, {"Cookie": cookieCSRF + "=" + tokenTest}, {"Cookie": cookieCSRF + "=" + tokenTest, "X-CSRF-Token": "autre"},
		{"Cookie": cookieCSRF + "=" + tokenTest, "X-CSRF-Token": tokenTest, "Sec-Fetch-Site": "cross-site"}} {
		if _, form := get(t, h, "/ng/nouveau?type=brouillon&m="+id+"&annuler=1", headers); strings.Contains(form, "data-annuler-programmation") {
			t.Errorf("sans le jeton de la séance : %v", headers)
		}
	}
	if _, form := get(t, h, "/ng/nouveau?type=brouillon&m="+id, nil); strings.Contains(form, "data-annuler-programmation") {
		t.Error("reprendre le brouillon n'annule rien")
	}
	// Saved again without a time: the sending is cancelled.
	draft(url.Values{"id": {id}, "objet": {"Programmé"}, "format": {"html"}, "corps": {"<p>Demain</p>"}})
	if _, page = get(t, h, "/ng/d/6/m/"+id, nil); strings.Contains(page, notice) {
		t.Error("enregistré sans heure, il n'est plus programmé")
	}
}

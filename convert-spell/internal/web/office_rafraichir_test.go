// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/office"
)

const editorConfigPath = "/ng/fichiers/d/16/f/f3/editer/config"

// The editor's page asks for a new configuration when Document Server wants one
// (onRequestRefreshFile): signed as the page's, under the key of the session still open, or a new
// one once it is closed.
func TestEditorConfigRefresh(t *testing.T) {
	a := openInEditor(t)
	script := map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "empty"}
	keyOf := func() string {
		t.Helper()
		res, body := get(t, a.h, editorConfigPath, script)
		var c struct {
			Document struct {
				Key string `json:"key"`
				URL string `json:"url"`
			} `json:"document"`
			Token string `json:"token"`
		}
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/json" || json.Unmarshal([]byte(body), &c) != nil ||
			c.Token == "" || !strings.HasPrefix(c.Document.URL, "http://front.test/ng/") {
			t.Fatalf("%d %s : %.200s", res.StatusCode, res.Header.Get("Content-Type"), body)
		}
		return c.Document.Key
	}
	if k := keyOf(); k != a.key {
		t.Errorf("à l'ouverture : %q, attendu %q", k, a.key)
	}
	a.save(office.StatusForceSave, "forcee-1")
	if k := keyOf(); k != a.key {
		t.Errorf("session ouverte : la clé reste, %q", k)
	}
	a.save(office.StatusReady, "finale")
	if k := keyOf(); k == a.key || k == "" {
		t.Errorf("session close : une nouvelle clé, %q", k)
	}
	if _, body := get(t, a.h, "/ng/fichiers/d/16/f/f3/editer", nil); !strings.Contains(body, `data-refresh="`+editorConfigPath+`"`) {
		t.Error("la page dit où demander la configuration")
	}
	// Only the page's script: another site, or a navigation, is refused.
	for _, h := range []map[string]string{{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Dest": "empty"}, {"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "document"}} {
		if res, body := get(t, a.h, editorConfigPath, h); res.StatusCode != http.StatusForbidden || strings.Contains(body, "token") {
			t.Errorf("%v : %d", h, res.StatusCode)
		}
	}
	// A browser that sends neither header is served, as elsewhere.
	if res, _ := get(t, a.h, editorConfigPath, nil); res.StatusCode != http.StatusOK {
		t.Errorf("sans en-têtes : %d", res.StatusCode)
	}
}

// A file the editor does not open has no configuration either.
func TestEditorConfigRefused(t *testing.T) {
	a := openInEditor(t)
	if res, _ := get(t, a.h, "/ng/fichiers/d/16/f/f4/editer/config", map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Dest": "empty"}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("%d", res.StatusCode)
	}
}

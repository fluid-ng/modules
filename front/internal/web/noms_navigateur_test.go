// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The names that only the browser, or the module itself, compares (the channel and the tag of the
// notifications, the lock, the placeholders of the HTML source, the sentinel font, the domain of the
// print that seals the images) carry the module's name, not the one it had before the renaming to
// Fluid-NG. Nothing else reads them: an open tab that keeps the old channel stops sharing it until the
// page is loaded again, and an address sealed before the update is sealed again on the next load.
func TestBrowserNamesAreFluidNg(t *testing.T) {
	files, err := filepath.Glob("static/*.js")
	if err != nil || len(files) == 0 {
		t.Fatalf("no script: %v", err)
	}
	all := ""
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "zcs-ng") {
			t.Errorf("%s still names the module as it was before the renaming", f)
		}
		all += string(b)
	}
	for _, want := range []string{"BroadcastChannel('fluid-ng-courrier')", "tag: 'fluid-ng-courrier'", "request('fluid-ng-avis'",
		"'cid:fluid-ng-source-'", "SENTINEL_FONT = 'fluid-ng-defaut'"} {
		if !strings.Contains(all, want) {
			t.Errorf("the scripts do not contain %s", want)
		}
	}
}

func TestSessionPrintDomain(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: cookieSession, Value: "jeton-x"})
	want := sha256.Sum256([]byte("fluid-ng image\x00" + "jeton-x"))
	if got := sessionPrint(r); string(got) != string(want[:]) {
		t.Errorf("sessionPrint is not bound with the domain \"fluid-ng image\"")
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

// The « Code source » link is on the sign-in page and in the help, at the binary's commit when
// it is known; the address is the operator's, but only an http or https one.
func TestSourceLink(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	signIn, err := New(&withSession{Store: demo.New(now)}, "/ng", quiet)
	if err != nil {
		t.Fatal(err)
	}
	help, err := New(demo.New(now), "/ng", quiet)
	if err != nil {
		t.Fatal(err)
	}
	page := func(s *Server, path string) string {
		t.Helper()
		res, body := submit(t, s.Handler(), http.MethodGet, path, nil, nil, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s : %d", path, res.StatusCode)
		}
		return body
	}

	// Without the option, the root of the public repository, whether the commit is known or not.
	head := `<a href="https://github.com/fluid-ng/modules">Code source</a>`
	if body := page(signIn, "/ng/connexion"); !strings.Contains(body, head) || !strings.Contains(body, "AGPL-3.0-or-later") {
		t.Error("connexion : lien par défaut absent")
	}

	commit := "0123456789abcdef0123456789abcdef01234567"
	for _, s := range []*Server{signIn, help} {
		if err := s.UseSource(DefaultSource, commit); err != nil {
			t.Fatal(err)
		}
	}
	at := `<a href="https://github.com/fluid-ng/modules">Code source</a>`
	for path, body := range map[string]string{"/ng/connexion": page(signIn, "/ng/connexion"), "/ng/reglages/aide": page(help, "/ng/reglages/aide")} {
		if !strings.Contains(body, at) || !strings.Contains(body, "<code>0123456789ab</code>") {
			t.Errorf("%s : lien au commit du binaire absent", path)
		}
	}

	// The operator's own address, as given, with the commit where it says {commit}.
	if err := signIn.UseSource("https://forge.exemple.fr/fluid-ng-front/commit/{commit}?vue=arbre", commit); err != nil {
		t.Fatal(err)
	}
	if body := page(signIn, "/ng/connexion"); !strings.Contains(body, `href="https://forge.exemple.fr/fluid-ng-front/commit/`+commit+`?vue=arbre"`) {
		t.Error("adresse de l'exploitant mal reprise")
	}

	for _, refused := range []string{"", "javascript:alert(1)", "//ailleurs.invalid/", "/code", "ftp://exemple.invalid/",
		"https://moi:secret@exemple.invalid/", "https://exemple.invalid/a b", "https:///chemin"} {
		if signIn.UseSource(refused, "") == nil {
			t.Errorf("adresse %q acceptée", refused)
		}
	}
	for _, refused := range []string{"ABCDEF0", "abc12", "abcdefg", "abc1234;x"} {
		if signIn.UseSource(DefaultSource, refused) == nil {
			t.Errorf("commit %q accepté", refused)
		}
	}

	// The commit the go command records, and none from a tree with changes.
	clean := []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: commit}, {Key: "vcs.modified", Value: "false"}}
	if got := commitOf(clean); got != commit {
		t.Errorf("arbre propre : %q", got)
	}
	if got := commitOf(append(clean, debug.BuildSetting{Key: "vcs.modified", Value: "true"})); got != "" {
		t.Errorf("arbre modifié : %q", got)
	}
	if got := commitOf(nil); got != "" {
		t.Errorf("sans relevé : %q", got)
	}
}

// What the package's status shows is the link the front serves.
func TestServedSource(t *testing.T) {
	got, err := ServedSource(DefaultSource, "0123456789abcdef")
	if err != nil || got != "https://github.com/fluid-ng/modules" {
		t.Errorf("%q, %v", got, err)
	}
	if _, err := ServedSource("javascript:alert(1)", ""); err == nil {
		t.Error("adresse refusée par le front, acceptée par -montrer-source")
	}
}

// The version the build gives is shown in the help, to a signed-in user, and not on the sign-in
// page; a value that is not a version stops the front at its start.
func TestVersionShown(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	signIn, err := New(&withSession{Store: demo.New(now)}, "/ng", quiet)
	if err != nil {
		t.Fatal(err)
	}
	help, err := New(demo.New(now), "/ng", quiet)
	if err != nil {
		t.Fatal(err)
	}
	shown := `Webmail Fluid-NG, version <strong>1.2.3</strong>`
	if _, body := submit(t, help.Handler(), http.MethodGet, "/ng/reglages/aide", nil, nil, nil); strings.Contains(body, "Webmail Fluid-NG, version") {
		t.Error("aide : une version montrée sans version donnée à la construction")
	}
	for _, s := range []*Server{signIn, help} {
		if err := s.UseVersion("1.2.3"); err != nil {
			t.Fatal(err)
		}
	}
	if res, body := submit(t, help.Handler(), http.MethodGet, "/ng/reglages/aide", nil, nil, nil); res.StatusCode != http.StatusOK || !strings.Contains(body, shown) {
		t.Errorf("aide : %d, version absente", res.StatusCode)
	}
	for _, path := range []string{"/ng/connexion", "/ng/reglages/aide"} {
		if _, body := submit(t, signIn.Handler(), http.MethodGet, path, nil, nil, nil); strings.Contains(body, "1.2.3") {
			t.Errorf("%s, sans session : la version est montrée", path)
		}
	}

	for _, ok := range []string{"1.2.3", "1.0.0", "1.2.3-zcsng1", "10.0.0.169", "1.2.3~rc1"} {
		if err := help.UseVersion(ok); err != nil {
			t.Errorf("version %q refusée : %v", ok, err)
		}
	}
	for _, refused := range []string{"v1.2.3", "0.3", "1.2.3 ", "<b>1.0.0</b>", "1", "1.0", "1.2.3-", "1.2.3.4.5"} {
		if help.UseVersion(refused) == nil {
			t.Errorf("version %q acceptée", refused)
		}
	}
}

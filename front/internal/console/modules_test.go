// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The modules page is reserved to global administrators: a delegated one is refused, and sees
// neither the probes nor the table.
func TestModulesReservedToGlobal(t *testing.T) {
	h := newHarness(t)
	h.signIn("domaine@filiale.test")
	res, body := h.get("/ngadmin/modules")
	if res.StatusCode != 403 {
		t.Fatalf("un administrateur délégué doit être refusé : %d", res.StatusCode)
	}
	if !strings.Contains(body, "réservé aux administrateurs globaux") {
		t.Errorf("le refus doit se lire : %.200q", body)
	}
	if strings.Contains(body, "<table") {
		t.Error("un délégué ne doit pas voir l'état des modules")
	}
}

// In demo, the exporter and the corrector are shown "écoute" (simulated), with the banner that says
// so; EAS, given the demo socket, shows "socket présent".
func TestModulesDemoListening(t *testing.T) {
	h := newHarness(t)
	h.withEAS()
	h.server.UseModules("127.0.0.1:10062", "127.0.0.1:7780")
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/modules")
	// html/template escapes the apostrophe (d'orthographe → d&#39;orthographe), so match without it.
	for _, want := range []string{"Modules Fluid-NG", "Exporteur de métriques", "fluid-ng-spell",
		"écoute", "répond", "simulés"} {
		if !strings.Contains(body, want) {
			t.Errorf("la page doit contenir %q :\n%.600q", want, body)
		}
	}
}

// Without the -eas socket, EAS reads "non indiqué à la console", with the command to run on the
// server, and never a guessed "down".
func TestModulesEASNotGiven(t *testing.T) {
	h := newHarness(t)
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/modules")
	if !strings.Contains(body, "non indiqué à la console") {
		t.Errorf("EAS non fourni doit se lire « non indiqué » : %.400q", body)
	}
	if !strings.Contains(body, "systemctl status fluid-ng-eas") {
		t.Error("la commande à lancer sur le serveur doit être montrée")
	}
	// EAS not given must not be dressed as a reached, green state.
	if strings.Contains(body, `etiquette actif">non indiqué`) {
		t.Error("« non indiqué » ne doit pas s'afficher comme un état atteint")
	}
}

// tcpModule, off demo: a real loopback listener reads "écoute"; a closed loopback port reads
// "non joignable d'ici", never "en panne", with the command and the connection's own error.
func TestModuleTCPProbe(t *testing.T) {
	s := &Server{} // demo is false: the real dial runs
	ctx := i18n.With(context.Background(), french)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	open := s.tcpModule(ctx, "exporteur", "Exporteur", ln.Addr().String(), "fluid-ng-exporter")
	if !open.Listening() || open.Signal != "écoute" {
		t.Errorf("un point d'écoute ouvert doit se lire « écoute » : %+v", open)
	}
	if open.Command != "" {
		t.Error("rien à faire sur le serveur quand le module écoute")
	}

	// A port nothing listens on: open then close to get a free one.
	free, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := free.Addr().String()
	free.Close()
	shut := s.tcpModule(ctx, "exporteur", "Exporteur", addr, "zcs-ng-exporter")
	if shut.Listening() || shut.Signal != "non joignable d'ici" {
		t.Errorf("un port fermé doit se lire « non joignable d'ici » : %+v", shut)
	}
	if shut.Command != "systemctl status zcs-ng-exporter" || shut.Detail == "" {
		t.Errorf("le port fermé doit montrer la commande et l'erreur : %+v", shut)
	}
}

// dialLoopback and keepLoopback refuse anything that is not a loopback address: the console never
// reaches past the loopback, in code as in its unit.
func TestLoopbackOnly(t *testing.T) {
	if err := dialLoopback(context.Background(), "203.0.113.7:80"); err == nil {
		t.Error("une adresse publique doit être refusée avant toute connexion")
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if got := keepLoopback("10.0.0.5:10062", log); got != "" {
		t.Errorf("une adresse non locale doit être écartée, pas %q", got)
	}
	if got := keepLoopback("127.0.0.1:10062", log); got != "127.0.0.1:10062" {
		t.Errorf("une adresse locale doit être gardée : %q", got)
	}
	if got := keepLoopback("[::1]:7780", log); got != "[::1]:7780" {
		t.Errorf("la boucle locale IPv6 doit être gardée : %q", got)
	}
}

// installedPackages keeps the zcs-ng-* packages dpkg holds as installed, with their version: not a
// package removed whose configuration stays, nor another package, nor a field's continuation line.
func TestInstalledPackages(t *testing.T) {
	status := "Package: zimbra-core\nStatus: install ok installed\nVersion: 10.1.21\n\n" +
		"Package: fluid-ng-eas\nStatus: install ok installed\nPriority: optional\nVersion: 0.1.0-zcsng15\n" +
		"Description: ActiveSync\n Package: zcs-ng-faux\n Status: install ok installed\n\n" +
		"Package: fluid-ng-spell\nStatus: deinstall ok config-files\nVersion: 0.2.0\n\n" +
		"Package: fluid-ng-2fa\nStatus: hold ok installed\nVersion: 0.9.5\n"
	path := filepath.Join(t.TempDir(), "status")
	if err := os.WriteFile(path, []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := installedPackages(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"fluid-ng-eas": "0.1.0-zcsng15", "fluid-ng-2fa": "0.9.5"}; !maps.Equal(got, want) {
		t.Errorf("paquets = %v, attendu %v", got, want)
	}
	if _, err := installedPackages(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("un fichier absent est une erreur, pas une liste vide")
	}
}

// The page follows the list: a module whose package is not installed reads so, with no probe and no
// command; fluid-ng-2fa reads « installé » with its version; a zcs-ng-* package the console does not
// know is shown, and the page says it reads nothing of it.
func TestModulesFollowPackages(t *testing.T) {
	h := newHarness(t)
	h.server.packages = func() (map[string]string, error) {
		return map[string]string{"fluid-ng-front": "0.4.3-a", "fluid-ng-eas": "0.1.0-b", "fluid-ng-2fa": "0.9.5-c", "fluid-ng-gateway": "0.2.0-d"}, nil
	}
	h.server.UseModules("127.0.0.1:10062", "127.0.0.1:7780")
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/modules")
	rows := strings.Split(body, "<tr>")
	row := func(name string) string {
		for _, r := range rows {
			if strings.Contains(r, `<code class="sous">`+name+`</code>`) {
				return r
			}
		}
		t.Fatalf("pas de ligne %s", name)
		return ""
	}
	for _, name := range []string{"exporteur", "correcteur"} {
		r := row(name)
		if !strings.Contains(r, `locked">non installé sur ce serveur`) || strings.Contains(r, "écoute") || strings.Contains(r, "systemctl") {
			t.Errorf("%s non installé : %.300q", name, r)
		}
	}
	if r := row("fluid-ng-2fa"); !strings.Contains(r, "0.9.5-c") || !strings.Contains(r, `etiquette actif">installé`) {
		t.Errorf("fluid-ng-2fa : %.300q", r)
	}
	if r := row("fluid-ng-gateway"); !strings.Contains(r, "0.2.0-d") || !strings.Contains(r, "La console n&#39;en lit pas l&#39;état.") {
		t.Errorf("paquet inconnu : %.300q", r)
	}
	if r := row("eas"); !strings.Contains(r, "0.1.0-b") || !strings.Contains(r, "non indiqué à la console") {
		t.Errorf("EAS installé, sondé : %.300q", r)
	}
	// Listed, the console reads « installé » with its version.
	h.server.packages = func() (map[string]string, error) { return map[string]string{"fluid-ng-admin": "0.7.5-e"}, nil }
	if _, b := h.get("/ngadmin/modules"); !strings.Contains(b, "0.7.5-e") || !strings.Contains(b, `locked">non installé sur ce serveur`) {
		t.Error("la console listée, les autres non installés")
	}
	if strings.Contains(body, "fluid-ng-admin") || strings.Contains(body, "ne s&#39;est pas lue") {
		t.Error("ni la console, absente de la liste, ni l'avis de liste illisible")
	}
}

// A list that cannot be read changes nothing to the probes, and the page says so.
func TestModulesPackagesUnreadable(t *testing.T) {
	h := newHarness(t)
	h.server.packages = func() (map[string]string, error) { return nil, errors.New("permission refusée") }
	h.server.UseModules("127.0.0.1:10062", "127.0.0.1:7780")
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/modules")
	for _, want := range []string{"ne s&#39;est pas lue", "permission refusée", "écoute", "fluid-ng-front-config status"} {
		if !strings.Contains(body, want) {
			t.Errorf("%q absent", want)
		}
	}
	if strings.Contains(body, `locked">non installé`) || strings.Contains(body, `<code class="sous">fluid-ng-2fa</code>`) {
		t.Error("sans liste, rien n'est dit non installé, et le second facteur n'a pas de ligne")
	}
}

// The second factor's package is told from dpkg's status: installed under either of its names, not removed with its
// configuration kept, not another package, and a status that cannot be read is an error, never "absent".
func TestSecondFactorInstalled(t *testing.T) {
	write := func(status string) string {
		p := filepath.Join(t.TempDir(), "status")
		if err := os.WriteFile(p, []byte(status), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, c := range map[string]struct{ status, name, version string }{
		"installed":    {"Package: fluid-ng-2fa\nStatus: install ok installed\nVersion: 0.9.5-zcsng5\n", "fluid-ng-2fa", "0.9.5-zcsng5"},
		"old name":     {"Package: zcs-ng-2fa\nStatus: install ok installed\nVersion: 0.9.5-zcsng5\n", "zcs-ng-2fa", "0.9.5-zcsng5"},
		"config only":  {"Package: zcs-ng-2fa\nStatus: deinstall ok config-files\nVersion: 0.9.5-zcsng5\n", "", ""},
		"not there":    {"Package: zimbra-core\nStatus: install ok installed\nVersion: 10.1.21\n", "", ""},
		"other module": {"Package: fluid-ng-eas\nStatus: install ok installed\nVersion: 0.1.0\n", "", ""},
	} {
		n, v, err := SecondFactorInstalled(write(c.status))
		if err != nil || n != c.name || v != c.version {
			t.Errorf("%s: %q %q %v", name, n, v, err)
		}
	}
	if _, _, err := SecondFactorInstalled(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("an unreadable status is an error")
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// healthSocket is a health socket served as the webmail serves its own, counting the requests of
// each route, and the connections.
type healthSocket struct {
	path                 string
	alive, zimbra, conns atomic.Int32
}

// shortDir is a directory for a socket: its name has about a hundred bytes, which t.TempDir() can
// pass on macOS.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "w")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// serveHealth serves /healthz and /healthz/zimbra with the given handlers; nil answers 404.
func serveHealth(t *testing.T, alive, zimbra http.HandlerFunc) *healthSocket {
	t.Helper()
	hs := &healthSocket{path: filepath.Join(shortDir(t), "sante.sock")}
	ln, err := net.Listen("unix", hs.path)
	if err != nil {
		t.Fatal(err)
	}
	route := func(n *atomic.Int32, h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			if h == nil {
				http.NotFound(w, r)
				return
			}
			h(w, r)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", route(&hs.alive, alive))
	mux.HandleFunc("GET /healthz/zimbra", route(&hs.zimbra, zimbra))
	srv := &http.Server{Handler: mux, ConnState: func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			hs.conns.Add(1)
		}
	}}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return hs
}

func answer(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

// stalled answers only once the caller is gone.
func stalled(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }

// hangUp closes the connection before any answer.
func hangUp(w http.ResponseWriter, _ *http.Request) {
	if c, _, err := http.NewResponseController(w).Hijack(); err == nil {
		c.Close()
	}
}

// endless says it does not reach Zimbra, with an answer that never ends while the caller reads.
func endless(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusServiceUnavailable)
	chunk := []byte(strings.Repeat("x", 1<<10))
	for r.Context().Err() == nil {
		if _, err := w.Write(chunk); err != nil {
			return
		}
	}
}

// probeWebmail reads the webmail as the page does, off demo; a bound of 0 keeps the console's own.
func probeWebmail(path string, alive, upstream time.Duration) moduleRow {
	s := &Server{}
	s.UseWebmail(path)
	if alive > 0 {
		s.modules.webmail.alive = alive
	}
	if upstream > 0 {
		s.modules.webmail.upstream = upstream
	}
	return s.webmailModule(i18n.With(context.Background(), french))
}

// No socket, or a plain file in its place: « socket absent », with the command that says why, and no
// word on Zimbra.
func TestWebmailSocketAbsent(t *testing.T) {
	dir := shortDir(t)
	plain := filepath.Join(dir, "fichier")
	if err := os.WriteFile(plain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "absent.sock"), plain} {
		m := probeWebmail(path, 0, 0)
		if m.Signal != "socket absent" || m.Listening() || m.Command != "fluid-ng-front-config status" || m.Upstream != "" {
			t.Errorf("%s : %+v", path, m)
		}
		if !strings.Contains(m.Note, "fluid-ng-front-config install") || !strings.Contains(m.Note, "sante_console") {
			t.Errorf("%s : la note doit dire quoi relancer et quoi lire : %q", path, m.Note)
		}
	}
}

// The webmail answers and reaches Zimbra: « répond », then « joint Zimbra », both reached, nothing
// to do on the server.
func TestWebmailAnswersAndReachesZimbra(t *testing.T) {
	hs := serveHealth(t, answer(200, "ok\n"), answer(200, "ok\n"))
	m := probeWebmail(hs.path, 0, 0)
	if m.Signal != "répond" || !m.Listening() || m.Upstream != "joint Zimbra" || !m.UpstreamOK || m.Command != "" || m.Detail != "" {
		t.Errorf("%+v", m)
	}
	if hs.alive.Load() != 1 || hs.zimbra.Load() != 1 {
		t.Errorf("une demande par route : %d, %d", hs.alive.Load(), hs.zimbra.Load())
	}
	if n := hs.conns.Load(); n != 2 {
		t.Errorf("une connexion par demande, aucune gardée ouverte : %d", n)
	}
}

// The webmail says it does not reach Zimbra (503 and its error): « répond », « ne joint pas Zimbra »,
// its error on one short line, valid text.
func TestWebmailDoesNotReachZimbra(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"x\n", "x"},
		{"  x \r\n", "x"},
		{"première ligne\nseconde ligne\n", "première ligne"},
		{strings.Repeat("é", 10<<10), strings.Repeat("é", maxHealthDetail) + "…"},
		{strings.Repeat("a", maxHealthDetail) + "\n", strings.Repeat("a", maxHealthDetail)},
		{strings.Repeat("a", maxHealthDetail+1), strings.Repeat("a", maxHealthDetail) + "…"},
		{"a\xffb\n", "a?b"},
	} {
		hs := serveHealth(t, answer(200, "ok\n"), answer(503, c.body))
		m := probeWebmail(hs.path, 0, 0)
		if m.Signal != "répond" || !m.Listening() || m.Upstream != "ne joint pas Zimbra" || m.UpstreamOK ||
			m.Detail != c.want || m.Command != "fluid-ng-front-config status" {
			t.Errorf("%.40q : %+v", c.body, m)
		}
		if !utf8.ValidString(m.Detail) {
			t.Errorf("%.40q : détail invalide", c.body)
		}
	}
}

// /healthz fails: « ne répond pas », and Zimbra is not asked.
func TestWebmailDoesNotAnswer(t *testing.T) {
	hs := serveHealth(t, answer(503, "arrêt\n"), answer(200, "ok\n"))
	m := probeWebmail(hs.path, 0, 0)
	if m.Signal != "ne répond pas" || m.Listening() || m.Upstream != "" || m.Detail != "réponse 503" || m.Command != "fluid-ng-front-config status" {
		t.Errorf("%+v", m)
	}
	if n := hs.zimbra.Load(); n != 0 {
		t.Errorf("Zimbra n'est pas demandé quand le webmail ne répond pas : %d", n)
	}
}

// A socket that accepts and never answers: « ne répond pas » within the bound, with the error.
func TestWebmailSilentSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "muet.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	start := time.Now()
	m := probeWebmail(path, 150*time.Millisecond, 0)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("la borne n'a pas tenu : %s", took)
	}
	if m.Signal != "ne répond pas" || m.Listening() || !strings.Contains(m.Detail, "deadline exceeded") {
		t.Errorf("%+v", m)
	}
}

// Zimbra's answer that does not come in time: « répond », « Zimbra : sans réponse à temps », within
// the bound; never « en panne ». Another answer reads « Zimbra : non lu », with what came, and so does
// a connection closed before any answer: it is not late.
func TestWebmailZimbraLateOrUnread(t *testing.T) {
	hs := serveHealth(t, answer(200, "ok\n"), stalled)
	start := time.Now()
	m := probeWebmail(hs.path, 0, 150*time.Millisecond)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("la borne n'a pas tenu : %s", took)
	}
	if m.Signal != "répond" || !m.Listening() || m.Upstream != "Zimbra : sans réponse à temps" || m.UpstreamOK ||
		!strings.Contains(m.Note, "jusqu'à 10 s") || m.Command != "fluid-ng-front-config status" {
		t.Errorf("en retard : %+v", m)
	}
	hs = serveHealth(t, answer(200, "ok\n"), nil)
	m = probeWebmail(hs.path, 0, 0)
	if m.Signal != "répond" || m.Upstream != "Zimbra : non lu" || m.UpstreamOK || m.Detail != "réponse 404" {
		t.Errorf("autre réponse : %+v", m)
	}
	for _, s := range []string{m.Signal, m.Upstream, m.Note} {
		if strings.Contains(s, "panne") {
			t.Errorf("jamais « en panne » : %q", s)
		}
	}
	hs = serveHealth(t, answer(200, "ok\n"), hangUp)
	m = probeWebmail(hs.path, 0, 0)
	if m.Signal != "répond" || m.Upstream != "Zimbra : non lu" || m.UpstreamOK || m.Detail == "" ||
		strings.Contains(m.Detail, "deadline") || m.Command != "fluid-ng-front-config status" {
		t.Errorf("connexion fermée : %+v", m)
	}
}

// An answer on Zimbra that never ends: the console reads its start only, and says the webmail's error
// without waiting for the bound.
func TestWebmailEndlessAnswer(t *testing.T) {
	hs := serveHealth(t, answer(200, "ok\n"), endless)
	start := time.Now()
	m := probeWebmail(hs.path, 0, time.Second)
	if took := time.Since(start); took >= time.Second {
		t.Errorf("lu jusqu'à la borne : %s", took)
	}
	if m.Signal != "répond" || m.Upstream != "ne joint pas Zimbra" || m.UpstreamOK ||
		m.Detail != strings.Repeat("x", maxHealthDetail)+"…" {
		t.Errorf("%.300v", m)
	}
}

// Not given: « non indiqué à la console », with the command, and nothing probed.
func TestWebmailNotGiven(t *testing.T) {
	s := &Server{}
	s.UseWebmail("")
	if s.modules.webmail != nil {
		t.Fatal("un chemin vide ne donne pas de sonde")
	}
	m := s.webmailModule(i18n.With(context.Background(), french))
	if m.Signal != "non indiqué à la console" || m.Listening() || m.Command != "fluid-ng-front-config status" || m.Upstream != "" {
		t.Errorf("%+v", m)
	}
}

// c60Signal is what the test on a server reads of a module's row: the first « étiquette » after its
// code cell, the same expression, not greedy.
var c60Signal = regexp.MustCompile(`(?s)<code class="sous">webmail</code>.*?<span class="etiquette[^"]*">(.*?)</span>`)

// webmailRow is the webmail's row of the page.
func webmailRow(t *testing.T, body string) string {
	t.Helper()
	for _, r := range strings.Split(body, "<tr>") {
		if strings.Contains(r, `<code class="sous">webmail</code>`) {
			return r
		}
	}
	t.Fatalf("pas de ligne du webmail :\n%.600s", body)
	return ""
}

// On the page, off demo: the signal comes first in the source, Zimbra's word after it, so the test on
// a server still reads the signal.
func TestModulesWebmailPage(t *testing.T) {
	hs := serveHealth(t, answer(200, "ok\n"), answer(200, "ok\n"))
	h := newHarness(t)
	h.server.packages = func() (map[string]string, error) { return map[string]string{"fluid-ng-front": "0.4.5-a"}, nil }
	h.signIn("admin@exemple.test")
	h.server.demo = false
	h.server.UseWebmail(hs.path)
	_, body := h.get("/ngadmin/modules")
	row := webmailRow(t, body)
	sig, up := strings.Index(row, `<span class="etiquette actif">répond</span>`), strings.Index(row, `<span class="etiquette actif">joint Zimbra</span>`)
	if sig < 0 || up < 0 || sig > up {
		t.Errorf("« répond » puis « joint Zimbra », dans cet ordre : %d, %d\n%.600s", sig, up, row)
	}
	if m := c60Signal.FindStringSubmatch(body); m == nil || m[1] != "répond" {
		t.Errorf("la lecture de l'essai sur serveur doit rester « répond » : %q", m)
	}
	if !strings.Contains(row, "0.4.5-a") || strings.Contains(row, "non vérifiable") {
		t.Errorf("la version, et plus l'ancien texte :\n%.600s", row)
	}
	// Not reached: the second word is not shown as reached, the first one still is.
	down := serveHealth(t, answer(200, "ok\n"), answer(503, "x\n"))
	h.server.UseWebmail(down.path)
	_, body = h.get("/ngadmin/modules")
	row = webmailRow(t, body)
	if !strings.Contains(row, `<span class="etiquette actif">répond</span> <span class="etiquette locked">ne joint pas Zimbra</span>`) {
		t.Errorf("« ne joint pas Zimbra » non marqué joint :\n%.600s", row)
	}
}

// In demo, the webmail is simulated: « répond », « joint Zimbra », and the banner says so; no socket.
func TestModulesWebmailDemo(t *testing.T) {
	h := newHarness(t)
	h.server.UseWebmail(filepath.Join(shortDir(t), "absent.sock"))
	h.signIn("admin@exemple.test")
	_, body := h.get("/ngadmin/modules")
	row := webmailRow(t, body)
	if !strings.Contains(row, `actif">répond</span> <span class="etiquette actif">joint Zimbra</span>`) || !strings.Contains(row, "simulé") {
		t.Errorf("démonstration :\n%.600s", row)
	}
	if !strings.Contains(body, "le webmail et la liste des paquets sont simulés") {
		t.Error("la bannière de démonstration nomme le webmail")
	}
}

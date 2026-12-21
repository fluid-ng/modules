// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/spell"
)

// knowsNothing is an engine that knows no word, or, broken, none at all.
type knowsNothing struct{ blind bool }

func (k knowsNothing) Resolve(name string) (string, bool) {
	return name, name == "en_EN" || name == "fr"
}

func (k knowsNothing) Check(_ context.Context, _ string, words []string) ([]spell.Misspelling, error) {
	if k.blind {
		return nil, nil
	}
	var out []spell.Misspelling
	for _, w := range words {
		out = append(out, spell.Misspelling{Word: w})
	}
	return out, nil
}

func serve(t *testing.T, h http.Handler) string {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return strings.TrimPrefix(ts.URL, "http://")
}

// The installer's check: the service answers, and its engine reports a misspelled word.
func TestHealth(t *testing.T) {
	healthy := serve(t, spell.NewHandler(spell.Handler{Speller: knowsNothing{}}))
	if err := health(healthy, "en_EN", 2*time.Second); err != nil {
		t.Errorf("service sain : %v", err)
	}
	if err := health(healthy, "fr", 2*time.Second); err != nil {
		t.Errorf("service sain, en français : %v", err)
	}
	if err := health(healthy, "de", 2*time.Second); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("dictionnaire absent : %v", err)
	}
	blind := serve(t, spell.NewHandler(spell.Handler{Speller: knowsNothing{blind: true}}))
	if err := health(blind, "en_EN", 2*time.Second); err == nil || !strings.Contains(err.Error(), "is not reported") {
		t.Errorf("moteur qui ne signale rien : %v", err)
	}
	// /healthz itself must answer, not only the check.
	sick := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		spell.NewHandler(spell.Handler{Speller: knowsNothing{}}).ServeHTTP(w, r)
	}))
	if err := health(sick, "en_EN", 2*time.Second); err == nil || !strings.Contains(err.Error(), "/healthz") {
		t.Errorf("/healthz en échec : %v", err)
	}
	down := serve(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	if err := health(down, "en_EN", 2*time.Second); err == nil {
		t.Error("503 pris pour sain")
	}
	// An IP and a port only: no name resolved, no path slipped in.
	for _, bad := range []string{strings.Replace(healthy, "127.0.0.1", "localhost", 1), healthy + "/x", "127.0.0.1", "http://" + healthy, ""} {
		if err := health(bad, "en_EN", time.Second); err == nil {
			t.Errorf("%q accepté", bad)
		}
	}
	// Never through a proxy of the environment.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	if err := health(healthy, "en_EN", 2*time.Second); err != nil {
		t.Errorf("avec HTTP_PROXY : %v", err)
	}
}

// In French, the check says what it said before.
func TestHealthInFrench(t *testing.T) {
	fr, ok := i18n.Lookup("fr")
	if !ok {
		t.Fatal("no French")
	}
	blind := serve(t, spell.NewHandler(spell.Handler{Speller: knowsNothing{blind: true}}))
	err := health(blind, "en_EN", 2*time.Second)
	if err == nil || i18n.In(fr, err) != `vérification (en_EN) : "zqxwvj" n'est pas signalé` {
		t.Errorf("engine that reports nothing: %v", err)
	}
	if got := failure(fr, err); got != `fluid-ng-spell : vérification (en_EN) : "zqxwvj" n'est pas signalé` {
		t.Errorf("printed: %q", got)
	}
	err = health("localhost:7780", "en_EN", time.Second)
	if err == nil || i18n.In(fr, err) != `-health : une adresse IP et un port, pas "localhost:7780"` {
		t.Errorf("address: %v", err)
	}
	// What a log or a script that greps the output in English reads stays English.
	if err.Error() != `-health: an IP address and a port, not "localhost:7780"` {
		t.Errorf("English: %q", err.Error())
	}
	if got := failure(i18n.English, err); got != `fluid-ng-spell: -health: an IP address and a port, not "localhost:7780"` {
		t.Errorf("printed in English: %q", got)
	}
}

// The log of run is English, whatever the language: its errors are said in English by Error(), and
// in French only through In.
func TestRunErrorsAreEnglishInTheLog(t *testing.T) {
	fr, _ := i18n.Lookup("fr")
	fs := flag.NewFlagSet("fluid-ng-spell", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	o := newOptions(fs, fr)
	if err := fs.Parse([]string{"-engine", "ispell"}); err != nil {
		t.Fatal(err)
	}
	err := run(slog.New(slog.NewTextHandler(io.Discard, nil)), o)
	want, wantFR := `-engine: aspell or hunspell, not "ispell"`, `-engine : aspell ou hunspell, pas "ispell"`
	if os.Geteuid() == 0 {
		// As root, run refuses before it reads -engine.
		want, wantFR = "fluid-ng-spell does not run as root: start it under its own account", "fluid-ng-spell ne tourne pas en root : le lancer sous son propre compte"
	}
	if err == nil || err.Error() != want {
		t.Fatalf("run: %v, want %q", err, want)
	}
	if got := i18n.In(fr, err); got != wantFR {
		t.Errorf("in French: %q, want %q", got, wantFR)
	}
	var b strings.Builder
	slog.New(slog.NewTextHandler(&b, nil)).Error("fluid-ng-spell", "err", err)
	if !strings.Contains(b.String(), "err="+strconv.Quote(want)) {
		t.Errorf("log: %s", b.String())
	}
}

// The French names of before the renaming still work, hidden: the unit installed with an older package calls
// -ecoute until the package is updated.
func TestOldFlagNames(t *testing.T) {
	fs := flag.NewFlagSet("fluid-ng-spell", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	o := newOptions(fs, i18n.English)
	err := fs.Parse([]string{"-ecoute", "systemd", "-sante", "127.0.0.1:1", "-sante-dictionnaire", "fr",
		"-autorises", "10.0.0.0/8", "-moteur", "hunspell", "-programme", "/x/hunspell", "-dictionnaires", "fr_FR",
		"-processus", "3", "-delai", "7s", "-taille-max", "99", "-mots-max", "98", "-suggestions-max", "97"})
	if err != nil {
		t.Fatal(err)
	}
	want := options{listen: "systemd", health: "127.0.0.1:1", healthDict: "fr", allowed: "10.0.0.0/8",
		engine: "hunspell", program: "/x/hunspell", dictionaries: "fr_FR", perDict: 3, maxWords: 98,
		maxSuggestions: 97, maxBody: 99, timeout: 7 * time.Second}
	if *o != want {
		t.Errorf("old names:\n%+v\nwant\n%+v", *o, want)
	}

	var b bytes.Buffer
	fs.SetOutput(&b)
	fs.Usage()
	help := b.String()
	for _, name := range []string{"listen", "health", "health-dictionary", "allowed", "engine", "program",
		"dictionaries", "processes", "timeout", "max-size", "max-words", "max-suggestions"} {
		if !strings.Contains(help, "\n  -"+name+" ") {
			t.Errorf("-%s not in the help", name)
		}
	}
	for _, old := range []string{"ecoute", "sante", "autorises", "moteur", "programme", "dictionnaires",
		"processus", "delai", "taille-max", "mots-max", "suggestions-max"} {
		if strings.Contains(help, "-"+old) {
			t.Errorf("-%s in the help:\n%s", old, help)
		}
	}
	if !strings.HasPrefix(help, "Usage of fluid-ng-spell:\n") {
		t.Errorf("help:\n%s", help)
	}
}

// The help in French: the descriptions of before the renaming, under the new names.
func TestHelpInFrench(t *testing.T) {
	fr, _ := i18n.Lookup("fr")
	fs := flag.NewFlagSet("fluid-ng-spell", flag.ContinueOnError)
	newOptions(fs, fr)
	var b bytes.Buffer
	fs.SetOutput(&b)
	fs.Usage()
	for _, want := range []string{"Utilisation de fluid-ng-spell :\n", "  -listen string\n", "adresse d'écoute",
		"taille maximale d'une requête, en octets", "suggestions au plus par mot (default 10)"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("%q not in the help:\n%s", want, b.String())
		}
	}
}

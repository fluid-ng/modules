// SPDX-License-Identifier: AGPL-3.0-or-later

package cli

import (
	"bytes"
	"flag"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

type flags struct {
	fs      *flag.FlagSet
	listen  *string
	verbose *bool
	workers *int
	timeout *time.Duration
}

// set is a FlagSet with a flag of each kind, and the old names of two of them.
func set(name string) flags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	f := flags{
		fs:      fs,
		listen:  fs.String("listen", "127.0.0.1:7780", "`address` to listen on"),
		verbose: fs.Bool("verbose", false, "say more"),
		workers: fs.Int("workers", 2, "processes kept"),
		timeout: fs.Duration("timeout", 10*time.Second, "longest check"),
	}
	fs.String("program", "", "absolute path of the engine")
	Alias(fs, "listen", "ecoute")
	Alias(fs, "verbose", "bavard")
	return f
}

func help(fs *flag.FlagSet, l *i18n.Lang, header string) string {
	var b bytes.Buffer
	fs.SetOutput(&b)
	defer fs.SetOutput(io.Discard)
	Usage(fs, l, header)()
	return b.String()
}

func TestAliasSetsTheSameVariable(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"-ecoute", "a:1"}, "a:1"},
		{[]string{"-listen", "a:1", "-ecoute", "b:2"}, "b:2"},
		{[]string{"-ecoute", "a:1", "-listen", "b:2"}, "b:2"},
		{[]string{"--ecoute=c:3"}, "c:3"},
	} {
		f := set("x")
		if err := f.fs.Parse(c.args); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if *f.listen != c.want {
			t.Errorf("%v: listen = %q, want %q", c.args, *f.listen, c.want)
		}
	}
}

func TestBooleanAliasWithoutValue(t *testing.T) {
	f := set("x")
	if err := f.fs.Parse([]string{"-bavard", "rest"}); err != nil {
		t.Fatal(err)
	}
	if !*f.verbose || f.fs.Arg(0) != "rest" {
		t.Errorf("-bavard: verbose = %v, args %q", *f.verbose, f.fs.Args())
	}
	f = set("x")
	if err := f.fs.Parse([]string{"-verbose", "-bavard=false"}); err != nil {
		t.Fatal(err)
	}
	if *f.verbose {
		t.Error("-bavard=false left verbose set")
	}
}

// A string alias still takes its value: only a boolean goes without.
func TestStringAliasWantsAValue(t *testing.T) {
	f := set("x")
	if err := f.fs.Parse([]string{"-ecoute"}); err == nil {
		t.Error("-ecoute without a value accepted")
	}
}

func TestAliasIsNotInTheHelp(t *testing.T) {
	f := set("x")
	h := help(f.fs, nil, "")
	if !strings.Contains(h, "-listen") || !strings.Contains(h, "-verbose") {
		t.Errorf("help without its flags:\n%s", h)
	}
	if strings.Contains(h, "ecoute") || strings.Contains(h, "bavard") {
		t.Errorf("an alias in the help:\n%s", h)
	}
}

// The help is the one of flag.PrintDefaults, byte for byte, and keeps showing the program's defaults
// once flags are set.
func TestUsageIsPrintDefaults(t *testing.T) {
	plain := flag.NewFlagSet("x", flag.ContinueOnError)
	plain.String("listen", "127.0.0.1:7780", "`address` to listen on")
	plain.Bool("verbose", false, "say more")
	plain.Int("workers", 2, "processes kept")
	plain.Duration("timeout", 10*time.Second, "longest check")
	plain.String("program", "", "absolute path of the engine")
	var want bytes.Buffer
	plain.SetOutput(&want)
	plain.PrintDefaults()

	f := set("x")
	if got := help(f.fs, i18n.English, ""); got != want.String() {
		t.Errorf("help:\n%s\nflag.PrintDefaults:\n%s", got, want.String())
	}
	if err := f.fs.Parse([]string{"-ecoute", "a:1", "-workers", "7", "-bavard"}); err != nil {
		t.Fatal(err)
	}
	if got := help(f.fs, i18n.English, ""); got != want.String() {
		t.Errorf("help after parsing:\n%s\nflag.PrintDefaults:\n%s", got, want.String())
	}
}

// The descriptions go through T: the context of a key does not show.
func TestUsageTranslates(t *testing.T) {
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.String("new", "", "New|message")
	h := help(fs, nil, "Usage of x:")
	if !strings.HasPrefix(h, "Usage of x:\n  -new string\n") || !strings.Contains(h, "\tNew\n") || strings.Contains(h, "|") {
		t.Errorf("help:\n%s", h)
	}
}

func TestAliasMistakesPanic(t *testing.T) {
	for name, mistake := range map[string]func(fs *flag.FlagSet){
		"unknown flag":  func(fs *flag.FlagSet) { Alias(fs, "nothing", "rien") },
		"name taken":    func(fs *flag.FlagSet) { Alias(fs, "listen", "verbose") },
		"alias twice":   func(fs *flag.FlagSet) { Alias(fs, "listen", "ecoute") },
		"alias by name": func(fs *flag.FlagSet) { Alias(fs, "listen", "listen") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			mistake(set("x").fs)
		}()
	}
}

func TestTwoFlagSetsDoNotMix(t *testing.T) {
	a := set("a")
	b := flag.NewFlagSet("b", flag.ContinueOnError)
	b.SetOutput(io.Discard)
	other := b.String("ecoute", "", "a flag of its own")
	if err := b.Parse([]string{"-ecoute", "z"}); err != nil || *other != "z" {
		t.Fatalf("b: %v, %q", err, *other)
	}
	if *a.listen != "127.0.0.1:7780" {
		t.Errorf("b's -ecoute reached a: %q", *a.listen)
	}
	if h := help(b, nil, ""); !strings.Contains(h, "-ecoute") {
		t.Errorf("b's own -ecoute left out of its help:\n%s", h)
	}
	if err := b.Parse([]string{"-bavard"}); err == nil {
		t.Error("a's alias -bavard known to b")
	}
}

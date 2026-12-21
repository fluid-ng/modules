// SPDX-License-Identifier: AGPL-3.0-or-later

// Command fluid-ng-spell: the spell checker of Fluid-NG, in place of Zimbra's Apache, PHP and
// aspell.php (zimbra-spell, port 7780).
//
//	fluid-ng-spell                                 aspell of Zimbra if present, otherwise of the system
//	fluid-ng-spell -listen systemd                 on the socket systemd holds (fluid-ng-spell.socket)
//	fluid-ng-spell -health 127.0.0.1:7780          asks a running service, then exits
//	fluid-ng-spell -engine hunspell -dictionaries fr_FR,en_US
//
// mailboxd calls it for CheckSpellingRequest, at the address of zimbraSpellCheckURL
// (http://127.0.0.1:7780/aspell.php on the mailbox server). The answer is the one of aspell.php,
// so neither mailboxd nor Classic changes.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/cli"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/sdsocket"
	"github.com/fluid-ng/modules/front/internal/spell"
)

// zimbraAspell is the aspell that zimbra-aspell installs, with its dictionaries.
const zimbraAspell = "/opt/zimbra/common/bin/aspell"

// options are the command's flags.
type options struct {
	listen, health, healthDict, allowed, engine, program, dictionaries string
	perDict, maxWords, maxSuggestions                                  int
	maxBody                                                            int64
	timeout                                                            time.Duration
}

// newOptions defines the flags on fs. Their names were French before the renaming: the old names are hidden
// aliases, for the units and the scripts already installed (the unit of the package called -ecoute).
// They are a dated exemption: they go once nothing installed calls them, that is
// once every installed unit calls -listen and every fluid-ng-spell-config -health, as the packages
// built after the renaming do.
func newOptions(fs *flag.FlagSet, l *i18n.Lang) *options {
	o := &options{}
	fs.StringVar(&o.listen, "listen", "127.0.0.1:7780", `listening address, or "systemd" for the socket systemd passes`)
	fs.StringVar(&o.health, "health", "", "ask the service at this address (host:port), then exit: 0 if it answers and checks")
	fs.StringVar(&o.healthDict, "health-dictionary", "en_EN", "dictionary of the -health check")
	fs.StringVar(&o.allowed, "allowed", "127.0.0.0/8,::1/128", "networks allowed to call, separated by commas")
	fs.StringVar(&o.engine, "engine", "aspell", "engine: aspell or hunspell")
	fs.StringVar(&o.program, "program", "", "absolute path of the engine; by default Zimbra's aspell if present, otherwise the system's")
	fs.StringVar(&o.dictionaries, "dictionaries", "", "dictionaries accepted, separated by commas; for aspell, by default those it has")
	fs.IntVar(&o.perDict, "processes", 2, "engine processes kept per dictionary")
	fs.DurationVar(&o.timeout, "timeout", 10*time.Second, "longest time a check may take")
	fs.Int64Var(&o.maxBody, "max-size", 1<<20, "largest request, in bytes")
	fs.IntVar(&o.maxWords, "max-words", 20000, "most words checked in a request")
	fs.IntVar(&o.maxSuggestions, "max-suggestions", 10, "most suggestions for a word")
	cli.Alias(fs, "listen", "ecoute")
	cli.Alias(fs, "health", "sante")
	cli.Alias(fs, "health-dictionary", "sante-dictionnaire")
	cli.Alias(fs, "allowed", "autorises")
	cli.Alias(fs, "engine", "moteur")
	cli.Alias(fs, "program", "programme")
	cli.Alias(fs, "dictionaries", "dictionnaires")
	cli.Alias(fs, "processes", "processus")
	cli.Alias(fs, "timeout", "delai")
	cli.Alias(fs, "max-size", "taille-max")
	cli.Alias(fs, "max-words", "mots-max")
	cli.Alias(fs, "max-suggestions", "suggestions-max")
	fs.Usage = cli.Usage(fs, l, l.Tf("Usage of %s:", fs.Name()))
	return o
}

func main() {
	l := i18n.Process() // FLUID_NG_LANG, English by default
	o := newOptions(flag.CommandLine, l)
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if o.health != "" {
		if err := health(o.health, o.healthDict, 5*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, failure(l, err))
			os.Exit(1)
		}
		return
	}
	if err := run(log, o); err != nil {
		log.Error("fluid-ng-spell", "err", err)
		os.Exit(1)
	}
}

// failure is what -health prints when the check fails: the error in l, the language of whoever runs
// it. The log of run stays in English: its errors are i18n errors, whose Error() is English.
func failure(l *i18n.Lang, err error) string {
	return l.Tf("fluid-ng-spell: %s", i18n.In(l, err))
}

// run serves until SIGINT or SIGTERM. Its log is in English only, as is every journal: its errors are
// i18n errors, English by Error(), and in a language only through i18n.In.
func run(log *slog.Logger, o *options) error {
	// Its engine reads mail being written, and is a program in C: never with every right.
	if os.Geteuid() == 0 {
		return i18n.New("fluid-ng-spell does not run as root: start it under its own account")
	}
	if o.engine != "aspell" && o.engine != "hunspell" {
		return i18n.Errorf("-engine: aspell or hunspell, not %q", o.engine)
	}
	path, err := enginePath(o.engine, o.program)
	if err != nil {
		return err
	}
	engine := spell.Engine{Kind: o.engine, Path: path}

	var dicts []string
	for d := range strings.SplitSeq(o.dictionaries, ",") {
		if d = strings.TrimSpace(d); d != "" {
			dicts = append(dicts, d)
		}
	}
	if len(dicts) == 0 {
		if o.engine != "aspell" {
			return i18n.New("-dictionaries is required with hunspell")
		}
		if dicts, err = aspellDicts(path); err != nil {
			return err
		}
	}
	checker, err := spell.NewChecker(engine, dicts, o.perDict, log)
	if err != nil {
		return err
	}
	defer checker.Close()

	var prefixes []netip.Prefix
	for s := range strings.SplitSeq(o.allowed, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return fmt.Errorf("-allowed: %w", err)
		}
		prefixes = append(prefixes, p)
	}
	if len(prefixes) == 0 {
		return i18n.New("-allowed is empty")
	}

	h := spell.NewHandler(spell.Handler{
		Speller:        checker,
		Allowed:        prefixes,
		MaxBody:        o.maxBody,
		MaxWords:       o.maxWords,
		MaxSuggestions: o.maxSuggestions,
		Timeout:        o.timeout,
		Concurrency:    o.perDict * 4,
		Log:            log,
	})
	ln, err := sdsocket.Listen(o.listen)
	if err != nil {
		return err
	}
	if ap, err := netip.ParseAddrPort(ln.Addr().String()); err == nil && !ap.Addr().IsLoopback() {
		log.Warn("listening outside the loopback: only the networks of -allowed are served", "listen", ln.Addr().String())
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       o.timeout,
		WriteTimeout:      o.timeout + 5*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	log.Info("fluid-ng-spell ready", "listen", ln.Addr().String(), "engine", o.engine, "program", path,
		"dictionaries", len(dicts))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// healthWord is misspelled in every dictionary: the check must report it.
const healthWord = "zqxwvj"

// health asks a running service for /healthz, then has it check healthWord as mailboxd would: the
// installer's check, which proves the engine and the dictionary answer too. Never through an HTTP
// proxy of the environment.
func health(target, dict string, timeout time.Duration) error {
	if _, err := netip.ParseAddrPort(target); err != nil {
		return i18n.Errorf("-health: an IP address and a port, not %q", target)
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: (&net.Dialer{Timeout: timeout}).DialContext,
	}}
	res, err := client.Get("http://" + target + "/healthz")
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("/healthz: %s", res.Status)
	}
	res, err = client.PostForm("http://"+target+"/aspell.php", url.Values{"text": {"hello " + healthWord}, "dictionary": {dict}})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return i18n.Errorf("check (%s): %s", dict, res.Status)
	}
	if !strings.HasPrefix(string(body), healthWord+":") && !strings.Contains(string(body), "\n"+healthWord+":") {
		return i18n.Errorf("check (%s): %q is not reported", dict, healthWord)
	}
	return nil
}

// enginePath picks the program: the one given, which must be absolute, or else Zimbra's aspell, or
// else the one found in /usr/bin.
func enginePath(kind, program string) (string, error) {
	if program != "" {
		if !strings.HasPrefix(program, "/") {
			return "", i18n.Errorf("-program must be an absolute path: %q", program)
		}
		return program, nil
	}
	if kind == "aspell" {
		if _, err := os.Stat(zimbraAspell); err == nil {
			return zimbraAspell, nil
		}
	}
	p := "/usr/bin/" + kind
	if _, err := os.Stat(p); err != nil {
		return "", i18n.Errorf("%s not found: give -program", kind)
	}
	return p, nil
}

// aspellDicts asks aspell for its dictionaries ("aspell dump dicts": one name per line).
func aspellDicts(path string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "dump", "dicts")
	cmd.Env = []string{"HOME=/nonexistent", "LANG=C.UTF-8", "PATH=/usr/bin:/bin"}
	cmd.Dir = "/"
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("aspell dump dicts: %w", err)
	}
	var dicts []string
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		if d := strings.TrimSpace(sc.Text()); d != "" {
			dicts = append(dicts, d)
		}
	}
	if len(dicts) == 0 {
		return nil, i18n.New("aspell has no dictionary")
	}
	return dicts, nil
}

// SPDX-License-Identifier: AGPL-3.0-or-later

// Command admin-acme-actions: the gestures of the console's Let's Encrypt agent, as zimbra
// (docs/admin/certificats.md, § 3.3). systemd starts one per connection on a socket of the
// gestures (Accept=yes) and passes the connection as its standard input and output: it reads one
// request, does it, answers, and exits.
//
//	admin-acme-actions -set actions [-store /var/lib/fluid-ng-admin-acme-gestes]
//	admin-acme-actions -set renewal
//
// Each unit gives its set, and a gesture outside it is refused. The gestures' store defaults to
// the StateDirectory systemd gives ($STATE_DIRECTORY); the relance has none.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/fluid-ng/modules/front/internal/acmegestes"
	"github.com/fluid-ng/modules/front/internal/cli"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

func usage(l *i18n.Lang) string {
	return l.T("usage: admin-acme-actions -set actions [-store directory] (without -store, $STATE_DIRECTORY); admin-acme-actions -set renewal")
}

func main() {
	setFlag := flag.String("set", "", "the unit's set of actions: actions or renewal")
	store := flag.String("store", "", "the actions' store: the pending keys and the previous ones (0700)")
	// Former option names, French, read as aliases of the English ones: an exemption written and dated,
	// as the plan asks. They go once the units and scripts (the packages of lot 4) name the new options and a GA has gone
	// by with both; Usage hides them from the help.
	cli.Alias(flag.CommandLine, "set", "jeu")
	cli.Alias(flag.CommandLine, "store", "magasin")
	l := i18n.Process() // FLUID_NG_LANG, English by default
	flag.Usage = cli.Usage(flag.CommandLine, l, l.Tf("Usage of %s:", flag.CommandLine.Name()))
	flag.Parse()
	set, err := acmegestes.ParseSet(*setFlag)
	if err != nil || flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, usage(l))
		os.Exit(2)
	}
	g := &acmegestes.Gestures{Set: set}
	switch set {
	case acmegestes.SetGestures:
		dir := *store
		if dir == "" {
			dir = os.Getenv("STATE_DIRECTORY")
		}
		if dir == "" {
			fmt.Fprintln(os.Stderr, usage(l))
			os.Exit(2)
		}
		g.Store = &acmegestes.Store{Dir: dir}
	case acmegestes.SetRelance:
		if *store != "" {
			fmt.Fprintln(os.Stderr, l.T("admin-acme-actions: the renewal has no store"))
			os.Exit(2)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := g.Serve(ctx, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "admin-acme-actions:", i18n.In(l, err))
		os.Exit(1)
	}
}

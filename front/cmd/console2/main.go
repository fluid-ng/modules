// SPDX-License-Identifier: AGPL-3.0-or-later

// Command console2 is the console of the core of Fluid-NG: the pages of its administrators, over the core's socket of the
// console (the login) and zcsng-admin's (the gestures).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/console2"
	"github.com/fluid-ng/modules/front/internal/marque"
	"github.com/fluid-ng/modules/front/internal/sdsocket"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "console2:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("console2", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:7100", `the address to serve ("systemd" for the socket systemd passes)`)
	prefix := fs.String("prefix", "", "the path the pages are under, when a proxy puts them in one")
	coreSock := fs.String("core-socket", "", "the core's socket of the console (ZCSNG_CONSOLE_SOCKET)")
	adminSock := fs.String("admin-socket", "", "zcsng-admin's socket (ZCSNG_ADMIN_SOCKET)")
	coreUID := fs.String("core-user", "", "the user the core runs as, a name or a uid (ZCSNG_CORE_USER)")
	adminUID := fs.String("admin-user", "", "the user zcsng-admin runs as, a name or a uid (ZCSNG_ADMIN_USER)")
	proxy := fs.Bool("trust-proxy", false, "the browser's address is the X-Real-IP of the proxy in front")
	insecure := fs.Bool("no-peer-check", false, "do not check who listens on the sockets (a test only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *coreSock == "" || *adminSock == "" {
		return errors.New("-core-socket and -admin-socket are asked")
	}
	cu, au := -1, -1
	if !*insecure {
		var err error
		if cu, err = uidOf(*coreUID, "-core-user"); err != nil {
			return err
		}
		if au, err = uidOf(*adminUID, "-admin-user"); err != nil {
			return err
		}
		if err := console2.CheckSocketDir(*coreSock, cu); err != nil {
			return err
		}
		if err := console2.CheckSocketDir(*adminSock, au); err != nil {
			return err
		}
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	core, admin := console2.NewCore(*coreSock, cu), console2.NewAdmin(*adminSock, au)
	// The contract's major, asked once at the start: a server of another major is not spoken to.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := admin.Probe(ctx)
	cancel()
	if err != nil {
		return fmt.Errorf("zcsng-admin: %w", err)
	}
	s, err := console2.New(console2.Config{Core: core, Admin: admin, Prefix: *prefix, Log: log, TrustProxy: *proxy, Commit: binaryCommit()})
	if err != nil {
		return err
	}
	l, err := sdsocket.Listen(*listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	if !*proxy {
		// Every browser is then the peer of the socket: the limits of the sign-in count them as one, and both sockets
		// see 127.0.0.1 for all.
		log.Warn("without -trust-proxy, every browser has the address of the peer; behind a proxy, give it")
	}
	log.Info("console2 ready", "listen", *listen, "prefix", *prefix)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-stop
		sctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		srv.Shutdown(sctx)
	}()
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// uidOf reads a user as the core does (ZCSNG_CORE_USER, ZCSNG_ADMIN_USER are names): a name of the system, or a number.
func uidOf(v, flagName string) (int, error) {
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return n, nil
	}
	u, err := user.Lookup(v)
	if err != nil {
		return 0, fmt.Errorf("%s: a user of the system, or a uid: %v", flagName, err)
	}
	n, err := strconv.Atoi(u.Uid)
	if err != nil {
		return 0, fmt.Errorf("%s: the uid of %s is not a number", flagName, v)
	}
	return n, nil
}

// commit is the source commit of the binary, for a build without the go command's record (-buildvcs=false, as the
// packages are built): go build -ldflags=-X=main.commit=<sha>. A value that is not a commit stops the console at its
// start (console2.New), as one from the go command's record never could.
var commit string

// binaryCommit is the commit the console shows beside the link to its source: the one given at the build, or the go
// command's record, or none.
func binaryCommit() string {
	if commit != "" {
		return commit
	}
	return marque.BuildCommit()
}

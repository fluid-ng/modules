// SPDX-License-Identifier: AGPL-3.0-or-later

// Command fluid-ng-text: the text extraction service of Fluid-NG. It reads a mail as two texts and says what a reader sees of it
// (internal/modeltext): the text, with what was taken out and what is misleading. It has no access to the database nor to the
// mail, and no network: its socket is a Unix one, held by systemd (fluid-ng-text.socket), and what it reads comes with the request.
//
//	fluid-ng-text -listen systemd             on the socket systemd holds (the way of the unit)
//	fluid-ng-text -listen unix:/run/x.sock    on a Unix socket it creates (for tests; it refuses to replace a file)
//	fluid-ng-text -health /run/x.sock         asks a running service on that socket, then exits (0 if it answers)
//
// The wire is internal/textproto: POST /v1/extract with a JSON mail, the JSON text in the answer.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/cli"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/sdsocket"
	"github.com/fluid-ng/modules/front/internal/textproto"
	"github.com/fluid-ng/modules/front/internal/textservice"
)

type options struct {
	listen, health  string
	places, reading int
	queueWait       time.Duration
	timeout         time.Duration
	readTimeout     time.Duration
}

func newOptions(fs *flag.FlagSet, l *i18n.Lang) *options {
	o := &options{}
	fs.StringVar(&o.listen, "listen", "systemd", `the socket: "systemd" for the one systemd passes, or "unix:/path" for a Unix socket created here (tests)`)
	fs.StringVar(&o.health, "health", "", "ask the service on this Unix socket path, then exit: 0 if it answers")
	fs.IntVar(&o.places, "slots", runtime.GOMAXPROCS(0), "extractions run at once")
	fs.DurationVar(&o.queueWait, "queue-wait", time.Second, "longest wait for a place before the request is answered 503")
	fs.IntVar(&o.reading, "reading", 0, "requests held in memory at once, from their first byte to their answer; twice -slots when 0")
	fs.DurationVar(&o.timeout, "timeout", 30*time.Second, "longest time one run may take")
	fs.DurationVar(&o.readTimeout, "read-timeout", 30*time.Second, "longest time to read a request")
	fs.Usage = cli.Usage(fs, l, l.Tf("Usage of %s:", fs.Name()))
	return o
}

func main() {
	l := i18n.Process() // FLUID_NG_LANG, English by default
	o := newOptions(flag.CommandLine, l)
	flag.Parse()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if o.health != "" {
		if err := health(o.health, 5*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, l.Tf("fluid-ng-text: %s", i18n.In(l, err)))
			os.Exit(1)
		}
		return
	}
	if err := run(log, o); err != nil {
		log.Error("fluid-ng-text", "err", err)
		os.Exit(1)
	}
}

// listen opens the socket of -listen. Only what a unit gives, or a Unix path that does not exist yet: no TCP, and no file replaced.
func listen(spec string) (net.Listener, error) {
	if spec == "systemd" {
		return sdsocket.Listen(spec)
	}
	path, ok := strings.CutPrefix(spec, "unix:")
	if !ok || !strings.HasPrefix(path, "/") {
		return nil, i18n.Errorf("-listen: systemd, or unix: and an absolute path, not %q", spec)
	}
	return net.Listen("unix", path) // fails when the path exists
}

func run(log *slog.Logger, o *options) error {
	// It reads mail it did not write: never with every right.
	if os.Geteuid() == 0 {
		return i18n.New("fluid-ng-text does not run as root: start it under its own account")
	}
	if o.places < 1 {
		return i18n.New("-slots: at least 1")
	}
	if o.reading != 0 && o.reading < o.places {
		return i18n.New("-reading: 0, or at least -slots")
	}
	ln, err := listen(o.listen)
	if err != nil {
		return err
	}
	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       o.readTimeout,
		// From the end of the headers to the end of the answer: the body is read, then the request waits for a place, then it runs.
		WriteTimeout:   o.readTimeout + o.queueWait + o.timeout + 5*time.Second,
		IdleTimeout:    60 * time.Second,
		MaxHeaderBytes: 16 << 10,
	}
	log.Info("fluid-ng-text ready", "listen", ln.Addr().String(), "places", o.places)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	srv.Handler = textservice.New(textservice.Handler{
		Places: o.places, Reading: o.reading, QueueWait: o.queueWait, Timeout: o.timeout, Down: ctx, Log: log,
	})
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

// health asks a running service for HealthPath, on the Unix socket at path. Never through an HTTP proxy of the environment.
func health(path string, timeout time.Duration) error {
	if !strings.HasPrefix(path, "/") {
		return i18n.Errorf("-health: the absolute path of the Unix socket, not %q", path)
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "unix", path)
		},
	}}
	res, err := client.Get("http://unix" + textproto.HealthPath)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", textproto.HealthPath, res.Status)
	}
	return nil
}

// Command convert is the fluid-ng-convert service: it turns office, ODF and PDF attachments into plain
// text (for the search index) and into PDF (for preview), without OnlyOffice. It answers HTTP on a
// local socket held by systemd, and shells out to LibreOffice and pdftotext under a strict budget.
//
//	convert -listen systemd                    the socket systemd passes (production)
//	convert -listen unix:/tmp/convert.sock      a Unix socket (local use)
//	convert -listen 127.0.0.1:7085              a loopback port (local use)
//	convert -health unix:/run/.../convert.sock  ask a running instance, then exit
//
// Endpoints: POST /text and POST /pdf (body = the document, header X-Filename = its name), GET
// /healthz. No secret is ever passed on the command line.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/cli"
	"github.com/fluid-ng/modules/front/internal/convert"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// options are the command's flags. -status and -marker were -etat and -marqueur before the renaming: the old
// names are hidden aliases, for the scripts already installed (fluid-ng-convert-config calls -etat).
// They are a dated exemption: they go once nothing installed calls them, that is
// once every installed fluid-ng-convert-config calls -status, as a later one will.
type options struct {
	listen, health, status, marker, soffice, pdftotext, workdir string
	maxInput                                                    int64
	timeout                                                     time.Duration
	workers, queue                                              int
}

// newOptions defines the flags on fs; their help is said in l.
func newOptions(fs *flag.FlagSet, l *i18n.Lang) *options {
	o := &options{}
	fs.StringVar(&o.listen, "listen", "systemd", `listen spec: "systemd", "unix:/path", or "host:port"`)
	fs.StringVar(&o.health, "health", "", "ask the service at this spec whether it answers, then exit")
	fs.StringVar(&o.status, "status", "", "ask the service at this spec for its status report (etat.json), print it, then exit")
	fs.StringVar(&o.marker, "marker", markerPlace(), "path whose existence means the module is installed (reported by /etat)")
	fs.StringVar(&o.soffice, "soffice", "soffice", "path to the LibreOffice launcher")
	fs.StringVar(&o.pdftotext, "pdftotext", "pdftotext", "path to poppler's pdftotext")
	fs.Int64Var(&o.maxInput, "max-input", 50<<20, "largest accepted document, in bytes")
	fs.DurationVar(&o.timeout, "timeout", 45*time.Second, "deadline for one document")
	fs.IntVar(&o.workers, "workers", 2, "documents converted at once")
	fs.IntVar(&o.queue, "queue", 8, "requests allowed to wait beyond workers")
	fs.StringVar(&o.workdir, "workdir", "", "parent of the throwaway per-document directories (default: the system temp)")
	cli.Alias(fs, "status", "etat")
	cli.Alias(fs, "marker", "marqueur")
	fs.Usage = cli.Usage(fs, l, l.Tf("Usage of %s:", fs.Name()))
	return o
}

func main() {
	l := i18n.Process() // FLUID_NG_LANG, English by default
	o := newOptions(flag.CommandLine, l)
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	if o.health != "" {
		if err := health(o.health, 3*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, "convert: -health:", err)
			os.Exit(1)
		}
		return
	}

	if o.status != "" {
		if err := printEtat(o.status, 3*time.Second); err != nil {
			fmt.Fprintln(os.Stderr, "convert: -status:", err)
			os.Exit(1)
		}
		return
	}

	conv := convert.New(convert.Tools{Soffice: o.soffice, PDFToText: o.pdftotext},
		convert.Options{MaxInput: o.maxInput, Timeout: o.timeout, Workers: o.workers, Queue: o.queue, WorkDir: o.workdir})
	if err := conv.CheckTools(); err != nil {
		fmt.Fprintln(os.Stderr, "convert:", err)
		os.Exit(1)
	}

	listeners, err := listenAll(o.listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "convert: -listen:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// One HTTP server per socket. The webmail's socket ("front") serves only /pdf (preview); it never
	// needs to read attachment text. Every other socket (mailboxd/the index extension) serves it all.
	var servers []*http.Server
	done := make(chan error, len(listeners))
	for name, l := range listeners {
		srv := &http.Server{Handler: routesFor(name, conv, o.marker, logger), ReadHeaderTimeout: 10 * time.Second}
		servers = append(servers, srv)
		logger.Info("convert: serving", "socket", name, "workers", o.workers, "queue", o.queue)
		go func(s *http.Server, l net.Listener) { done <- s.Serve(l) }(srv, l)
	}
	// First health check in the background, once the sockets are being served: a soffice start-up never
	// delays serving (the systemd socket already accepts connections). A broken LibreOffice then shows up
	// as degraded in /etat; /pdf keeps its usual codes.
	conv.RefreshHealthAsync()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		for _, s := range servers {
			_ = s.Shutdown(sctx)
		}
	}()
	for range servers {
		if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "convert:", err)
			os.Exit(1)
		}
	}
}

// routesFor picks the endpoints a socket exposes. The "front" socket (the webmail) gets preview only.
func routesFor(socket string, conv *convert.Converter, marker string, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("POST /pdf", handle(conv, logger, true))
	if socket != "front" {
		// The webmail socket ("front") gets preview only; the mbox socket also serves /text and the
		// health report /etat (read by fluid-ng-convert-config for the console).
		mux.HandleFunc("POST /text", handle(conv, logger, false))
		mux.HandleFunc("GET /etat", etatHandler(conv, marker))
	}
	return mux
}

const etatModule = "fluid-ng-convert"

// The marker is looked for first under the new name, then under the one from before the renaming to Fluid-NG, when only
// that one exists: a line says so, so that a fallback does not hide a migration that did not happen.
const (
	markerNow    = "/etc/fluid-ng-convert/enabled"
	markerFormer = "/etc/zcs-ng-convert/enabled"
)

// markerLog is where the line of a fallback goes: the service's journal, through its error output.
var markerLog io.Writer = os.Stderr

// markerPlace is the marker to read: the new one when it exists, else the former one when that exists, else the new one.
func markerPlace() string { return placeOf(markerNow, markerFormer) }

func placeOf(now, former string) string {
	if _, err := os.Lstat(now); err == nil {
		return now
	}
	if _, err := os.Lstat(former); err == nil {
		fmt.Fprintf(markerLog, "fluid-ng-convert: %s does not exist, the former place %s is used; the migration did not happen\n", now, former)
		return former
	}
	return now
}

// etatTime formats an instant the way the console's contract wants it: UTC, ISO 8601, seconds, Z.
func etatTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

type erreurJSON struct {
	Texte string `json:"texte"`
	A     string `json:"a"`
}

type etatJSON struct {
	Format         int         `json:"format"`
	Module         string      `json:"module"`
	VerifieA       string      `json:"verifie_a"`
	Installe       bool        `json:"installe"`
	EnMarche       bool        `json:"en_marche"`
	FileAttente    int         `json:"file_attente"`
	DerniereErreur *erreurJSON `json:"derniere_erreur"`
}

// etatHandler answers the console's state contract. en_marche is true because the service is the one
// answering; installe is read from the marker (the module's own lifecycle, set by the config script).
func etatHandler(conv *convert.Converter, marker string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		// Keep the health current without ever blocking this response on a soffice start-up (the self-test,
		// if one is due, runs in the background and only when a worker slot is free).
		conv.RefreshHealthAsync()
		e := etatJSON{
			Format: 1, Module: etatModule, VerifieA: etatTime(time.Now()),
			Installe: fileExists(marker), EnMarche: true, FileAttente: conv.Waiting(),
		}
		// A failing self-test (LibreOffice cannot convert) comes before the sticky last-conversion failure.
		// The service stays en_marche: degraded means it still serves what it can (PDF text, presentations).
		if text, when := conv.ReportError(); !when.IsZero() {
			e.DerniereErreur = &erreurJSON{Texte: text, A: etatTime(when)}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(e)
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// printEtat fetches /etat from a running instance and prints it, for the config script to store.
func printEtat(spec string, timeout time.Duration) error {
	network, address := "tcp", spec
	if strings.HasPrefix(spec, "unix:") {
		network, address = "unix", strings.TrimPrefix(spec, "unix:")
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	}}
	resp, err := client.Get("http://convert/etat")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("unexpected status: %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return err
	}
	os.Stdout.Write(body)
	return nil
}

// handle reads the body (bounded), runs the conversion, and maps each failure to a status a caller
// can act on: 415 unsupported, 413 too large, 422 the input was rejected on the reader's bounds (a
// client fault, not an engine failure), 503 busy (retry), 504 timed out, 499 the client went away,
// 502 the tool failed.
func handle(conv *convert.Converter, logger *slog.Logger, wantPDF bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.Header.Get("X-Filename")
		if name == "" {
			http.Error(w, "X-Filename header required", http.StatusBadRequest)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, conv.MaxInput())
		data, err := io.ReadAll(r.Body)
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "document too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "read error", http.StatusBadRequest)
			return
		}
		var out []byte
		if wantPDF {
			out, err = conv.PDF(r.Context(), name, data)
		} else {
			out, err = conv.Text(r.Context(), name, data)
		}
		switch {
		case err == nil:
			if wantPDF {
				w.Header().Set("Content-Type", "application/pdf")
			} else {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			}
			w.Write(out)
		case errors.Is(err, convert.ErrUnsupported):
			http.Error(w, "unsupported document type", http.StatusUnsupportedMediaType)
		case errors.Is(err, convert.ErrRejected):
			// a client fault (the reader's own bounds, or a malformed container): 422, and NOT a
			// service failure, so it never reached LastError. The err text can carry an attacker-chosen
			// zip entry name; it stays in the service log, never in the console health report.
			logger.Info("convert: input rejected", "name", name, "err", err)
			http.Error(w, "input rejected", http.StatusUnprocessableEntity)
		case errors.Is(err, convert.ErrBusy):
			w.Header().Set("Retry-After", "5")
			http.Error(w, "busy", http.StatusServiceUnavailable)
		case errors.Is(err, context.Canceled):
			// the client went away before we answered; nothing to send, not a service failure. 499 is
			// nginx's "client closed request".
			http.Error(w, "client cancelled", 499)
		case errors.Is(err, context.DeadlineExceeded):
			http.Error(w, "conversion timed out", http.StatusGatewayTimeout)
		default:
			logger.Warn("convert: conversion failed", "name", name, "err", err)
			http.Error(w, "conversion failed", http.StatusBadGateway)
		}
	}
}

// listenAll opens the listen spec, keyed by socket name. "systemd" takes the sockets systemd holds
// for this service (one or more, by FileDescriptorName): they stay systemd's across a stop, restart
// or crash, so no other local account can take their place. A unix path or host:port, for local use,
// is a single socket named "mbox" (the full set of endpoints).
func listenAll(spec string) (map[string]net.Listener, error) {
	switch {
	case spec == "systemd":
		return systemdListeners(os.Getenv, os.Getpid(), sdListenFDsStart)
	case strings.HasPrefix(spec, "unix:"):
		path := strings.TrimPrefix(spec, "unix:")
		_ = os.Remove(path)
		l, err := net.Listen("unix", path)
		if err != nil {
			return nil, err
		}
		return map[string]net.Listener{"mbox": l}, nil
	default:
		l, err := net.Listen("tcp", spec)
		if err != nil {
			return nil, err
		}
		return map[string]net.Listener{"mbox": l}, nil
	}
}

const sdListenFDsStart = 3

// systemdListeners reads the sd_listen_fds protocol: the sockets meant for this very process, keyed
// by their FileDescriptorName (LISTEN_FDNAMES). The first unnamed one, if any, is "mbox".
func systemdListeners(getenv func(string) string, pid int, startFD uintptr) (map[string]net.Listener, error) {
	if p, _ := strconv.Atoi(getenv("LISTEN_PID")); p != pid {
		return nil, errors.New("no socket passed by systemd to this process (LISTEN_PID)")
	}
	n, err := strconv.Atoi(getenv("LISTEN_FDS"))
	if err != nil || n < 1 {
		return nil, fmt.Errorf("at least one socket expected, LISTEN_FDS=%q", getenv("LISTEN_FDS"))
	}
	names := strings.Split(getenv("LISTEN_FDNAMES"), ":")
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		_ = os.Unsetenv(k)
	}
	out := map[string]net.Listener{}
	for i := 0; i < n; i++ {
		name := "mbox"
		if i < len(names) && names[i] != "" && names[i] != "unknown" {
			name = names[i]
		}
		f := os.NewFile(startFD+uintptr(i), name)
		l, err := net.FileListener(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("systemd socket %q: %w", name, err)
		}
		out[name] = l
	}
	return out, nil
}

// health asks a running instance's /healthz over the same kind of spec and reports whether it is up.
func health(spec string, timeout time.Duration) error {
	network, address := "tcp", spec
	if strings.HasPrefix(spec, "unix:") {
		network, address = "unix", strings.TrimPrefix(spec, "unix:")
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	}}
	resp, err := client.Get("http://convert/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	if resp.StatusCode != 200 || !bytes.Contains(body, []byte("ok")) {
		return fmt.Errorf("unexpected health answer: %s", resp.Status)
	}
	return nil
}

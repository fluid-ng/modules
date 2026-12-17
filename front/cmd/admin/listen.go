// SPDX-License-Identifier: AGPL-3.0-or-later

package main

// Taken from cmd/eas (branch eas-module) on 2026-11-08: the same socket contract with systemd and the
// same health check for the module's configuration tool. To be shared once both are merged.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// listenOn opens the listen address. "systemd" takes the socket systemd holds for this service: the
// endpoint then stays systemd's while the service stops, restarts or crashes, and no other local
// account can take it in between to collect the passwords nginx forwards.
func listenOn(spec string) (net.Listener, error) {
	if spec == "systemd" {
		return systemdListener(os.Getenv, os.Getpid(), sdListenFDsStart)
	}
	return net.Listen("tcp", spec)
}

// sdListenFDsStart is the first descriptor systemd passes (SD_LISTEN_FDS_START).
const sdListenFDsStart = 3

// systemdListener reads the sd_listen_fds protocol: one socket, meant for this very process.
func systemdListener(getenv func(string) string, pid int, fd uintptr) (net.Listener, error) {
	if getenv("LISTEN_PID") != strconv.Itoa(pid) {
		return nil, errors.New("-listen systemd: no socket passed by systemd to this process (LISTEN_PID)")
	}
	if n := getenv("LISTEN_FDS"); n != "1" {
		return nil, fmt.Errorf("-listen systemd: one socket expected, LISTEN_FDS=%q", n)
	}
	// What a child would inherit is not meant for it.
	for _, k := range []string{"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES"} {
		os.Unsetenv(k)
	}
	f := os.NewFile(fd, "systemd")
	defer f.Close() // FileListener keeps its own copy
	l, err := net.FileListener(f)
	if err != nil {
		return nil, fmt.Errorf("-listen systemd: %w", err)
	}
	return l, nil
}

// health asks a running console for /healthz, over TCP or a Unix socket: the check of
// fluid-ng-admin-config. Never through an HTTP proxy of the environment.
func health(target string, timeout time.Duration) error {
	network, address := "tcp", target
	if path, ok := strings.CutPrefix(target, "unix:"); ok {
		network, address = "unix", path
	}
	client := &http.Client{Timeout: timeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, address)
		},
	}}
	res, err := client.Get("http://localhost/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("/healthz: %s", res.Status)
	}
	return nil
}

// serve answers until ctx ends, then gives requests under way grace to finish: an action whose
// intention is written should get its result written too.
func serve(ctx context.Context, l net.Listener, h http.Handler, grace time.Duration) error {
	// No WriteTimeout: deploying a certificate takes minutes (zmcertmgr on every service), and the
	// route gives it 300 s. A request is read within 30 s, the largest form being 64 KiB.
	server := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(l) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	wait, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	return server.Shutdown(wait)
}

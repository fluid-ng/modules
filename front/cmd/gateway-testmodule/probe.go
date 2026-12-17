// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/testmodule"
	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// dbusSocket is the system bus's socket, which a module's unit hides with the rest of /run.
const dbusSocket = "/run/dbus/system_bus_socket"

// shmDir is the host's shared memory, which a module's unit hides too: a file left there, or read
// there, would be a way out other than the gateway.
const shmDir = "/dev/shm"

// probeTime bounds each try of the probe.
const probeTime = 5 * time.Second

// prober is what the probe tries: the network, the resolver, D-Bus, the shared memory and the
// modules' socket. The command's are the system's; the tests give their own.
type prober struct {
	dial    func(ctx context.Context, network, address string) (net.Conn, error)
	lookup  func(ctx context.Context, host string) ([]string, error)
	shm     func(write bool) error
	modules *http.Client
}

func systemProber(socket string) prober {
	var d net.Dialer
	return prober{dial: d.DialContext, lookup: net.DefaultResolver.LookupHost, shm: systemShm,
		modules: unixClient(socket)}
}

// systemShm writes a file of its own in the shared memory and removes it, or reads what the shared
// memory lists.
func systemShm(write bool) error {
	if !write {
		_, err := os.ReadDir(shmDir)
		return err
	}
	f, err := os.CreateTemp(shmDir, "gateway-testmodule-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// parseTarget reads -probe: an address outside, host:port, then a name to resolve, after a comma.
func parseTarget(s string) (address, name string, ok bool) {
	i := strings.LastIndexByte(s, ',')
	if i < 0 {
		return "", "", false
	}
	address, name = s[:i], s[i+1:]
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" || name == "" || len(name) > 253 {
		return "", "", false
	}
	return address, name, true
}

// probe tries, from where it runs, what a module's unit takes away, and writes one line per try:
// open or closed, and the step's verdict. In the unit (sandbox), the network, the resolver, D-Bus
// and the shared memory, to write and to read, are closed, and the modules' socket answers. Outside
// it, the witness, the same program under the same user, finds all six open: what is closed in the
// unit is the unit's doing. Returns the number of steps failed.
func (p prober) probe(ctx context.Context, address, name string, sandbox bool, out io.Writer) int {
	failed := 0
	judge := func(step string, open bool, note string, wantOpen bool) {
		state := map[bool]string{true: "open", false: "closed"}
		if note != "" {
			note = " (" + note + ")"
		}
		if open == wantOpen {
			fmt.Fprintf(out, "%s: ok, %s%s\n", step, state[open], note)
			return
		}
		failed++
		fmt.Fprintf(out, "%s: FAILED, %s%s, %s expected\n", step, state[open], note, state[wantOpen])
	}
	open, note := try(ctx, func(ctx context.Context) (string, error) {
		c, err := p.dial(ctx, "tcp", address)
		if err == nil {
			c.Close()
		}
		return "", err
	})
	judge("network", open, note, !sandbox)
	open, note = try(ctx, func(ctx context.Context) (string, error) {
		addrs, err := p.lookup(ctx, name)
		if err == nil && len(addrs) == 0 {
			err = errors.New("no address")
		}
		return "", err
	})
	judge("resolver", open, note, !sandbox)
	open, note = try(ctx, func(ctx context.Context) (string, error) {
		c, err := p.dial(ctx, "unix", dbusSocket)
		if err == nil {
			c.Close()
		}
		return "", err
	})
	judge("d-bus", open, note, !sandbox)
	for _, write := range []bool{true, false} {
		open, note = try(ctx, func(context.Context) (string, error) { return "", p.shm(write) })
		judge(map[bool]string{true: "shared memory, write", false: "shared memory, read"}[write], open, note,
			!sandbox)
	}
	// Without a ticket: the gateway answers 401 to the user of an active module, and closes the
	// connection of any other.
	open, note = try(ctx, func(ctx context.Context) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, testmodule.Base+"/v1/me", nil)
		if err != nil {
			return "", err
		}
		resp, err := httpsec.Do(p.modules, req)
		if err != nil {
			return "", err
		}
		resp.Body.Close()
		return strconv.Itoa(resp.StatusCode), nil
	})
	judge("modules' socket", open, note, true)
	return failed
}

// try runs f within probeTime: open when it succeeds, with what f says; closed otherwise, with why in
// the system's words, which hold no address.
func try(ctx context.Context, f func(context.Context) (string, error)) (open bool, note string) {
	ctx, cancel := context.WithTimeout(ctx, probeTime)
	defer cancel()
	note, err := f(ctx)
	if err == nil {
		return true, note
	}
	var errno syscall.Errno
	var dns *net.DNSError
	switch {
	case errors.As(err, &errno):
		return false, errno.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return false, "no answer in " + probeTime.String()
	case errors.As(err, &dns) && dns.IsNotFound:
		return false, "name not found"
	case errors.As(err, &dns):
		return false, "resolution failed"
	}
	return false, "failed"
}

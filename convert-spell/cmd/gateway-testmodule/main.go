// SPDX-License-Identifier: AGPL-3.0-or-later

// Command gateway-testmodule plays, as a module, the path an assistant takes on the gateway's
// modules' socket, without a model, as package testmodule says. It runs under the user of an
// active module, whose manifest only a test key signs.
//
// The ticket comes on standard input, as the webmail gives it, never from the command line, and
// nothing prints it. The report gives verdicts, codes and counts, never what the mailbox holds: it
// can go into a runbook as it is.
//
// With -probe, it plays the sandbox of a module's unit instead (probe.go): from inside the unit, an
// address outside, a name, D-Bus and /dev/shm are out of reach, and the modules' socket answers;
// -expect host is the witness, outside the unit, where all answer.
//
// It is a test tool: it is not part of the fluid-ng-gateway package.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/testmodule"
)

const (
	exitConform = 0
	exitFailed  = 1
	exitUsage   = 2
	exitPrereq  = 3
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout))
}

func run(args []string, stdin io.Reader, out io.Writer) int {
	fs := flag.NewFlagSet("gateway-testmodule", flag.ContinueOnError)
	fs.SetOutput(out)
	socket := fs.String("socket", "/run/fluid-ng-gateway/modules.sock", "the modules' socket")
	text := fs.String("text", "", "the words of the search; none: every message")
	target := fs.String("probe", "", "instead of the path, the sandbox: HOST:PORT outside, then a NAME to resolve")
	expect := fs.String("expect", "", "with -probe: sandbox, in the module's unit (by default), or host, the witness")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return usage(out)
	}
	if *target != "" || *expect != "" {
		address, name, ok := parseTarget(*target)
		if !ok || *text != "" || (*expect != "" && *expect != "sandbox" && *expect != "host") {
			return usage(out)
		}
		failed := systemProber(*socket).probe(context.Background(), address, name, *expect != "host", out)
		return verdict(out, failed, nil)
	}
	ticket, ok := readTicket(stdin)
	if !ok {
		fmt.Fprintln(out, "prerequisite: one ticket on standard input, as the webmail gives it")
		return exitPrereq
	}
	failed, err := testmodule.Play(unixClient(*socket), ticket, *text, out)
	return verdict(out, failed, err)
}

func usage(out io.Writer) int {
	fmt.Fprintln(out, "usage: gateway-testmodule [-socket PATH] [-text WORDS] < ticket")
	fmt.Fprintln(out, "       gateway-testmodule [-socket PATH] -probe HOST:PORT,NAME [-expect sandbox|host]")
	return exitUsage
}

// verdict says the run's last line and gives its exit code.
func verdict(out io.Writer, failed int, err error) int {
	switch {
	case errors.Is(err, testmodule.ErrSocket):
		fmt.Fprintf(out, "prerequisite: %v\n", err)
		return exitPrereq
	case err != nil:
		fmt.Fprintf(out, "verdict: %v\n", err)
		return exitFailed
	case failed > 0:
		fmt.Fprintf(out, "verdict: %d step(s) failed\n", failed)
		return exitFailed
	}
	fmt.Fprintln(out, "verdict: conform")
	return exitConform
}

// ticketShape is a ticket as the gateway draws it.
var ticketShape = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// readTicket reads the one line of standard input.
func readTicket(r io.Reader) (string, bool) {
	s := bufio.NewScanner(io.LimitReader(r, 1024))
	if !s.Scan() {
		return "", false
	}
	t := strings.TrimSpace(s.Text())
	return t, ticketShape.MatchString(t)
}

// unixClient speaks HTTP on the socket, whatever the URL's host.
func unixClient(socket string) *http.Client {
	var d net.Dialer
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return d.DialContext(ctx, "unix", socket)
		},
	}}
}

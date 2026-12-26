// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Daemon is the state of one daemon after a restart that stopped.
type Daemon struct {
	Name string `json:"name" former:"nom"`
	// Running: its status command exited 0. Unknown counts as not running.
	Running bool `json:"running" former:"en_marche"`
}

// daemon names a daemon and the tool whose status says whether it runs. A status that exits 0
// says it runs; what each tool returns is checked on a test VM (A22).
type daemon struct{ name, tool string }

var (
	daemonLDAP     = daemon{"ldap", "ldap"}
	daemonMailboxd = daemon{"mailboxd", "zmmailboxdctl"}

	// allDaemons: what a restart touches, in its order.
	allDaemons = []daemon{daemonLDAP, daemonMailboxd}
)

// restartSteps: LDAP, then mailboxd, in one gesture, because `ldap restart` without
// `zmmailboxdctl restart` breaks mailboxd (docs/admin/certificats.md, § 6.10). After each step,
// the daemon it relaunched is read by its status: a code 0 proves nothing (§ 3.3). The MTA is not
// restarted: its reload is enough, and goes with the proxy's (V12).
var restartSteps = []struct {
	tool, verb string
	checks     []daemon
}{
	{"ldap", "restart", []daemon{daemonLDAP}},
	{"zmmailboxdctl", "restart", []daemon{daemonMailboxd}},
}

const (
	// sudoPath runs the one command of the gestures outside /opt/zimbra/bin: the MTA's reload, which
	// Zimbra's sudoers grants zimbra without a password (V12). -n: never a prompt.
	sudoPath = "/usr/bin/sudo"
	// postfixPath is the reload of stock Zimbra, whose sudoers grants it to zimbra as it is.
	postfixPath = "/opt/zimbra/common/sbin/postfix"
	// zmpostfixName is the product's own wrapper, in Zimbra's libexec: where the product's sudoers (its MTA
	// hardening) grants zimbra nothing but this, "the only way for the zimbra account to run postfix". Postfix
	// itself is refused there: "sudo -n postfix reload" fails, and the MTA keeps serving the old certificate.
	zmpostfixName = "zmpostfix"
	libexecDir    = "/opt/zimbra/libexec"
)

// StateBound: once a restart has stopped, how long the reading of each daemon's state may take,
// beyond the bound of the gesture. The agent adds it to the bound of a restart.
const StateBound = 30 * time.Second

// reload: `zmproxyctl reload`, then `sudo -n <the MTA's tool> reload` (§ 6.10): the product's wrapper zmpostfix when
// it is there, else Postfix's own command, which stock Zimbra's sudoers grants.
// Neither relaunches a daemon: master, amavisd and saslauthd keep their pid (V12). Whether each
// service serves the new certificate is checked by the agent, port by port (§ 6.11).
func (g *Gestures) reload(ctx context.Context) Response {
	proxy := g.run(ctx, maxOutput, "zmproxyctl", "reload")
	if !proxy.ok() {
		return Response{Error: fmt.Sprintf("Reloading the proxy failed (\"%s\", code %d); the MTA was not reloaded.", proxy.Command, proxy.Code), Steps: []Step{proxy}}
	}
	mta := g.runAt(ctx, maxOutput, g.sudo(), "-n", g.mtaTool(), "reload")
	steps := []Step{proxy, mta}
	if !mta.ok() {
		return Response{Error: fmt.Sprintf("Reloading the MTA failed (\"%s\", code %d); the proxy was reloaded.", mta.Command, mta.Code), Steps: steps}
	}
	return Response{OK: true, Steps: steps}
}

// mtaTool is what sudo runs to reload the MTA: Zimbra's libexec/zmpostfix when it is a file there, else Postfix's command.
func (g *Gestures) mtaTool() string {
	dir := g.Libexec
	if dir == "" {
		dir = libexecDir
	}
	wrapper := filepath.Join(dir, zmpostfixName)
	if st, err := os.Stat(wrapper); err == nil && st.Mode().IsRegular() {
		return wrapper
	}
	return postfixPath
}

func (g *Gestures) sudo() string {
	if g.Sudo != "" {
		return g.Sudo
	}
	return sudoPath
}

// restart runs the steps in order. A step that fails, or after which one of its daemons does not
// run, stops the gesture there, without going back: going back would ask for the same restart.
// The answer then gives the state of each daemon.
func (g *Gestures) restart(ctx context.Context) Response {
	var steps []Step
	for _, st := range restartSteps {
		s := g.run(ctx, maxOutput, st.tool, st.verb)
		steps = append(steps, s)
		if !s.ok() {
			return g.stopped(ctx, steps, fmt.Sprintf("The restart stopped at \"%s\" (code %d).", s.Command, s.Code))
		}
		for _, d := range st.checks {
			c := g.run(ctx, maxStatus, d.tool, "status")
			steps = append(steps, c)
			if !c.ok() {
				return g.stopped(ctx, steps, fmt.Sprintf("The restart stopped after \"%s\": %s is not running (\"%s\", code %d).", s.Command, d.name, c.Command, c.Code))
			}
		}
	}
	return Response{OK: true, Steps: steps}
}

// stopped answers a restart that stopped, with the state of every daemon it touches. The state is
// read within StateBound, even when the bound of the gesture is past.
func (g *Gestures) stopped(ctx context.Context, steps []Step, msg string) Response {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StateBound)
	defer cancel()
	resp := Response{Error: msg, Steps: steps}
	for _, d := range allDaemons {
		c := g.run(ctx, maxStatus, d.tool, "status")
		resp.Daemons = append(resp.Daemons, Daemon{Name: d.name, Running: c.ok()})
	}
	return resp
}

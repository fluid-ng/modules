// SPDX-License-Identifier: AGPL-3.0-or-later

package console

// The agent's journal, one row per operation: the agent writes one line per step, all under the request of the console
// that started them; the page gives the outcome of the operation, and its lines are unfolded.

import (
	"slices"

	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// journalOp is one operation of the agent's journal.
type journalOp struct {
	First   acmeadmin.Event   // its first line: when, what, by whom
	Steps   []acmeadmin.Event // its lines, the oldest first
	Result  string            // of its end line; without one, a failure or a refusal, or the ok of a lone line that is no command's
	Code    string            // why it failed
	Detail  string            // the agent's text of that failure
	Placed  string            // for a failure after the deployment: what is left to do
	Running bool
	Cut     bool // no end line: the command was stopped, its result is not known
	Partial bool // its first lines are not among those read
	Retry   bool // the reload is what is left, and the page can ask it
	Names   []string
	Cert    string // names and certificate, as the latest line that has them says
}

// Journal groups the lines read, the latest first, by operation, in the order of their latest line. A line of no request
// (the agent's start, a new file of the journal) is an operation of its own.
func (v acmeView) Journal() []journalOp {
	var keys []string
	lines := map[string][]acmeadmin.Event{}
	for _, e := range v.Events {
		key := e.Command
		if key == "" {
			key = "-" + e.ID
		}
		if _, seen := lines[key]; !seen {
			keys = append(keys, key)
		}
		lines[key] = append(lines[key], e)
	}
	ops := make([]journalOp, 0, len(keys))
	for _, key := range keys {
		steps := lines[key]
		slices.Reverse(steps)
		ops = append(ops, v.operationOf(steps))
	}
	return ops
}

func (v acmeView) operationOf(steps []acmeadmin.Event) journalOp {
	o := journalOp{First: steps[0], Steps: steps}
	var (
		end, failed *acmeadmin.Event
		deployed    bool
	)
	for i := range steps {
		e := &steps[i]
		if len(e.Names) > 0 {
			o.Names = e.Names
		}
		if e.Cert != "" {
			o.Cert = e.Cert
		}
		step, result := acmeadmin.WordOf(e.Step), acmeadmin.WordOf(e.Result)
		if step == "end" {
			end = e
			continue
		}
		if result == "error" || result == "refused" {
			failed = e
		}
		if result == "ok" && (step == "deployment" || step == "self-signed" || step == "withdrawal") {
			deployed = true
		}
	}
	var current *acmeadmin.Operation
	if v.State != nil && v.State.Operation != nil && o.First.Command != "" && v.State.Operation.Command == o.First.Command {
		current = v.State.Operation
	}
	switch {
	case end != nil:
		o.Result, o.Code, o.Detail = acmeadmin.WordOf(end.Result), end.Code, end.Detail
	case current != nil && current.Ended.IsZero():
		o.Running = true
		return o
	case failed != nil:
		o.Result, o.Code, o.Detail = acmeadmin.WordOf(failed.Result), failed.Code, failed.Detail
	case len(steps) == 1 && alone(steps[0]):
		o.Result = acmeadmin.WordOf(steps[0].Result)
	default:
		// A command writes an end line: without it, it was stopped on the way, whatever its steps said.
		o.Cut = true
	}
	o.Partial = end != nil && len(o.First.Command) > 0 && acmeadmin.WordOf(o.First.Step) != "request"
	// The present for the latest operation of the agent only, which the state tells; what an older one left may be done.
	latest := current != nil && v.OrderUnserved()
	switch {
	case !deployed:
	case o.Cut:
		o.Placed = i18n.Mark("The certificate was deployed; what followed is not known.")
	case o.Result != "error" || failed == nil:
	case acmeadmin.WordOf(failed.Step) == "reload" && latest:
		o.Placed, o.Retry = i18n.Mark("The certificate is in place; the proxy or the MTA remains to be reloaded."), true
	case acmeadmin.WordOf(failed.Step) == "reload":
		o.Placed = i18n.Mark("The certificate was deployed; the reload of the proxy or the MTA had failed.")
	case acmeadmin.WordOf(failed.Step) == "verification" && latest:
		o.Placed, o.Retry = i18n.Mark("The certificate is in place; a port does not serve it yet."), true
	case acmeadmin.WordOf(failed.Step) == "verification":
		o.Placed = i18n.Mark("The certificate was deployed; a port was not serving it.")
	}
	return o
}

// alone: a line the agent writes outside any command, or with no step: its own result is all there is to it.
func alone(e acmeadmin.Event) bool {
	switch acmeadmin.WordOf(e.Step) {
	case "", "drift", "alert":
		return true
	}
	return false
}

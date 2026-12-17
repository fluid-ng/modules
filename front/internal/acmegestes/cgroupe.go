// SPDX-License-Identifier: AGPL-3.0-or-later

package acmegestes

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// cgroupRoot: where the cgroup v2 hierarchy is mounted; procSelf: this process in /proc.
	cgroupRoot = "/sys/fs/cgroup"
	procSelf   = "/proc/self"
)

// instanceAlone: the relance runs only alone in the control group of its instance
// (docs/admin/certificats.md, § 3.3). The daemons it relaunches stay in that group after it
// exits (KillMode=process). Processes already there would mean that the name of an instance came
// back while the instance that bore it still holds its daemons: a relaunch from it would mix two
// relances in one group. It is closed by default: a group that cannot be read, or that does not
// hold this process, is a refusal too.
func (g *Gestures) instanceAlone() error {
	self, root := g.ProcSelf, g.Cgroup
	if self == "" {
		self = procSelf
	}
	if root == "" {
		root = cgroupRoot
	}
	refuse := func(why string) error {
		return &Refusal{Message: "The renewal cannot read its control group (" + why + "): nothing is restarted."}
	}
	b, err := readLimited(filepath.Join(self, "cgroup"))
	if err != nil {
		return refuse(err.Error())
	}
	// cgroup v2: the one line "0::<path>".
	var group string
	for _, line := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			group = p
			break
		}
	}
	if group == "" || !strings.HasPrefix(group, "/") || filepath.Clean(group) != group || group == "/" {
		return refuse(fmt.Sprintf("no group of the unified hierarchy, or an unexpected path: %.80q", group))
	}
	b, err = readLimited(filepath.Join(root, group, "cgroup.procs"))
	if err != nil {
		return refuse(err.Error())
	}
	me, others := false, 0
	for _, f := range strings.Fields(string(b)) {
		pid, err := strconv.Atoi(f)
		if err != nil || pid <= 0 {
			return refuse(fmt.Sprintf("unreadable line: %.20q", f))
		}
		if pid == os.Getpid() {
			me = true
		} else {
			others++
		}
	}
	if !me {
		return refuse("the group read does not hold the renewal itself")
	}
	if others > 0 {
		return &Refusal{Message: fmt.Sprintf("This renewal's control group already holds %d other process(es), probably the daemons of a previous renewal under the same instance name: nothing is restarted.", others)}
	}
	return nil
}

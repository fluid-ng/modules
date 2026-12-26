// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

import (
	"fmt"
	"net/http"
)

// HealthPath is the route of fluid-ng-admin-config's check, on console.sock.
const HealthPath = "/health"

// health says whether the agent serves: 200, or 503 once it has stopped on a failure of its journal.
// It asks no token and judges no right: console.sock is open to fluid-ng-acme and the group
// fluid-ng-admin only. It writes nothing, neither to the journal nor to the state, and takes no lock: a
// deployment under way does not hold it.
func (a *Agent) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if a.stopped.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, "stopped: the journal is no longer written")
		return
	}
	fmt.Fprintln(w, "ok")
}

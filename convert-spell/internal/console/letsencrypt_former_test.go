// SPDX-License-Identifier: AGPL-3.0-or-later

package console

import (
	"maps"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/acme"
	"github.com/fluid-ng/modules/front/internal/acmeadmin"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// The lines the agent wrote before the names went English are read still: a renewal that failed under
// certificat.acme.renouveler gives its message, and the words of the page say the former names.
func TestAgentLinesUnderFormerNames(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	v := acmeView{Now: now, State: &acmeadmin.State{Renewal: &acmeadmin.Renewal{Failures: 2, Due: now.Add(-time.Hour)}},
		Events: []acmeadmin.Event{
			{Action: "certificat.acme.renouveler", Step: "fin", Result: "erreur", Detail: "the directory does not answer"},
		}}
	if got := v.RenewalMessage(); got != "the directory does not answer" {
		t.Errorf("RenewalMessage under the former name: %q", got)
	}
	english, french := i18n.Choose("en"), i18n.Choose("fr")
	for former, want := range map[string][2]string{
		"certificat.acme.essai":      {"dry run", "essai à blanc"},
		"certificat.acme.obtenir":    {"obtain", ""},
		"certificat.acme.renouveler": {"renew", ""},
		"agent.demarrage":            {"agent start", ""},
		"certificat.autosigne":       {"self-signed", ""},
	} {
		if got := acmeWordIn(english, former); got != want[0] {
			t.Errorf("acmeWordIn(en, %q) = %q, want %q", former, got, want[0])
		}
		if want[1] != "" {
			if got := acmeWordIn(french, former); got != want[1] {
				t.Errorf("acmeWordIn(fr, %q) = %q, want %q", former, got, want[1])
			}
		}
	}
}

// The agent and the console each have the table of the former names, and the two are the same.
func TestFormerActionTablesAgree(t *testing.T) {
	agent, console := acme.FormerActions(), acmeadmin.FormerActions()
	if len(agent) != 14 || !maps.Equal(agent, console) {
		t.Errorf("the tables differ: agent %v, console %v", agent, console)
	}
	for former, present := range agent {
		if acme.ActionOf(former) != present || acmeadmin.ActionOf(former) != present || acme.ActionOf(present) != present {
			t.Errorf("%s: %s, %s", former, acme.ActionOf(former), acmeadmin.ActionOf(former))
		}
	}
}

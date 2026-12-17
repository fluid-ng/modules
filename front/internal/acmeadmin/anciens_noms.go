// SPDX-License-Identifier: AGPL-3.0-or-later

package acmeadmin

// formerActions are the names the agent's actions had before they went English, with the name that
// took each one's place: a journal begun earlier keeps its lines, and the console takes a former name
// for the present one when it reads them. The agent's package has the same table; a test of the
// console holds the two equal.
var formerActions = map[string]string{
	"agent.demarrage":            "agent.start",
	"agent.arret":                "agent.stop",
	"certificat.etat":            "certificate.state",
	"certificat.fenetre":         ActionWindow,
	"certificat.acme.compte":     "certificate.acme.account",
	"certificat.acme.controles":  "certificate.acme.checks",
	"certificat.acme.essai":      ActionTry,
	"certificat.acme.obtenir":    ActionObtain,
	"certificat.acme.renouveler": ActionRenew,
	"certificat.acme.mode":       ActionMode,
	"certificat.acme.retirer":    ActionWithdraw,
	"certificat.autosigne":       ActionSelf,
	"certificat.recharger":       ActionReload,
	"certificat.redemarrer":      ActionRestart,
}

// FormerActions is the table of the former names, each with the name that took its place.
func FormerActions() map[string]string {
	out := make(map[string]string, len(formerActions))
	for former, present := range formerActions {
		out[former] = present
	}
	return out
}

// ActionOf is the present name of the action of a line read from the journal, whatever name it was
// written under.
func ActionOf(action string) string {
	if present, ok := formerActions[action]; ok {
		return present
	}
	return action
}

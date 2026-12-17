// SPDX-License-Identifier: AGPL-3.0-or-later

package acme

// formerActions are the names the agent's actions had before they went English: a journal begun
// earlier keeps its lines, the chain is not rewritten, and what reads it takes a former name for the
// present one. Its lines carry the Obtain and Renew that a state of version 1 is taken over from.
var formerActions = map[string]string{
	"agent.demarrage":            ActionStart,
	"agent.arret":                ActionStop,
	"certificat.etat":            ActionRead,
	"certificat.fenetre":         ActionWindow,
	"certificat.acme.compte":     ActionAccount,
	"certificat.acme.controles":  ActionControls,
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

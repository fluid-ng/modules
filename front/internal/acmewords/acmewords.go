// SPDX-License-Identifier: AGPL-3.0-or-later

// Package acmewords holds the words the agent of the certificates and its console said before they went
// English, as one table per vocabulary. The two programs read them (a line of the journal, an answer of an
// agent that was not updated), and each registers all of them: a program never lacks the table that a field
// of its own names. The tables of the journal are never retired.
package acmewords

import "github.com/fluid-ng/modules/front/internal/dialect"

func init() {
	dialect.Vocabulary("reason", map[string]string{
		"right":       "droit",
		"request":     "requete",
		"busy":        "occupe",
		"state":       "etat",
		"read":        "lecture",
		"stop":        "arret",
		"terms":       "conditions",
		"names":       "noms",
		"closed":      "fermee",
		"account":     "compte",
		"actions":     "gestes",
		"chain":       "chaine",
		"challenges":  "defis",
		"window":      "fenetre",
		"summary":     "recapitulatif",
		"limit":       "limite",
		"silent":      "muet",
		"previous":    "precedent",
		"expiry":      "expiration",
		"drift":       "derive",
		"unreachable": "injoignable",
		"answer":      "reponse",
	})
	dialect.Vocabulary("step", map[string]string{
		"request":      "demande",
		"end":          "fin",
		"drift":        "derive",
		"choice":       "choix",
		"domains":      "domaines",
		"names":        "noms",
		"probes":       "sondes",
		"state":        "etat",
		"order":        "commande",
		"challenge":    "defi",
		"finalization": "finalisation",
		"chain":        "chaine",
		"key":          "cle",
		"history":      "historique",
		"before":       "avant",
		"deployment":   "deploiement",
		"pending":      "attente",
		"reload":       "rechargement",
		"self-signed":  "autosigne",
		"withdrawal":   "retrait",
		"restart":      "redemarrage",
		"alert":        "alerte",
	})
	dialect.Vocabulary("result", map[string]string{
		"refused": "refuse",
		"error":   "erreur",
	})
	dialect.Vocabulary("mode", map[string]string{
		"automatic": "automatique",
		"manual":    "manuel",
	})
	dialect.Vocabulary("env", map[string]string{
		"staging": "essai",
	})
	dialect.Vocabulary("to", map[string]string{
		"previous":    "precedent",
		"self-signed": "auto-signe",
	})
}

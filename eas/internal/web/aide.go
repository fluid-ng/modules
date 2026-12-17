package web

// HelpRow is a line of the help. Among Keys, « ou » and « puis » are words, not keys.
type HelpRow struct {
	Keys []string
	What string
}

// HelpGroup gathers the keys of one part of the interface.
type HelpGroup struct {
	Title, Note string
	Rows        []HelpRow
}

// HelpOperator is a search criterion.
type HelpOperator struct{ Name, What, Example string }

func keys(what string, k ...string) HelpRow { return HelpRow{Keys: k, What: what} }

var helpPalette = []HelpRow{
	keys("Ouvrir la recherche, depuis n’importe où", "/", "ou", "⌘", "K"),
	keys("Rechercher le texte tapé, dans tous les dossiers", "↵"),
	keys("Choisir une ligne, puis ↵ pour l’ouvrir ou la lancer", "↑", "↓"),
	keys("Affiner : la ligne active devient un critère, l’expéditeur d’un message par exemple", "⇥"),
	keys("Fermer", "Échap"),
}

var helpOperators = []HelpOperator{
	{"de:", "Expéditeur", "de:qonto"},
	{"à:", "Destinataire", "à:compta"},
	{"objet:", "Objet", "objet:facture"},
	{"dans:", "Dossier", "dans:Archives"},
	{"étiquette:", "Étiquette", "étiquette:Finance"},
	{"a:pj", "Avec une pièce jointe", "facture a:pj"},
	{"est:nonlu, est:lu, est:suivi", "État du message", "est:nonlu"},
	{"avant:, après:", "Date", "après:12/11"},
}

var helpGroups = []HelpGroup{
	{Title: "Partout", Rows: []HelpRow{
		keys("Créer ce que montre le module : message, événement, contact, tâche, ou déposer des fichiers", "C"),
		keys("Fermer ce qui est ouvert, ou annuler un formulaire", "Échap"),
	}},
	{Title: "Listes", Note: "Dans le courrier, les contacts, les tâches et les fichiers.", Rows: []HelpRow{
		keys("Ligne suivante ou précédente", "J", "K", "ou", "↓", "↑"),
		keys("Une page plus bas ou plus haut", "Pg↓", "Pg↑"),
		keys("Première ou dernière ligne", "Début", "Fin"),
	}},
	{Title: "Aller à un dossier", Note: "Dans le courrier.", Rows: []HelpRow{
		keys("Boîte de réception", "G", "puis", "I"),
		keys("Suivis", "G", "puis", "S"),
		keys("Brouillons", "G", "puis", "B"),
		keys("Envoyés", "G", "puis", "E"),
		keys("Archives", "G", "puis", "A"),
		keys("Indésirables", "G", "puis", "J"),
		keys("Corbeille", "G", "puis", "C"),
		keys("Choisir une étiquette", "G", "puis", "L"),
	}},
	{Title: "Lire", Rows: []HelpRow{
		keys("Faire défiler le message", "Espace", "ou", "Maj", "Espace"),
		keys("Message suivant ou précédent du fil, ↵ pour le déplier", "N", "P"),
		keys("Tout déplier ou tout replier", ";"),
	}},
	{Title: "Agir sur un mail", Note: "Avec des mails cochés, E, S, U, # et Suppr s’appliquent à toute la sélection.", Rows: []HelpRow{
		keys("Répondre", "R"),
		keys("Répondre à tous", "A"),
		keys("Transférer", "F"),
		keys("Archiver", "E"),
		keys("Suivre, ou ne plus suivre", "S"),
		keys("Marquer comme lu ou non lu", "U"),
		keys("Étiqueter", "L"),
		keys("Déplacer", "V"),
		keys("Mettre à la corbeille, ou supprimer définitivement depuis la corbeille", "#", "ou", "Suppr"),
		keys("Créer une tâche", "T"),
		keys("Cocher la ligne courante, Maj + clic pour une plage, Échap pour tout décocher", "X"),
	}},
	{Title: "Écrire", Rows: []HelpRow{
		keys("Envoyer, annulable pendant 10 secondes", "⌘", "↵"),
		keys("Fermer le panneau : le brouillon est gardé", "Échap"),
		keys("Parcourir les suggestions d’adresses", "↑", "↓"),
		keys("Choisir la suggestion", "↵", "ou", "⇥"),
		keys("Valider l’adresse tapée", ",", "ou", ";"),
		keys("Retirer le dernier destinataire", "⌫"),
	}},
	{Title: "Agenda", Rows: []HelpRow{
		keys("Revenir à aujourd’hui", "T"),
		keys("Période précédente ou suivante", "←", "→"),
		keys("Modifier l’événement ouvert", "E"),
	}},
	{Title: "Contacts", Rows: []HelpRow{
		keys("Écrire au contact ou au groupe", "R"),
		keys("Modifier", "E"),
		keys("Supprimer", "#"),
	}},
	{Title: "Tâches", Rows: []HelpRow{
		keys("Terminer ou rouvrir", "T"),
		keys("Modifier", "E"),
		keys("Supprimer", "#"),
	}},
	{Title: "Fichiers", Rows: []HelpRow{
		keys("Mettre à la corbeille", "#"),
	}},
}

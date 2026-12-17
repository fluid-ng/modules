// SPDX-License-Identifier: AGPL-3.0-or-later

// Package garde finds the French that is left in the sources: the guard of the translation work. It
// reads the Go files with go/parser and reports each string literal that a French lexicon, a French
// accent or French typography gives away, unless a rule of position exempts it (the name of a flag, of
// a form field, of a header, a route pattern: identifiers, not words anyone reads).
package garde

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// lexicon is French words that are not English ones: one of them, alone or in a sentence, gives a literal
// away. A word that is also an English one (message, modifier, signature, files, plus, non, en…) is not here.
var lexicon = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`le la les des du une est pas sur dans pour avec sans vous votre vos nous
		chaque tous toutes toute jeton jetons introuvable inconnu inconnue inconnus octets impossible erreur
		erreurs fichier fichiers aucun aucune trop sont leur leurs ses ces cette elle ils elles mes comptes
		compte domaine domaines ouvert ouverts ouverte jour jours semaine mois heure heures valeur valeurs
		attendu attendus attendue refusé supprimé enregistré envoyé demandé supprimer enregistrer donner
		lancer arrêt démarrage connexion déconnexion plusieurs depuis jusqu quand mais donc comme mot passe oui
		ou et au aux lui ne puis rien fausse autre autres nom noms adresse adresses dossier dossiers
		nouveau nouvelle nouveaux nouvelles annuler valider fermer ouvrir rechercher brouillons corbeille
		suivant suivre suivi imprimer effacer afficher masquer langue couleur partager renommer copier envoyer
		ajouter ajoutez retirer retire choisir choisi choisis choisissez lire lus objet destinataire destinataires
		taille quitter ligne lignes fois avant apres manquant manquante invalide illisible attente fils exclu
		exclus terminer rouvrir vider aujourd demain hier injoignable messagerie serveur serveurs signes
		ponctuation chiffres pourront lien liens carnet carnets fiche fiches donnez vingt replier iront
		ancienne ancien retour limite limites dernier derniers derniere envoi envois nombre nombres droits
		droit plafond effectifs tout cocher
		classe liste listes ressources recherche accueil inattendu porte fuseau avis partage partages vide toujours
		vrai seul seule distante servie joignable administre exclure certificat certificats remplacement qui ici`) {
		m[w] = true
	}
	return m
}()

// soft are French function words that are also English in a name or a code: two of them in a literal
// with a space ("de ma part") give it away, one does not.
var soft = map[string]bool{"de": true, "un": true, "ce": true, "ma": true, "en": true, "ici": true, "ou": true, "et": true}

// phrases are French in whole whatever their words are alone.
var phrases = []string{"de service", "de remplacement"}

// eventName is the shape of the name of an event or of a key: lower-case letters, digits and "_", in two
// parts or more joined by "." (mcp.door, certificat.acme.essai). No one reads it as a text; an accent
// still gives it away, and "toujours." (a word and its full stop) is not of this shape. A French word
// among its parts does too (frenchEvent).
var eventName = regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)+$`)

// dataNames are names that stay as they are, whatever their words: a file name that other tools impose, and the
// former names of the gateway's audit actions, which the readers keep accepting (audit.ActionOf).
var dataNames = map[string]bool{
	"certificat.pem": true,
	"mcp.appel":      true, "mcp.alerte": true, "passerelle.demarrage": true, "mcp.porte": true,
}

// eventWords are the French words of the names of events and of keys that the lexicon does not hold:
// verbs in the infinitive, and nouns that the console's and ACME's audit names are made of. A name made
// of English words (mcp.door, gateway.start) has none. The names that have one wait in waiting.txt,
// where the lots that rename them empty them, with the keys of the shared audit format.
var eventWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`certificat etat fenetre controles essai obtenir renouveler retirer autosigne
		recharger redemarrer deployer administrateur plafond creer accorder donner appareil appareils effacer
		effacement relancer reprise ajout resultat intention demarrage arret requete precedent reponse
		supprimer ajouter lire envoyer ouvrir fermer valider enregistre`) {
		m[w] = true
	}
	return m
}()

// frenchEvent says whether the name of an event or of a key has a French word among its parts.
func frenchEvent(s string) bool {
	if dataNames[s] {
		return false
	}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == '.' || r == '_' }) {
		if lexicon[w] || eventWords[w] {
			return true
		}
	}
	return false
}

// elision is l', d', n', qu', j' in front of a letter: French, and not an English contraction.
var elision = regexp.MustCompile(`(?i)\b(l|d|n|qu|j)'[a-zàâçéèêëîïôùûü]`)

// learned is the words of the French values of the catalogue that no English key holds, folded to
// lower case and without accents (Learn): the French that the lexicon, written by hand, does not know,
// and that has no accent to give it away. Empty until Learn is called.
var learned = map[string]bool{}

var unaccent = strings.NewReplacer("à", "a", "â", "a", "ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "ô", "o", "ù", "u", "û", "u", "ü", "u", "œ", "oe")

// fold lower-cases a word and takes its accents off, so that "réunion" and "reunion" are one word.
func fold(w string) string { return unaccent.Replace(strings.ToLower(w)) }

func wordsOf(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
}

// Learn sets the words that French() reads besides the lexicon: those of the values of fr (English text
// to French text) that are not in any key, four letters or more, for a literal that is a text (it has a
// space) or a label of one capitalised word, and not markup or a pattern. Learn(nil) forgets them.
func Learn(fr map[string]string) {
	learned = map[string]bool{}
	english := map[string]bool{}
	for k := range fr {
		for _, w := range wordsOf(k) {
			english[fold(w)] = true
		}
	}
	for _, v := range fr {
		for _, w := range wordsOf(v) {
			if f := fold(w); len([]rune(f)) >= 4 && !english[f] {
				learned[f] = true
			}
		}
	}
}

// capitalised is a word as a label is written: a capital, then lower-case letters.
var capitalised = regexp.MustCompile(`^\p{Lu}\p{Ll}+$`)

// markup says whether a literal is HTML, a regular expression or an attribute, whose words are those of
// a language of its own.
func markup(s string) bool {
	return strings.HasPrefix(s, "<") || strings.HasPrefix(s, "(?") || strings.Contains(s, `="`)
}

// Hit is a literal that looks French.
type Hit struct {
	File string // path relative to the root
	Line int
	Text string
}

var nbsp = strings.NewReplacer("\u00a0", " ", "\u202f", " ")

// French says whether a literal's text looks French: an accented letter of French (a path, a URL or an
// attribute name without one is not), French typography (a space before ":", ";", "?", "!", or « »), or a word of the lexicon.
func French(s string) bool {
	for _, r := range s {
		if strings.ContainsRune("àâçéèêëîïôùûüœÀÂÇÉÈÊÎÔÙÛŒ’«»", r) {
			return true
		}
	}
	if eventName.MatchString(s) {
		return frenchEvent(s) // the name of an event or of a key: not a text, unless a part of it is French
	}
	if !strings.Contains(s, " ") && (strings.Contains(s, "/") || strings.HasPrefix(s, "data-") ||
		strings.HasPrefix(s, "hx-") || strings.HasPrefix(s, "aria-")) {
		return false // a path, a URL or the name of an attribute, not a text
	}
	spaced := nbsp.Replace(s)
	for _, p := range []string{" :", " ;", " ?", " !"} {
		if strings.Contains(spaced, p) {
			return true
		}
	}
	if elision.MatchString(s) {
		return true
	}
	low := strings.ToLower(s)
	for _, p := range phrases {
		if strings.Contains(low, p) {
			return true
		}
	}
	nsoft := 0
	for _, w := range strings.FieldsFunc(low, func(r rune) bool { return !unicode.IsLetter(r) }) {
		if lexicon[w] {
			return true
		}
		if soft[w] {
			nsoft++
		}
	}
	if len(learned) > 0 && !markup(s) {
		if strings.Contains(spaced, " ") {
			for _, w := range wordsOf(low) {
				if learned[fold(w)] {
					return true
				}
			}
		} else if capitalised.MatchString(s) && learned[fold(s)] {
			return true // a label of one word: "Agenda", "Refuser", "Courrier"
		}
	}
	return nsoft >= 2 && strings.Contains(s, " ")
}

// fakeCore is a fake Zimbra for tests, not a product: no binary imports it (TestFakeCoreInNoBinary). It
// is skipped by its whole path, so that another directory of that name is still read.
const fakeCore = "internal/gateway/fakecore"

var (
	flagRecv = regexp.MustCompile(`(?i)(^|\.)(flag|flags|fs|set)(\(\))?$`)
	valRecv  = regexp.MustCompile(`(?i)(^|\.)(header|headers|h|query|q|form|values|v|params)(\(\))?$`)
	fileRecv = regexp.MustCompile(`(?i)^(os|fs|files?|\w*fs)$`)
	pathRecv = regexp.MustCompile(`^(filepath|path)$`)
)

// idCall says whether the first string argument of a call is an identifier, not a text: the name of a flag,
// of a form field, of a header, a route pattern, a key. The receiver counts: Add on a header is a name,
// Add on anything else may be a text.
func idCall(c *ast.CallExpr) bool {
	var recv, name string
	switch fn := c.Fun.(type) {
	case *ast.SelectorExpr:
		recv, name = types.ExprString(fn.X), fn.Sel.Name
	case *ast.Ident:
		name = fn.Name
	}
	switch name {
	case "String", "Int", "Bool", "Duration", "Int64", "Uint", "Float64", "Var", "StringVar", "IntVar", "BoolVar",
		"DurationVar", "Lookup":
		return flagRecv.MatchString(recv)
	case "FormValue", "PostFormValue", "PathValue", "Cookie", "HandleFunc", "Handle":
		return true
	case "Get", "Set", "Add", "Del", "Values":
		return valRecv.MatchString(recv)
	case "Getenv", "LookupEnv", "Setenv":
		return recv == "os"
	case "Alias":
		return recv == "cli" // cli.Alias(fs, "max-size", "taille-max"): the old name of a flag, kept hidden
	case "Join":
		return pathRecv.MatchString(recv)
	case "Open", "ReadFile":
		return fileRecv.MatchString(recv)
	}
	return false
}

// Scan reads every .go, .html and .js file under dirs (relative to root), tests, vendor, this package,
// gateway-vmtest (a test tool, not a product) and internal/gateway/fakecore aside, and returns the French
// literals.
func Scan(root string, dirs ...string) ([]Hit, error) {
	var hits []Hit
	for _, d := range dirs {
		err := filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			if e.IsDir() {
				if e.Name() == "vendor" || e.Name() == "testdata" || e.Name() == "garde" || e.Name() == "gateway-vmtest" ||
					filepath.ToSlash(rel) == fakeCore {
					return filepath.SkipDir
				}
				return nil
			}
			switch {
			case strings.HasSuffix(p, "_test.go"), strings.HasSuffix(p, ".min.js"):
				return nil
			case strings.HasSuffix(p, ".go"):
				src, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				h, err := ScanSource(rel, src)
				hits = append(hits, h...)
				return err
			case strings.HasSuffix(p, ".html"), strings.HasSuffix(p, ".js"):
				src, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				if strings.HasSuffix(p, ".html") {
					hits = append(hits, ScanTemplate(rel, src)...)
				} else {
					hits = append(hits, ScanJS(rel, src)...)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].File != hits[j].File {
			return hits[i].File < hits[j].File
		}
		return hits[i].Line < hits[j].Line
	})
	return hits, nil
}

func callName(c *ast.CallExpr) string {
	switch fn := c.Fun.(type) {
	case *ast.SelectorExpr:
		return fn.Sel.Name
	case *ast.Ident:
		return fn.Name
	}
	return ""
}

// idArg says whether the argument at position i of a call that idCall accepts is a name: the first;
// the second of a …Var too (flag.StringVar(&v, "name", …)); the second and third of cli.Alias
// (cli.Alias(fs, "name", "old-name")).
func idArg(name string, i int) bool {
	switch {
	case name == "Alias":
		return i == 1 || i == 2
	case strings.HasSuffix(name, "Var"):
		return i == 0 || i == 1
	}
	return i == 0
}

// ScanSource is Scan for one file's text.
func ScanSource(name string, src []byte) ([]Hit, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	exempt := map[*ast.BasicLit]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ImportSpec:
			exempt[n.Path] = true
		case *ast.Field:
			if n.Tag != nil {
				exempt[n.Tag] = true
			}
		case *ast.CallExpr:
			if idCall(n) {
				for i, a := range n.Args {
					if l, ok := a.(*ast.BasicLit); ok && idArg(callName(n), i) {
						exempt[l] = true
					}
				}
			}
		}
		return true
	})
	var hits []Hit
	ast.Inspect(f, func(n ast.Node) bool {
		l, ok := n.(*ast.BasicLit)
		if !ok || l.Kind != token.STRING || exempt[l] {
			return true
		}
		s, err := strconv.Unquote(l.Value)
		if err == nil && French(s) {
			hits = append(hits, Hit{File: name, Line: fset.Position(l.Pos()).Line, Text: s})
		}
		return true
	})
	return hits, nil
}

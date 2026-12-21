// SPDX-License-Identifier: AGPL-3.0-or-later

package garde

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each of these was French in the sources and passed the first rule of the plan: the guard must see it.
func TestSeesWhatTheFirstRuleMissed(t *testing.T) {
	for _, s := range []string{
		"comptes ouverts : ", "domaines ouverts : ", "porte : ", "jeton CSRF absent ou invalide",
		"office : secret trop court : %d octets, %d attendus au moins", "%s introuvable : donner -programme",
		"systemd : un seul socket attendu, LISTEN_FDS=%q", "Chaque jour", "Tous les %d jours", "Jeu de gestes inconnu.",
		"route=oui", "échec", "a écrit", "Enregistré",
		"Nouveau message", "Annuler", "Retirer ", "Droits effectifs", "Classes et plafond", "rien ne suit",
		"serveur de messagerie injoignable", "Vingt adresses au plus.", "%d dossier(s), %d exclu(s)",
		"cible manquante", "Adresse illisible.", "Files d'attente", "Messages non lus", "Vider ce dossier",
		"Nouveau mail de\u00a0: ", "accueil inattendu %s", "%s porte un bloc", "qui administre", "non joignable d'ici",
		"Classes de service", "certificat porte.", "classe ", "Exclure ce qui suit", "image distante non servie",
		", en lecture seule.", "avis d'un partage", "(de ma part)", "message vide", "… de l'agenda", "Liste ", "toujours vrai",
		"%w: fuseau %q", "Service de remplacement", "Note de service.docx", "-demo et -zimbra s'excluent", ", ou n'y a plus domainAdminRights.",
	} {
		if !French(s) {
			t.Errorf("not seen: %q", s)
		}
	}
}

// French without an accent, of words the lexicon does not hold but the catalogue translates, is seen
// once the catalogue is learned; a word that an English key holds, a single word and markup are not.
func TestSeesFrenchWithoutAccentFromTheCatalogue(t *testing.T) {
	Learn(map[string]string{
		"Meeting room": "Salle de réunion", "Room": "Salle", "Reminder": "Rappel", "Folder": "Dossier",
		"Mail forwarded": "Courrier transféré",
	})
	t.Cleanup(func() { Learn(nil) })
	for _, s := range []string{"Salle de reunion", "Rappel envoye", "Courrier transfere", "pas de Dossier ici", "Salle", "Rappel"} {
		if !French(s) {
			t.Errorf("not seen: %q", s)
		}
	}
	for _, s := range []string{"Folder not found", "rappel", `<p class="rappel">`, "(?i)^rappel salle", "Mail forwarded"} {
		if French(s) {
			t.Errorf("seen as French: %q", s)
		}
	}
}

func TestLeavesEnglishAlone(t *testing.T) {
	for _, s := range []string{
		"Wrong password", "accounts open: %d", "no such domain %q", "%s not found: give -program", "Every day",
		"listening on %s", "route=yes", "data-sans-valeur", "/reglages/comptes/releve?id=", "hx-sur-le-jour", "Content-Type", "text/html; charset=utf-8", "", "a", "on", "or", "Failed to open the file",
		"mcp.porte", "gateway.start", "mcp.door", "certificat.pem", "journal.jsonl", "text.html",
		"Cancel", "Rename", "Name, address or alias", "Files", "Loading…", "New message", "Unread messages", "Delete the folder", "Classes of service", "Service not available", "en", "de-DE", "can't open it", "the 'd' key",
	} {
		if French(s) {
			t.Errorf("seen as French: %q", s)
		}
	}
}

func TestPositionRules(t *testing.T) {
	src := `package p
import "flag"
var a = flag.String("sante", "", "Écoute ici")
var b = r.FormValue("compte")
var c = "Le compte est ouvert"
var d = x.Add("Le compte est ouvert")
var e = r.Header.Get("Le-Compte")
var f = platform.Set("Le compte est ouvert")
var g = r.URL.Query().Get("Le-Compte")
var h = cli.Alias(fs, "max-size", "taille-max")
var i = fs.Alias(x, "taille-max", "taille")
type T struct{ X int ` + "`json:\"jeton\"`" + ` }
func f() { mux.HandleFunc("POST /d/{id}/jours", nil); println("Erreur") }
`
	hits, err := ScanSource("x.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hits {
		got = append(got, h.Text)
	}
	want := []string{"Écoute ici", "Le compte est ouvert", "Le compte est ouvert", "Le compte est ouvert", "taille-max", "taille", "Erreur"}
	if len(got) != len(want) {
		t.Fatalf("%q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// The name of an event or of a key: two parts or more of lower-case letters, digits and "_", joined by ".".
func TestEventNameShape(t *testing.T) {
	for _, s := range []string{"mcp.porte", "gateway.start", "mcp.door", "a_b.c2"} {
		if !eventName.MatchString(s) || French(s) {
			t.Errorf("not taken for a name: %q", s)
		}
	}
	// A name with a French word is still a name, and is still French: it waits to be renamed.
	for _, s := range []string{"compte.modifier", "certificat.acme.essai", "droit.accorder", "role.donner", "journal.reprise",
		"file.relancer_tout", "domaine.effacement_distance", "compte.appareils.consultation", "console.demarrage"} {
		if !eventName.MatchString(s) || !French(s) {
			t.Errorf("a French event name not seen: %q", s)
		}
	}
	for _, s := range []string{"Service.docx", "Le compte", "le.compte est", "toujours.", ".porte", "porte", "mcp..porte", "mcp.porte\n"} {
		if eventName.MatchString(s) {
			t.Errorf("taken for a name: %q", s)
		}
	}
	for _, s := range []string{"mcp.échec", "Le compte", "toujours.", "porte"} {
		if !French(s) {
			t.Errorf("not seen: %q", s)
		}
	}
}

// internal/gateway/fakecore is skipped by its whole path: another directory of that name is read.
func TestScanSkipsFakeCoreByItsPath(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{fakeCore, "internal/other/fakecore"} {
		dir := filepath.Join(root, filepath.FromSlash(d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		src := []byte("package fakecore\n\nvar s = \"Le compte est ouvert\"\n")
		if err := os.WriteFile(filepath.Join(dir, "x.go"), src, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := Scan(root, "internal")
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].File != filepath.Join("internal", "other", "fakecore", "x.go") {
		t.Fatalf("%+v", hits)
	}
}

// TestFakeCoreInNoBinary: the guard skips internal/gateway/fakecore because no command links it, the
// gateway's included; its tests may.
func TestFakeCoreInNoBinary(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(gobin, "list", "-deps", "./cmd/...")
	cmd.Dir = "../../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	pkgs := strings.Fields(string(out))
	if !slices.Contains(pkgs, "github.com/fluid-ng/modules/front/cmd/fluid-ng-gateway") {
		t.Fatalf("go list does not name cmd/fluid-ng-gateway (%d packages)", len(pkgs))
	}
	for _, p := range pkgs {
		if strings.HasSuffix(p, "/"+fakeCore) {
			t.Fatalf("%s is linked into a command", p)
		}
	}
}

func texts(hs []Hit) []string {
	var out []string
	for _, h := range hs {
		out = append(out, h.Text)
	}
	return out
}

func sameTexts(t *testing.T, got []Hit, want ...string) {
	t.Helper()
	g := texts(got)
	if len(g) != len(want) {
		t.Fatalf("%q, want %q", g, want)
	}
	for i := range want {
		if g[i] != want[i] {
			t.Errorf("%q, want %q", g, want)
			return
		}
	}
}

func TestTemplateReader(t *testing.T) {
	src := `<p title="Fermer le message">Texte {{.X}}</p>
<input placeholder="Search" class="le-compte" hx-get="/le/jour" data-texte="Chaque jour" data-action="le-jour">
<script>var a = "Le compte";</script>
{{template "ligne" .}}{{define "les-jours"}}{{.Y}}{{end}}{{"échec"}}{{/* "Le compte" */}}
<p>Aucun message</p><input type="submit" value="Envoyer">{{t "Open"}}<button name="op" value="couper">{{.Z}}</button><option value="le-jour">{{.Z}}</option><input type="hidden" value="oui"><input type=checkbox value="oui">
<script src="x.js"></script>Texte collé<p>Fluid-NG</p>
`
	hits := ScanTemplate("x.html", []byte(src))
	sameTexts(t, hits, "échec", "title=Fermer le message", "Texte _", "placeholder=Search", "data-texte=Chaque jour",
		"Aucun message", "value=Envoyer", "Texte collé")
	if hits[len(hits)-2].Line != 5 || hits[len(hits)-1].Line != 6 {
		t.Errorf("lines %d, %d, want 5, 6", hits[len(hits)-2].Line, hits[len(hits)-1].Line)
	}
}

func TestTemplateReaderSeesAWordAlone(t *testing.T) {
	for _, src := range []string{`<a>Annuler</a>`, `<input placeholder="Nom, adresse ou alias">`, `<input type="text" value="une classe qui n'est pas la vôtre" readonly>`, `<b aria-label="Tout cocher">x</b>`,
		`{{template "row" (printf "%s" "Le compte est ouvert")}}`} {
		if len(ScanTemplate("x.html", []byte(src))) == 0 {
			t.Errorf("not seen: %s", src)
		}
	}
}

func TestTemplateReaderLeavesTranslatedAlone(t *testing.T) {
	src := `<p title="{{t "Close"}}">{{t "Open"}} {{.X}}</p><button data-texte="{{t "x"}}">{{n .N "a" "b"}}</button>
<span>© 2026 — {{.Y}} · 12</span><td>{{template "row" .}}</td>`
	sameTexts(t, ScanTemplate("x.html", []byte(src)))
}

func TestJSReader(t *testing.T) {
	src := `// Le compte est ouvert
var a = document.getElementById("le-compte");
var b = {"jeton": 1, ok: "Le compte est ouvert"};
var c = x.replace(/["'] le/g, "");
/* Le jour
   est long */
el.textContent = 'Chaque jour';
var d = ` + "`Tous les jours`" + `;
var e = q('.liste-des-jours', "a");
`
	hits := ScanJS("x.js", []byte(src))
	sameTexts(t, hits, "Le compte est ouvert", "Chaque jour", "Tous les jours")
	sameTexts(t, ScanJS("x.js", []byte(`a = "Nouveau mail de\u00a0: "; b = "caf\u00e9"; c = "ok\x41"; d = el.append("Annuler"); e = m.set("Le compte est ouvert"); f = params.get("le-jour");`)),
		"Nouveau mail de\u00a0: ", "caf\u00e9", "Annuler", "Le compte est ouvert")
	if hits[0].Line != 3 || hits[1].Line != 7 {
		t.Errorf("lines %d, %d", hits[0].Line, hits[1].Line)
	}
}

package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func uploadTest(t *testing.T, h http.Handler, target, content string) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(content))
	r.Header.Set("Content-Type", "text/plain")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("X-Front", "1")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	res := w.Result()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestModuleFiles(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := get(t, h, "/ng/fichiers", nil); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/ng/fichiers/d/16" {
		t.Fatalf("accueil : %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, body := get(t, h, "/ng/fichiers/d/16", nil)
	for _, expected := range []string{"Budget 2027.xlsx", "Note de service.docx", "Contrats", "Corbeille", `data-depot-fichiers="/ng/fichiers/d/16/deposer"`, "Déposer des fichiers", "fichiers.js"} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent", expected)
		}
	}
	if strings.Contains(body, "Contrat de prestation.pdf") {
		t.Error("un fichier d'un autre dossier n'a rien à faire ici")
	}
	_, body = get(t, h, "/ng/fichiers/d/16?tri=taille", nil)
	if strings.Index(body, "Budget 2027.xlsx") > strings.Index(body, "Plan d’accès.png") {
		t.Error("le tri par taille n'est pas appliqué")
	}
	if res, _ := get(t, h, "/ng/fichiers/d/999", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("dossier inconnu : %d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/", nil); strings.Contains(body, "Contrats") {
		t.Error("les dossiers de fichiers n'apparaissent pas dans le courrier")
	}
}

func TestCardAndVersions(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/fichiers/d/16/f/f1", map[string]string{"HX-Request": "true", "HX-Target": "lecture"})
	for _, expected := range []string{"version 3", "Version 1", "Restaurer", "contenu?telecharger=1&ver=1", "Nouvelle version"} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q absent de la fiche", expected)
		}
	}
	if strings.Contains(body, "<!doctype") {
		t.Error("htmx n'attend que la fiche")
	}
	res, body := get(t, h, "/ng/fichiers/d/16/f/f1/contenu?ver=1", nil)
	if body != "Première rédaction.\n" || res.Header.Get("Content-Type") != "application/octet-stream" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("version 1 : %q %v", body, res.Header)
	}
	if res, _ = get(t, h, "/ng/fichiers/d/16/f/f4/contenu", nil); res.Header.Get("Content-Type") != "image/png" {
		t.Errorf("image : %s", res.Header.Get("Content-Type"))
	}
	if _, body = get(t, h, "/ng/fichiers/d/16/f/f3", nil); !strings.Contains(body, `href="/ng/fichiers/d/16/f/f3/editer"`) {
		t.Error("un document Office s'ouvre dans l'éditeur quand le serveur l'annonce")
	}
	if _, body = get(t, h, "/ng/fichiers/d/16/f/f4", nil); strings.Contains(body, "/editer") {
		t.Error("une image ne s'édite pas")
	}
}

func TestUploadFile(t *testing.T) {
	_, h := serverAccount(t)
	res, body := uploadTest(t, h, "/ng/fichiers/d/16/deposer?nom="+url.QueryEscape("Nouveau.txt"), "bonjour")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	var r uploadResponse
	if err := json.Unmarshal([]byte(body), &r); err != nil || r.ID == "" {
		t.Fatalf("%v %s", err, body)
	}
	if _, read := get(t, h, "/ng/fichiers/d/16/f/"+r.ID+"/contenu", nil); read != "bonjour" {
		t.Errorf("contenu : %q", read)
	}

	res, body = uploadTest(t, h, "/ng/fichiers/d/16/deposer?nom="+url.QueryEscape("nouveau.txt"), "suite")
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("même nom : %d %s", res.StatusCode, body)
	}
	var conflict uploadResponse
	if err := json.Unmarshal([]byte(body), &conflict); err != nil || conflict.ID != r.ID || conflict.Upload == "" || conflict.Version != 1 {
		t.Fatalf("%v %s", err, body)
	}
	target := conflict.Address + "/version?ver=1&depot=" + url.QueryEscape(conflict.Upload)
	if res, body = uploadTest(t, h, target, ""); res.StatusCode != http.StatusOK {
		t.Fatalf("version : %d %s", res.StatusCode, body)
	}
	if _, read := get(t, h, "/ng/fichiers/d/16/f/"+r.ID+"/contenu", nil); read != "suite" {
		t.Errorf("le dépôt gardé doit devenir la version : %q", read)
	}
	if res, _ = uploadTest(t, h, "/ng/fichiers/d/16/f/"+r.ID+"/version?ver=1", "tard"); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("version périmée : %d", res.StatusCode)
	}
	if res, _ = uploadTest(t, h, "/ng/fichiers/d/16/deposer?nom=gros.bin", strings.Repeat("x", 11<<20)); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("trop gros : %d", res.StatusCode)
	}

	r2 := httptest.NewRequest(http.MethodPost, "/ng/fichiers/d/16/deposer?nom=a.txt", strings.NewReader("x"))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r2)
	if w.Code != http.StatusForbidden {
		t.Errorf("sans jeton CSRF : %d", w.Code)
	}
}

func TestGesturesOnFile(t *testing.T) {
	_, h := serverAccount(t)
	post := func(target string, v url.Values) (*http.Response, string) {
		t.Helper()
		return sendForm(t, h, target, v)
	}
	if res, _ := post("/ng/fichiers/d/16/f/f3/renommer", url.Values{"nom": {"Budget 2027.xlsx"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("nom pris : %d", res.StatusCode)
	}
	if res, _ := post("/ng/fichiers/d/16/f/f3/renommer", url.Values{"nom": {"a/b"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("nom invalide : %d", res.StatusCode)
	}
	post("/ng/fichiers/d/16/f/f3/renommer", url.Values{"nom": {"Note.docx"}})
	if _, body := get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, "Note.docx") {
		t.Error("renommer")
	}

	_, body := post("/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"lock"}})
	if !strings.Contains(body, "Réservé par") {
		t.Error("réserver")
	}
	if _, body = post("/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"unlock"}}); strings.Contains(body, "Réservé par") {
		t.Error("libérer")
	}

	res, body := post("/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"version"}, "ver": {"1"}})
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "version 4") {
		t.Errorf("restaurer une version : %d", res.StatusCode)
	}
	if _, read := get(t, h, "/ng/fichiers/d/16/f/f1/contenu", nil); read != "Première rédaction.\n" {
		t.Errorf("%q", read)
	}
	if _, read := get(t, h, "/ng/fichiers/d/16/f/f1/contenu?ver=3", nil); read != "Version validée par l’équipe.\n" {
		t.Errorf("restaurer ne doit rien effacer : %q", read)
	}

	res, body = post("/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"move"}, "cible": {"280"}})
	if !strings.Contains(res.Header.Get("HX-Trigger"), "annoncer") || res.Header.Get("HX-Push-Url") != "/ng/fichiers/d/16" || strings.Contains(body, "f/f1") {
		t.Errorf("déplacer : %v", res.Header)
	}
	if _, body = get(t, h, "/ng/fichiers/d/280", nil); !strings.Contains(body, "Compte rendu de réunion.txt") {
		t.Error("le fichier doit être dans le dossier cible")
	}

	post("/ng/fichiers/d/280/f/f1/action", url.Values{"op": {"trash"}})
	_, body = get(t, h, "/ng/fichiers/d/3/f/f1", nil)
	if !strings.Contains(body, "Restaurer") || !strings.Contains(body, "Supprimer définitivement") || strings.Contains(body, "Nouvelle version") {
		t.Error("à la corbeille, seuls restaurer et supprimer restent")
	}
	post("/ng/fichiers/d/3/f/f1/action", url.Values{"op": {"restore"}})
	if _, body = get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, "Compte rendu de réunion.txt") {
		t.Error("restaurer")
	}
	post("/ng/fichiers/d/16/f/f4/action", url.Values{"op": {"delete"}})
	if res, _ = get(t, h, "/ng/fichiers/d/16/f/f4", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("détruit : %d", res.StatusCode)
	}
	if res, _ = post("/ng/fichiers/d/16/f/f2/action", url.Values{"op": {"inconnue"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("action inconnue : %d", res.StatusCode)
	}
}

func TestFoldersAndDocumentsCreated(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := sendForm(t, h, "/ng/fichiers/d/16/dossier", url.Values{"nom": {"Factures"}}); res.StatusCode >= 400 {
		t.Fatalf("dossier : %d", res.StatusCode)
	}
	if _, body := get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, "Factures") {
		t.Error("le dossier doit paraître dans la colonne")
	}
	if res, _ := sendForm(t, h, "/ng/fichiers/d/16/dossier", url.Values{"nom": {"Factures"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("dossier en double : %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/fichiers/d/16/creer?genre=spreadsheet", url.Values{"nom": {"Comptes"}}); res.StatusCode >= 400 {
		t.Fatalf("document : %d", res.StatusCode)
	}
	if _, body := get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, "Comptes.xlsx") {
		t.Error("le serveur ajoute l'extension du genre")
	}
	if res, _ := sendForm(t, h, "/ng/fichiers/d/16/creer?genre=video", url.Values{"nom": {"x"}}); res.StatusCode != http.StatusBadRequest {
		t.Errorf("genre inconnu : %d", res.StatusCode)
	}
}

func TestSaveAttachment(t *testing.T) {
	_, h := serverAccount(t)
	res, _ := sendForm(t, h, "/ng/d/2/m/1/msg/101/pj/2/fichiers", url.Values{"nom": {"Facture.pdf"}})
	if res.StatusCode != http.StatusNoContent || !strings.Contains(res.Header.Get("HX-Trigger"), "annoncer") {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	if _, body := get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, "Facture.pdf") {
		t.Error("la pièce doit être dans Fichiers")
	}
	if res, _ = sendForm(t, h, "/ng/d/2/m/1/msg/101/pj/2/fichiers", url.Values{"nom": {"Facture.pdf"}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("deuxième fois : %d", res.StatusCode)
	}
}

func TestPaletteMoveFile(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=dossiers-fichiers&dossier=16&adresse="+url.QueryEscape("/ng/fichiers/d/16/f/f1/action"), nil)
	if !strings.Contains(body, "Contrats") || strings.Contains(body, ">Fichiers<") {
		t.Error("le choix propose les autres dossiers")
	}
	if res, _ := get(t, h, "/ng/palette?mode=dossiers-fichiers&adresse="+url.QueryEscape("/ailleurs"), nil); res.StatusCode != http.StatusBadRequest {
		t.Errorf("adresse étrangère : %d", res.StatusCode)
	}
}

func TestDeleteEndsOnTheFolder(t *testing.T) {
	_, h := serverAccount(t)
	sendForm(t, h, "/ng/fichiers/d/16/f/f1/action", url.Values{"op": {"trash"}})
	res, _ := sendForm(t, h, "/ng/fichiers/d/3/f/f1/action", url.Values{"op": {"delete"}})
	if res.StatusCode >= 400 {
		t.Fatalf("code %d", res.StatusCode)
	}
	target := res.Header.Get("HX-Redirect") + res.Header.Get("Location")
	if !strings.HasPrefix(target, "/ng/fichiers/d/3?") {
		t.Fatalf("the dialog must be sent somewhere that exists: %q", target)
	}
	if _, body := get(t, h, target, nil); !strings.Contains(body, "Fichier supprimé.") {
		t.Error("the deletion must be confirmed")
	}
}

func TestFileThatLeftTheFolder(t *testing.T) {
	_, h := serverAccount(t)
	sendForm(t, h, "/ng/fichiers/d/16/f/f3/action", url.Values{"op": {"trash"}})
	res, _ := get(t, h, "/ng/fichiers/d/16/f/f3", nil)
	if target := res.Header.Get("Location") + res.Header.Get("HX-Redirect"); target != "/ng/fichiers/d/3/f/f3" {
		t.Errorf("code %d, %q", res.StatusCode, target)
	}
}

func TestMovingAnotherFileKeepsTheOpenOne(t *testing.T) {
	_, h := serverAccount(t)
	r := httptest.NewRequest(http.MethodPost, "/ng/fichiers/d/16/f/f2/action", strings.NewReader(url.Values{"op": {"move"}, "cible": {"280"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", tokenTest)
	r.Header.Set("HX-Current-URL", "http://127.0.0.1/ng/fichiers/d/16/f/f1?tri=date")
	r.AddCookie(&http.Cookie{Name: cookieCSRF, Value: tokenTest})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<h2>Compte rendu de réunion.txt</h2>") || w.Header().Get("HX-Push-Url") != "" {
		t.Errorf("code %d, push %q", w.Code, w.Header().Get("HX-Push-Url"))
	}
}

func TestSortingKeepsTheOpenFile(t *testing.T) {
	_, h := serverAccount(t)
	if _, body := get(t, h, "/ng/fichiers/d/16/f/f1", nil); !strings.Contains(body, `href="/ng/fichiers/d/16/f/f1?tri=date"`) {
		t.Error("the sort links must keep the file open")
	}
}

func TestNewDocumentNameKeepsOneExtension(t *testing.T) {
	_, h := serverAccount(t)
	sendForm(t, h, "/ng/fichiers/d/16/creer?genre=spreadsheet", url.Values{"nom": {"Essai.XLSX"}})
	if _, body := get(t, h, "/ng/fichiers/d/16", nil); !strings.Contains(body, "Essai.xlsx") || strings.Contains(body, ".xlsx.xlsx") || strings.Contains(body, "XLSX.xlsx") {
		t.Error("the extension must not be doubled")
	}
}

func TestPaletteFromFiles(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?module=fichiers&dossier=280&q=budget", nil)
	if !strings.Contains(body, "Budget") || !strings.Contains(body, "/ng/fichiers/d/16/f/f2") {
		t.Error("the search must find files")
	}
	_, body = get(t, h, "/ng/palette?module=fichiers&dossier=280", nil)
	if !strings.Contains(body, `data-action="fichiers-dossier"`) || !strings.Contains(body, `data-id="280"`) {
		t.Errorf("creating a folder from Files must stay in Files: %s", body)
	}
	if strings.Contains(body, "Tout marquer comme lu") {
		t.Error("marking as read means nothing for files")
	}
}

func TestRestoredFolderGoesBackUnderFiles(t *testing.T) {
	s, h := serverAccount(t)
	if res, _ := sendForm(t, h, "/ng/dossiers/281/action", url.Values{"op": {"trash"}}); res.StatusCode >= 400 {
		t.Fatalf("trash: %d", res.StatusCode)
	}
	if res, _ := sendForm(t, h, "/ng/dossiers/281/action", url.Values{"op": {"restaurer"}}); res.StatusCode >= 400 {
		t.Fatalf("restore: %d", res.StatusCode)
	}
	l, err := s.FoldersFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range l {
		if f.ID == "281" && (f.Depth != 1 || f.Trash) {
			t.Errorf("%+v", f)
		}
	}
}

func TestEditorPage(t *testing.T) {
	_, h := serverAccount(t)
	res, body := get(t, h, "/ng/fichiers/d/16/f/f3/editer", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	csp := res.Header.Get("Content-Security-Policy")
	for _, expected := range []string{"script-src 'self' https://documents.invalid;", "frame-src https://documents.invalid;", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, expected) {
			t.Errorf("CSP without %q: %s", expected, csp)
		}
	}
	if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Error("the editor must not need inline scripts")
	}
	for _, expected := range []string{`data-script="https://documents.invalid/web-apps/apps/api/documents/api.js"`, `/static/editor.js`, `data-config=`, `id="onlyoffice"`, "<title>Note de service.docx</title>"} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q missing from the page", expected)
		}
	}
	if strings.Contains(body, `"token":"<demo>"`) {
		t.Error("the configuration must be escaped in its attribute")
	}
	if res, _ = get(t, h, "/ng/fichiers/d/16/f/f4/editer", nil); res.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("an image: code %d", res.StatusCode)
	}
	if res, _ = get(t, h, "/ng/fichiers/d/16/f/inconnu/editer", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown file: code %d", res.StatusCode)
	}
}

func TestSendFileByMail(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/nouveau?fichier=f3", map[string]string{"HX-Request": "true"})
	for _, expected := range []string{`name="document" value="f3"`, "Note de service.docx", "Joindre depuis Fichiers"} {
		if !strings.Contains(body, expected) {
			t.Errorf("%q missing", expected)
		}
	}
	if res, _ := get(t, h, "/ng/nouveau?fichier=inconnu", map[string]string{"HX-Request": "true"}); res.StatusCode != http.StatusNotFound {
		t.Errorf("unknown file: %d", res.StatusCode)
	}
	if _, body = get(t, h, "/ng/fichiers/d/16/f/f3", nil); !strings.Contains(body, "/ng/nouveau?fichier=f3") {
		t.Error("the file must offer to send it")
	}
}

func TestPaletteAttachFiles(t *testing.T) {
	_, h := serverAccount(t)
	_, body := get(t, h, "/ng/palette?mode=joindre-fichiers", nil)
	if !strings.Contains(body, `data-action="joindre-fichier"`) || !strings.Contains(body, `data-id="f3"`) {
		t.Errorf("recent files must be offered: %s", body)
	}
	_, body = get(t, h, "/ng/palette?mode=joindre-fichiers&q=budget", nil)
	if !strings.Contains(body, `data-id="f2"`) || strings.Contains(body, `data-id="f3"`) {
		t.Error("the search must narrow the choice")
	}
}

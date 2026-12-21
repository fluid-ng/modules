// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
)

var testOfficeSecret = []byte("0123456789abcdef0123456789abcdef")

// signLikeDocumentServer writes a token the way Document Server does, on its own side of the fence.
func signLikeDocumentServer(t *testing.T, secret []byte, claims any) string {
	t.Helper()
	enc := base64.RawURLEncoding
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signed := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc.EncodeToString(body)
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(signed))
	return signed + "." + enc.EncodeToString(m.Sum(nil))
}

type officeHarness struct {
	t               *testing.T
	h               http.Handler
	store           *demo.Store
	content, report string // paths on the front
	address         string // the file's address, as Document Server is given it and signs it
	key             string
	server          *httptest.Server
	front           *Server
	journal         *bytes.Buffer // the front's log
	seen            *heard        // what Document Server was asked, under which names
}

// heard keeps, for each request Document Server got, its Host and the name TLS gave (SNI).
type heard struct {
	mu       sync.Mutex
	names    []string
	commands []string // the bodies Document Server's command service got
}

func (h *heard) add(r *http.Request) {
	name := r.Host
	if r.TLS != nil {
		name += " " + r.TLS.ServerName
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.names = append(h.names, name)
}

func (h *heard) all() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.names)
}

// editorSetup says how the editor's Document Server is reached.
type editorSetup struct {
	secure bool                                  // over TLS, under the test authority
	roots  func(*httptest.Server) *x509.CertPool // the authorities the front trusts; nil: the system's
	name   string                                // -office's name, reached by dialing the server's address
	wrap   func(*demo.Store) mail.Store          // a store around the demo's
}

// openInEditor plays the browser: it opens the editor and reads the signed configuration. wrap,
// if given, puts a store around the demo's.
func openInEditor(t *testing.T, wrap ...func(*demo.Store) mail.Store) *officeHarness {
	t.Helper()
	var e editorSetup
	if len(wrap) > 0 {
		e.wrap = wrap[0]
	}
	return openWith(t, e)
}

// openWith is openInEditor with Document Server reached as e says.
func openWith(t *testing.T, e editorSetup) *officeHarness {
	t.Helper()
	seen := &heard{}
	documentServer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.add(r)
		switch r.URL.Path {
		case "/coauthoring/CommandService.ashx":
			b, _ := io.ReadAll(r.Body)
			seen.mu.Lock()
			seen.commands = append(seen.commands, string(b))
			seen.mu.Unlock()
			_, _ = io.WriteString(w, `{"error":0}`)
		case "/cache/files/grand":
			// More than a copy may weigh.
			w.Header().Set("Content-Type", "application/octet-stream")
			chunk := bytes.Repeat([]byte("x"), 1<<10)
			for range 64 {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		case "/cache/files/output.docx":
			_, _ = io.WriteString(w, "edited in the document server")
		case "/cache/files/redirect":
			http.Redirect(w, r, "https://elsewhere.test/secret", http.StatusFound)
		case "/cache/files/coupe":
			// The connection breaks before any answer.
			if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
				c.Close()
			}
		default:
			// /cache/files/save-…: a document whose content names the save.
			if name, ok := strings.CutPrefix(r.URL.Path, "/cache/files/save-"); ok {
				_, _ = io.WriteString(w, name)
				return
			}
			http.NotFound(w, r)
		}
	})
	ds := httptest.NewUnstartedServer(documentServer)
	if e.secure {
		ds.StartTLS()
	} else {
		ds.Start()
	}
	t.Cleanup(ds.Close)
	public, dial := ds.URL, ""
	if e.name != "" {
		public, dial = "https://"+e.name, ds.Listener.Addr().String()
	}
	o, err := office.New(office.Config{PublicURL: public, FrontURL: "http://front.test/ng", Secret: testOfficeSecret, SealKey: []byte("fedcba9876543210fedcba9876543210")})
	if err != nil {
		t.Fatal(err)
	}
	store := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	var st mail.Store = store
	if e.wrap != nil {
		st = e.wrap(store)
	}
	journal := &bytes.Buffer{}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(journal, nil)))
	if err != nil {
		t.Fatal(err)
	}
	var pool *x509.CertPool
	if e.roots != nil {
		pool = e.roots(ds)
	}
	s.UseOffice(o, pool, dial)
	h := s.Handler()
	res, body := get(t, h, "/ng/fichiers/d/16/f/f3/editer", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src "+public) {
		t.Errorf("CSP: %s", csp)
	}
	harness := &officeHarness{t: t, h: h, front: s, store: store, server: ds, journal: journal, seen: seen}
	harness.read(body)
	return harness
}

// read takes the key and the addresses from an editor's page.
func (o *officeHarness) read(body string) {
	t := o.t
	t.Helper()
	m := regexp.MustCompile(`data-config="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no configuration in %s", body)
	}
	var c struct {
		Document struct {
			Key, URL string
		}
		EditorConfig struct {
			CallbackURL string `json:"callbackUrl"`
			Mode        string
		}
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &c); err != nil {
		t.Fatal(err)
	}
	if c.EditorConfig.Mode != "edit" {
		t.Errorf("mode %q", c.EditorConfig.Mode)
	}
	o.key, o.address = c.Document.Key, c.Document.URL
	o.content, o.report = strings.TrimPrefix(c.Document.URL, "http://front.test"), strings.TrimPrefix(c.EditorConfig.CallbackURL, "http://front.test")
}

// tab opens the same file in another tab, on the same front.
func (o *officeHarness) tab() *officeHarness {
	o.t.Helper()
	res, body := get(o.t, o.h, "/ng/fichiers/d/16/f/f3/editer", nil)
	if res.StatusCode != http.StatusOK {
		o.t.Fatalf("code %d", res.StatusCode)
	}
	other := &officeHarness{t: o.t, h: o.h, front: o.front, store: o.store, server: o.server}
	other.read(body)
	return other
}

func (o *officeHarness) fetch(authorization string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, o.content, nil)
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	return w
}

func (o *officeHarness) call(status int, address string) *httptest.ResponseRecorder {
	return o.callWith(testOfficeSecret, o.key, status, address)
}

func (o *officeHarness) callWith(secret []byte, key string, status int, address string) *httptest.ResponseRecorder {
	o.t.Helper()
	token := signLikeDocumentServer(o.t, secret, map[string]any{"payload": map[string]any{"key": key, "status": status, "url": address}})
	r := httptest.NewRequest(http.MethodPost, o.report, strings.NewReader(`{"key":"`+key+`","status":`+string(rune(48+status))+`}`))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	o.h.ServeHTTP(w, r)
	return w
}

func (o *officeHarness) version() int {
	o.t.Helper()
	f, err := o.store.File(o.t.Context(), "f3")
	if err != nil {
		o.t.Fatal(err)
	}
	return f.Version
}

func TestDocumentServerFetchesTheFile(t *testing.T) {
	o := openInEditor(t)
	if w := o.fetch(""); w.Code != http.StatusForbidden {
		t.Errorf("no token: %d", w.Code)
	}
	bad := signLikeDocumentServer(t, []byte("not the shared secret, but long!"), map[string]any{})
	if w := o.fetch("Bearer " + bad); w.Code != http.StatusForbidden {
		t.Errorf("wrong secret: %d", w.Code)
	}
	good := signLikeDocumentServer(t, testOfficeSecret, map[string]any{"payload": map[string]string{"url": o.address}})
	w := o.fetch("Bearer " + good)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "note ") {
		t.Errorf("%d %.40q", w.Code, w.Body.String())
	}
	// A token Document Server signed for another address, even one for the same file opened
	// again, opens nothing here.
	another := openInEditor(t)
	if w := o.fetch("Bearer " + signLikeDocumentServer(t, testOfficeSecret, map[string]any{"payload": map[string]string{"url": another.address}})); w.Code != http.StatusForbidden {
		t.Errorf("token of another file: %d", w.Code)
	}
	o.content = "/ng/office/content/forged"
	if w := o.fetch("Bearer " + good); w.Code != http.StatusForbidden {
		t.Errorf("forged address: %d", w.Code)
	}
}

func TestSavingToVersion(t *testing.T) {
	o := openInEditor(t)
	output := o.server.URL + "/cache/files/output.docx"
	if w := o.call(office.StatusEditing, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"error":0`) {
		t.Errorf("editing: %d %s", w.Code, w.Body.String())
	}
	if w := o.call(office.StatusClosed, ""); w.Code != http.StatusOK || o.version() != 1 {
		t.Errorf("closed without changes: %d, version %d", w.Code, o.version())
	}
	if w := o.callWith([]byte("not the shared secret, but long!"), o.key, office.StatusReady, output); w.Code != http.StatusForbidden || o.version() != 1 {
		t.Errorf("wrong secret: %d", w.Code)
	}
	if w := o.callWith(testOfficeSecret, "another-key", office.StatusReady, output); w.Code != http.StatusForbidden || o.version() != 1 {
		t.Errorf("another document: %d", w.Code)
	}
	if w := o.call(office.StatusReady, "https://elsewhere.test/output.docx"); w.Code != http.StatusInternalServerError || o.version() != 1 {
		t.Errorf("outside Document Server's cache: %d", w.Code)
	}
	if w := o.call(office.StatusReady, o.server.URL+"/cache/files/redirect"); w.Code != http.StatusInternalServerError || o.version() != 1 {
		t.Errorf("a redirect must not be followed: %d", w.Code)
	}
	if w := o.call(office.StatusReady, o.server.URL+"/cache/files/absent"); w.Code != http.StatusInternalServerError || o.version() != 1 {
		t.Errorf("missing result: %d", w.Code)
	}
	if w := o.call(office.StatusReady, output); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"error":0`) {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	if o.version() != 2 {
		t.Fatalf("version %d", o.version())
	}
	if _, body := get(t, o.h, "/ng/fichiers/d/16/f/f3/contenu", nil); body != "edited in the document server" {
		t.Errorf("%q", body)
	}
	if f, _ := o.store.File(t.Context(), "f3"); f.Name != "Note de service.docx" {
		t.Errorf("the name must not change: %q", f.Name)
	}
	if w := o.call(office.StatusForceSave, output); w.Code != http.StatusOK || o.version() != 3 {
		t.Errorf("force save: %d, version %d", w.Code, o.version())
	}
}

func TestOfficeRoutesWithoutTheModule(t *testing.T) {
	_, h := serverAccount(t)
	if res, _ := get(t, h, "/ng/office/content/x", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("content: %d", res.StatusCode)
	}
	body := &readCount{Reader: strings.NewReader(`{"key":"k","status":2}`)}
	r := httptest.NewRequest(http.MethodPost, "/ng/office/callback/x", body)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound || body.n != 0 {
		t.Errorf("callback: %d, %d bytes read", w.Code, body.n)
	}
	// « Save Copy as… » is the front's own to do with Document Server: without the module, it is not there.
	if w, _ := editorPost(t, h, "/ng/fichiers/d/16/f/f3/editer/copie", map[string]any{"title": "X", "fileType": "docx", "url": "https://docs.test/cache/files/x"}); w.Code != http.StatusNotFound {
		t.Errorf("copy: %d", w.Code)
	}
}

// readCount counts what is read of a body.
type readCount struct {
	io.Reader
	n int
}

func (c *readCount) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n += n
	return n, err
}

// A report reaches its body only under an address the front sealed, and a few at a time.
func TestOfficeCallbackBounds(t *testing.T) {
	o := openInEditor(t)
	post := func(target string) (int, int) {
		body := &readCount{Reader: strings.NewReader(`{"key":"` + o.key + `","status":2}`)}
		r := httptest.NewRequest(http.MethodPost, target, body)
		w := httptest.NewRecorder()
		o.h.ServeHTTP(w, r)
		return w.Code, body.n
	}
	if code, n := post("/ng/office/callback/pas-un-sceau"); code != http.StatusForbidden || n != 0 {
		t.Errorf("unsealed address: %d, %d bytes read", code, n)
	}
	for range maxOfficeCallbacks {
		o.front.callbacks.take("")
	}
	if code, n := post(o.report); code != http.StatusTooManyRequests || n != 0 {
		t.Errorf("one report too many: %d, %d bytes read", code, n)
	}
	o.front.callbacks.give("")
	if code, n := post(o.report); code != http.StatusForbidden || n == 0 {
		t.Errorf("unsigned report, once a place is free: %d, %d bytes read", code, n)
	}
	if w := o.call(office.StatusEditing, ""); w.Code != http.StatusOK {
		t.Errorf("signed report: %d", w.Code)
	}
}

func TestLockOwnerKeepsEditing(t *testing.T) {
	o := openInEditor(t)
	if err := o.store.LockFile(t.Context(), "f3", true); err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, o.h, "/ng/fichiers/d/16/f/f3/editer", nil); !strings.Contains(body, "&#34;mode&#34;:&#34;edit&#34;") {
		t.Errorf("the owner of the lock keeps editing")
	}
}

// The rights are those of the folder the file is in, whatever folder the address names.
func TestEditorRightsComeFromTheFile(t *testing.T) {
	o := openInEditor(t)
	if err := o.store.MoveFile(t.Context(), "f3", "280"); err != nil {
		t.Fatal(err)
	}
	if err := o.store.ActFolder(t.Context(), "280", mail.FolderTrash); err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, o.h, "/ng/fichiers/d/16/f/f3/editer", nil); strings.Contains(body, "&#34;mode&#34;:&#34;edit&#34;") {
		t.Error("the address must not give the right to edit")
	}
}

// rightsStore answers for folders under a share.
type rightsStore struct {
	*demo.Store
	rights string
	err    error
}

func (s rightsStore) FolderRights(context.Context, string) (string, error) { return s.rights, s.err }

// A file under a share is edited if the server says so: the sidebar does not list its folder.
func TestSharedSubfolderRights(t *testing.T) {
	f := &mail.File{ID: "zid:5", FolderID: "77"}
	for name, c := range map[string]struct {
		store rightsStore
		want  bool
	}{
		"write":   {rightsStore{rights: "rwidx"}, true},
		"read":    {rightsStore{rights: "r"}, false},
		"refused": {rightsStore{err: mail.ErrRefused}, false},
	} {
		c.store.Store = demo.New(time.Now())
		got, err := (&Server{store: c.store}).canWriteIn(t.Context(), f)
		if err != nil || got != c.want {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

// A preview asks Document Server for a PDF of the attachment, which it fetches from the front with
// its own signed call, and the browser gets the PDF from the front.
func TestPreviewOfAnOfficeAttachment(t *testing.T) {
	var h http.Handler
	var fetched string
	ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ConvertService.ashx":
			var c struct {
				URL, Key, Token string
				FileType        string `json:"filetype"`
				OutputType      string `json:"outputtype"`
			}
			if err := json.NewDecoder(r.Body).Decode(&c); err != nil || c.FileType != "docx" || c.OutputType != "pdf" || c.Token == "" || c.Key == "" {
				http.Error(w, "requête de conversion incomplète", http.StatusBadRequest)
				return
			}
			fetch := httptest.NewRequest(http.MethodGet, strings.TrimPrefix(c.URL, "http://front.test"), nil)
			fetch.Header.Set("Authorization", "Bearer "+signLikeDocumentServer(t, testOfficeSecret, map[string]any{"payload": map[string]string{"url": c.URL}}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, fetch)
			fetched = rec.Body.String()
			_, _ = io.WriteString(w, `{"endConvert":true,"percent":100,"fileUrl":"http://`+r.Host+`/cache/files/apercu.pdf"}`)
		case "/cache/files/apercu.pdf":
			_, _ = io.WriteString(w, "%PDF-1.4 apercu")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ds.Close)
	o, err := office.New(office.Config{PublicURL: ds.URL, FrontURL: "http://front.test/ng", Secret: testOfficeSecret, SealKey: []byte("fedcba9876543210fedcba9876543210")})
	if err != nil {
		t.Fatal(err)
	}
	store := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	s, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if _, body := get(t, s.Handler(), "/ng/d/2/m/4", nil); strings.Contains(body, "/msg/42/pj/2/apercu") {
		t.Error("sans Document Server, pas d'aperçu proposé")
	}
	if res, _ := get(t, s.Handler(), "/ng/d/2/m/4/msg/42/pj/2/apercu", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("sans Document Server : code %d", res.StatusCode)
	}
	s.UseOffice(o, nil, "")
	h = s.Handler()
	_, page := get(t, h, "/ng/d/2/m/4", nil)
	if !strings.Contains(page, `href="/ng/d/2/m/4/msg/42/pj/2/apercu"`) {
		t.Error("la carte du .docx propose l'aperçu")
	}
	// The preview opens in the panel beside the message: the link says how to show it and where
	// to download it, and the page carries the panel.
	if !strings.Contains(page, `href="/ng/d/2/m/4/msg/42/pj/2/apercu" target="_blank" rel="noopener" data-visionneuse="bureau" data-telecharger="/ng/d/2/m/4/msg/42/pj/2?telecharger=1"`) ||
		!strings.Contains(page, `id="visionneuse"`) || !strings.Contains(page, "/static/visionneuse.js") {
		t.Error("le .docx s'ouvre dans la visionneuse, à côté du message")
	}
	if _, pdf := get(t, h, "/ng/d/2/m/2", nil); !strings.Contains(pdf, `data-visionneuse="pdf"`) {
		t.Error("un PDF s'ouvre dans la visionneuse")
	}
	res, body := get(t, h, "/ng/d/2/m/4/msg/42/pj/2/apercu", nil)
	if res.StatusCode != http.StatusOK || body != "%PDF-1.4 apercu" || res.Header.Get("Content-Type") != "application/pdf" {
		t.Fatalf("aperçu : %d %q %s", res.StatusCode, body, res.Header.Get("Content-Type"))
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Errorf("l'aperçu doit pouvoir s'afficher dans la visionneuse : %s", csp)
	}
	if d := res.Header.Get("Content-Disposition"); !strings.HasPrefix(d, "inline") || !strings.Contains(d, "contrat-prestation-v2.pdf") {
		t.Errorf("Content-Disposition : %s", d)
	}
	if !strings.Contains(fetched, "contrat-prestation-v2.docx") {
		t.Errorf("Document Server a lu la pièce jointe chez le front : %q", fetched)
	}
	if res, _ := get(t, h, "/ng/d/2/m/2/msg/2/pj/2/apercu", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("un PDF s'affiche déjà sans conversion : code %d", res.StatusCode)
	}
}

// With fluid-ng-convert and Document Server both, the preview is fluid-ng-convert's: Document Server
// is not asked, and a type only it takes has no preview. Without fluid-ng-convert, Document Server
// previews what it takes.
func TestPreviewConvertBeforeDocumentServer(t *testing.T) {
	var asked atomic.Int32
	ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		http.Error(w, "Document Server n'est pas à demander", http.StatusInternalServerError)
	}))
	t.Cleanup(ds.Close)
	o, err := office.New(office.Config{PublicURL: ds.URL, FrontURL: "http://front.test/ng", Secret: testOfficeSecret, SealKey: []byte("fedcba9876543210fedcba9876543210")})
	if err != nil {
		t.Fatal(err)
	}
	f := newFalseConvert(t)
	_, _, s := serverConvert(t, f.socket, nil)
	s.UseOffice(o, nil, "")
	h := s.Handler()
	if _, page := get(t, h, "/ng/d/2/m/4", nil); !strings.Contains(page, `href="`+docxPreview+`" target="_blank" rel="noopener" data-visionneuse="bureau"`) {
		t.Error("la carte du .docx propose l'aperçu")
	}
	res, body := get(t, h, docxPreview, nil)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(body, "%PDF-") || f.count() != 1 || asked.Load() != 0 {
		t.Fatalf("aperçu : code %d, %.40q ; fluid-ng-convert %d fois, Document Server %d fois", res.StatusCode, body, f.count(), asked.Load())
	}
	alone, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	alone.UseOffice(o, nil, "")
	for name, want := range map[string][2]bool{"rapport.docx": {true, true}, "note.txt": {false, true}, "liste.csv": {false, true},
		"lettre.rtf": {false, true}, "archive.zip": {false, false}} {
		if got := [2]bool{s.previewOffice(name), alone.previewOffice(name)}; got != want {
			t.Errorf("%s : avec fluid-ng-convert %v, Document Server seul %v", name, got[0], got[1])
		}
	}
	if asked.Load() != 0 {
		t.Errorf("Document Server demandé %d fois", asked.Load())
	}
}

// Document Server's public address is behind Zimbra's proxy, under its certificate: the front
// trusts the authorities it trusts for Zimbra (-zimbra-ca), and they widen no address.
func TestOfficeTrustsZimbraAuthorities(t *testing.T) {
	// Without that authority, the edited document cannot be fetched: nothing is kept.
	o := openWith(t, editorSetup{secure: true})
	if w := o.call(office.StatusReady, o.server.URL+"/cache/files/save-finale"); w.Code != http.StatusInternalServerError || o.version() != 1 ||
		!strings.Contains(o.journal.String(), "x509") {
		t.Fatalf("sans l'autorité : %d, version %d\n%s", w.Code, o.version(), o.journal.String())
	}
	o = openWith(t, editorSetup{secure: true, roots: testAuthority})
	o.save(office.StatusReady, "finale")
	if o.version() != 2 || o.contentOf(2) != "finale" {
		t.Fatalf("avec l'autorité : version %d", o.version())
	}
	// Another server under the same authority, named by the call back: the front would trust it, and
	// still never asks it. Only the path is kept, on -office.
	var asked atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		_, _ = io.WriteString(w, "pas-ici")
	}))
	defer other.Close()
	if !other.Certificate().Equal(o.server.Certificate()) {
		t.Fatal("les deux serveurs d'essai partagent leur certificat")
	}
	if res, err := o.front.officeClient.Get(other.URL); err != nil {
		t.Fatalf("l'autre serveur est sous la même autorité : %v", err)
	} else {
		res.Body.Close()
	}
	asked.Store(0)
	if w := o.call(office.StatusReady, other.URL+"/cache/files/save-ailleurs"); w.Code != http.StatusOK || asked.Load() != 0 || o.version() != 3 ||
		o.contentOf(3) != "ailleurs" {
		t.Errorf("autre hôte : %d, demandé %d fois, version %d", w.Code, asked.Load(), o.version())
	}
}

// testAuthority trusts the authority of the test servers, httptest's: its certificate is valid for
// example.com, 127.0.0.1 and ::1.
func testAuthority(ds *httptest.Server) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(ds.Certificate())
	return pool
}

// -office-dial: the front connects to the address given, the server's own proxy, and keeps the name
// of -office for TLS and Host; the certificate is checked for that name.
func TestOfficeDial(t *testing.T) {
	o := openWith(t, editorSetup{secure: true, roots: testAuthority, name: "example.com"})
	o.save(office.StatusReady, "finale")
	if o.version() != 2 || o.contentOf(2) != "finale" || !slices.Equal(o.seen.all(), []string{"example.com example.com"}) {
		t.Errorf("version %d ; demandé : %q", o.version(), o.seen.all())
	}
	// The same address, but -office names a host its certificate does not cover: refused.
	o = openWith(t, editorSetup{secure: true, roots: testAuthority, name: "docs.exemple.test"})
	if w := o.call(office.StatusReady, o.server.URL+"/cache/files/save-finale"); w.Code != http.StatusInternalServerError || o.version() != 1 ||
		!strings.Contains(o.journal.String(), "x509") || len(o.seen.all()) != 0 {
		t.Errorf("autre nom : %d, version %d, demandé %q\n%s", w.Code, o.version(), o.seen.all(), o.journal.String())
	}
}

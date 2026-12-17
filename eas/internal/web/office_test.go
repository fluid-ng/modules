package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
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
	key             string
	server          *httptest.Server
}

// openInEditor plays the browser: it opens the editor and reads the signed configuration.
func openInEditor(t *testing.T) *officeHarness {
	t.Helper()
	ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cache/output.docx":
			_, _ = io.WriteString(w, "edited in the document server")
		case "/cache/redirect":
			http.Redirect(w, r, "https://elsewhere.test/secret", http.StatusFound)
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
	s.UseOffice(o)
	h := s.Handler()
	res, body := get(t, h, "/ng/fichiers/d/16/f/f3/editer", nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("code %d", res.StatusCode)
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src "+ds.URL) {
		t.Errorf("CSP: %s", csp)
	}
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
	return &officeHarness{t: t, h: h, store: store, key: c.Document.Key, server: ds,
		content: strings.TrimPrefix(c.Document.URL, "http://front.test"), report: strings.TrimPrefix(c.EditorConfig.CallbackURL, "http://front.test")}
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
	good := signLikeDocumentServer(t, testOfficeSecret, map[string]any{"payload": map[string]string{"url": "x"}})
	w := o.fetch("Bearer " + good)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "note ") {
		t.Errorf("%d %.40q", w.Code, w.Body.String())
	}
	o.content = "/ng/office/content/forged"
	if w := o.fetch("Bearer " + good); w.Code != http.StatusForbidden {
		t.Errorf("forged address: %d", w.Code)
	}
}

func TestSavingToVersion(t *testing.T) {
	o := openInEditor(t)
	output := o.server.URL + "/cache/output.docx"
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
		t.Errorf("another host: %d", w.Code)
	}
	if w := o.call(office.StatusReady, o.server.URL+"/cache/redirect"); w.Code != http.StatusInternalServerError || o.version() != 1 {
		t.Errorf("a redirect must not be followed: %d", w.Code)
	}
	if w := o.call(office.StatusReady, o.server.URL+"/cache/absent"); w.Code != http.StatusInternalServerError || o.version() != 1 {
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
	r := httptest.NewRequest(http.MethodPost, "/ng/office/callback/x", strings.NewReader(url.Values{}.Encode()))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Errorf("callback: %d", w.Code)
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

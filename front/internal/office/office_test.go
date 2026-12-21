// SPDX-License-Identifier: AGPL-3.0-or-later

package office

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	testSecret  = []byte("0123456789abcdef0123456789abcdef")
	testSealKey = []byte("fedcba9876543210fedcba9876543210")
	testNow     = time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
)

func newOffice(t *testing.T) *Office {
	t.Helper()
	o, err := New(Config{PublicURL: "https://docs.exemple.test/", FrontURL: "https://mail.exemple.test/ng/", Secret: testSecret, SealKey: testSealKey})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestNewChecksTheConfiguration(t *testing.T) {
	for name, c := range map[string]Config{
		"short secret": {PublicURL: "https://d.test", FrontURL: "https://f.test", Secret: []byte("short"), SealKey: testSealKey},
		"no server":    {PublicURL: "", FrontURL: "https://f.test", Secret: testSecret, SealKey: testSealKey},
		"no front":     {PublicURL: "https://d.test", FrontURL: "front", Secret: testSecret, SealKey: testSealKey},
		"odd scheme":   {PublicURL: "ftp://d.test", FrontURL: "https://f.test", Secret: testSecret, SealKey: testSealKey},
		"no seal key":  {PublicURL: "https://d.test", FrontURL: "https://f.test", Secret: testSecret},
		"same key":     {PublicURL: "https://d.test", FrontURL: "https://f.test", Secret: testSecret, SealKey: testSecret},
	} {
		if _, err := New(c); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestJWT(t *testing.T) {
	type claims struct {
		Name string `json:"name"`
		Exp  int64  `json:"exp,omitempty"`
	}
	token, err := sign(testSecret, claims{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	var got claims
	if err := verify(testSecret, token, testNow, &got); err != nil || got.Name != "a" {
		t.Fatalf("%v %+v", err, got)
	}
	if verify([]byte("another secret, of a fair length!"), token, testNow, &got) == nil {
		t.Error("the wrong secret must fail")
	}
	parts := strings.Split(token, ".")
	if verify(testSecret, parts[0]+"."+encoding.EncodeToString([]byte(`{"name":"b"}`))+"."+parts[2], testNow, &got) == nil {
		t.Error("changed claims must fail")
	}
	none := encoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + parts[1] + "."
	if verify(testSecret, none, testNow, &got) == nil {
		t.Error("alg none must fail")
	}
	old, _ := sign(testSecret, claims{Name: "a", Exp: testNow.Add(-2 * time.Minute).Unix()})
	if verify(testSecret, old, testNow, &got) == nil {
		t.Error("an expired token must fail")
	}
	recent, _ := sign(testSecret, claims{Name: "a", Exp: testNow.Add(-30 * time.Second).Unix()})
	if err := verify(testSecret, recent, testNow, &got); err != nil {
		t.Errorf("clock tolerance: %v", err)
	}
}

func TestPage(t *testing.T) {
	o := newOffice(t)
	f := File{ID: "z1:501", UUID: "u1", Name: "Budget 2027.XLSX", Version: 3}
	p, err := o.Page(f, "a@exemple.test", true, "session-token", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if p.ScriptURL != "https://docs.exemple.test/web-apps/apps/api/documents/api.js" {
		t.Errorf("%q", p.ScriptURL)
	}
	var c config
	if err := json.Unmarshal(p.Config, &c); err != nil {
		t.Fatal(err)
	}
	if c.DocumentType != "cell" || c.Document.FileType != "xlsx" || c.Document.Title != f.Name || c.Document.Key != o.Key(f) ||
		c.EditorConfig.Mode != "edit" || c.EditorConfig.User.ID != "a@exemple.test" || !c.Document.Permissions["edit"] {
		t.Errorf("%+v", c)
	}
	if strings.Contains(string(p.Config), "session-token") {
		t.Error("the session token must not be readable in the configuration")
	}
	var signed config
	if err := verify(testSecret, c.Token, testNow, &signed); err != nil {
		t.Fatal(err)
	}
	if signed.Document.URL != c.Document.URL || signed.EditorConfig.CallbackURL != c.EditorConfig.CallbackURL {
		t.Errorf("the token must carry the same configuration: %+v", signed)
	}
	sealed, ok := strings.CutPrefix(c.Document.URL, "https://mail.exemple.test/ng/office/content/")
	if !ok {
		t.Fatalf("%q", c.Document.URL)
	}
	a, err := o.OpenAccess(sealed, testNow)
	if err != nil || a.SessionToken != "session-token" || a.FileID != "z1:501" || a.Version != 3 || a.Base != 3 || a.Key != o.Key(f) {
		t.Errorf("%v %+v", err, a)
	}
	// A session still open after a forced save: the key of its base, the content of the latest.
	joined := File{ID: "z1:501", UUID: "u1", Name: "Budget 2027.XLSX", Version: 3, Base: 2}
	if p, err = o.Page(joined, "b@exemple.test", true, "t2", testNow); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(p.Config, &c); err != nil {
		t.Fatal(err)
	}
	a, err = o.OpenAccess(strings.TrimPrefix(c.Document.URL, "https://mail.exemple.test/ng/office/content/"), testNow)
	if err != nil || c.Document.Key != o.Key(File{UUID: "u1", Version: 2}) || a.Version != 3 || a.Base != 2 || a.SessionBase() != 2 || a.Key != c.Document.Key {
		t.Errorf("session rejointe : %v %+v %q", err, a, c.Document.Key)
	}

	p, err = o.Page(f, "a@exemple.test", false, "t", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(p.Config, &c); err != nil {
		t.Fatal(err)
	}
	if c.EditorConfig.Mode != "view" || c.Document.Permissions["edit"] {
		t.Errorf("read-only: %+v", c)
	}
	if _, err := o.Page(File{ID: "1", Name: "photo.png"}, "a", true, "t", testNow); err == nil {
		t.Error("an unknown format must be refused")
	}
}

func TestKeyChangesWithTheVersion(t *testing.T) {
	o := newOffice(t)
	a, b := o.Key(File{UUID: "u", Version: 1}), o.Key(File{UUID: "u", Version: 2})
	if a == b || a != o.Key(File{UUID: "u", Version: 1, Name: "x"}) || len(a) != 32 {
		t.Errorf("%q %q", a, b)
	}
}

// The key names the session's base when there is one; an address made before Base reads its
// Version as the base.
func TestKeyOfTheSessionBase(t *testing.T) {
	o := newOffice(t)
	if o.Key(File{UUID: "u", Version: 5, Base: 3}) != o.Key(File{UUID: "u", Version: 3}) || o.Key(File{UUID: "u", Version: 5, Base: 3}) == o.Key(File{UUID: "u", Version: 5}) {
		t.Error("la clé suit la base")
	}
	if (Access{Version: 4}).SessionBase() != 4 || (Access{Version: 4, Base: 2}).SessionBase() != 2 {
		t.Error("SessionBase")
	}
}

func TestKeyIsTheSameDocumentForEveryone(t *testing.T) {
	o := newOffice(t)
	if o.Key(File{ID: "501", UUID: "u1", Version: 1}) == o.Key(File{ID: "501", UUID: "u2", Version: 1}) {
		t.Error("the same item number in two mailboxes is not the same document")
	}
	if o.Key(File{ID: "501", UUID: "u1", Version: 1}) != o.Key(File{ID: "z1:501", UUID: "u1", Version: 1}) {
		t.Error("an owner and a share must edit together")
	}
}

// Only the front can name a document or a preview: the names are a MAC under its key, which
// Document Server never holds, and not a hash anyone can compute from what they name.
func TestKeysNeedTheFrontsKey(t *testing.T) {
	o := newOffice(t)
	other, err := New(Config{PublicURL: "https://office.exemple.fr", FrontURL: "https://webmail.exemple.fr/ng", Secret: []byte(strings.Repeat("s", 32)),
		SealKey: []byte(strings.Repeat("k", 32))})
	if err != nil {
		t.Fatal(err)
	}
	f := File{UUID: "u1", Version: 1}
	sum := sha256.Sum256([]byte(f.UUID + "\x00" + strconv.Itoa(f.Version)))
	if k := o.Key(f); k == other.Key(f) || k == hex.EncodeToString(sum[:16]) {
		t.Errorf("a key anyone can compute: %s", k)
	}
	p := o.PreviewKey("a@exemple.fr", "7", "2", "12 Ko")
	if p == other.PreviewKey("a@exemple.fr", "7", "2", "12 Ko") || p == o.PreviewKey("a@exemple.fr", "7", "3", "12 Ko") ||
		p == o.PreviewKey("b@exemple.fr", "7", "2", "12 Ko") || p == o.Key(File{UUID: "a@exemple.fr\x007\x002", Version: 12}) || len(p) != 32 {
		t.Errorf("preview key: %s", p)
	}
}

// A session note's seal binds the file and both versions, under the front's key: a note copied from
// another file, or written by anyone else, does not pass.
func TestSealNote(t *testing.T) {
	o := newOffice(t)
	other, err := New(Config{PublicURL: "https://office.exemple.fr", FrontURL: "https://webmail.exemple.fr/ng", Secret: []byte(strings.Repeat("s", 32)),
		SealKey: []byte(strings.Repeat("k", 32))})
	if err != nil {
		t.Fatal(err)
	}
	seal := o.SealNote("u1", 1, 2)
	for _, x := range []string{o.SealNote("u2", 1, 2), o.SealNote("u1", 1, 3), o.SealNote("u1", 2, 2), other.SealNote("u1", 1, 2), o.Key(File{UUID: "u1", Version: 1})} {
		if x == seal {
			t.Errorf("même sceau : %s", x)
		}
	}
	if seal != o.SealNote("u1", 1, 2) || len(seal) != 32 {
		t.Errorf("sceau : %s", seal)
	}
}

func TestAccess(t *testing.T) {
	o := newOffice(t)
	sealed, err := o.sealAccess(Access{SessionToken: "s", FileID: "1", Expires: testNow.Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "s\"") {
		t.Error("the access must be encrypted")
	}
	if _, err := o.OpenAccess(sealed, testNow.Add(2*time.Hour)); !errors.Is(err, ErrRefused) {
		t.Errorf("expired: %v", err)
	}
	flipped := []byte(sealed)
	flipped[len(flipped)/2] ^= 1
	if _, err := o.OpenAccess(string(flipped), testNow); !errors.Is(err, ErrRefused) {
		t.Errorf("tampered: %v", err)
	}
	if _, err := o.OpenAccess("", testNow); !errors.Is(err, ErrRefused) {
		t.Errorf("empty: %v", err)
	}
	other, _ := New(Config{PublicURL: "https://d.test", FrontURL: "https://f.test", Secret: testSecret, SealKey: []byte("another key, also of a fair length")})
	if _, err := other.OpenAccess(sealed, testNow); !errors.Is(err, ErrRefused) {
		t.Errorf("another key: %v", err)
	}
}

func TestReadCallback(t *testing.T) {
	o := newOffice(t)
	report := Callback{Key: "k", Status: StatusReady, URL: "https://docs.exemple.test/cache/output.docx"}
	inBody, _ := sign(testSecret, report)
	body, _ := json.Marshal(map[string]string{"token": inBody})
	if c, err := o.ReadCallback(body, "", testNow); err != nil || c != report || !c.MustSave() {
		t.Errorf("in body: %v %+v", err, c)
	}
	inHeader, _ := sign(testSecret, map[string]any{"payload": report})
	if c, err := o.ReadCallback([]byte(`{"key":"forged","status":2,"url":"https://evil.test/"}`), "Bearer "+inHeader, testNow); err != nil || c != report {
		t.Errorf("the header wins over the unsigned body: %v %+v", err, c)
	}
	for name, try := range map[string]struct{ body, header string }{
		"unsigned":   {`{"key":"k","status":2,"url":"https://evil.test/"}`, ""},
		"bad header": {`{}`, "Bearer abc"},
		"not json":   {`nope`, "Bearer " + inHeader},
	} {
		if _, err := o.ReadCallback([]byte(try.body), try.header, testNow); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if (Callback{Status: StatusClosed}).MustSave() || !(Callback{Status: StatusForceSave}).MustSave() {
		t.Error("MustSave")
	}
}

// The token Document Server sends to fetch a file names that file's address: it opens no other
// file, and nothing once expired.
func TestCheckRequest(t *testing.T) {
	o := newOffice(t)
	seal := func(file string) string {
		sealed, err := o.sealAccess(Access{SessionToken: "s", FileID: file, Expires: testNow.Add(time.Hour).Unix()})
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	sealed, other := seal("1"), seal("2")
	address := "https://mail.exemple.test/ng/office/content/" + sealed
	bearer := func(secret []byte, claims map[string]any) string {
		token, err := sign(secret, claims)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + token
	}
	naming := func(u string) map[string]any { return map[string]any{"payload": map[string]string{"url": u}} }
	for name, h := range map[string]string{
		"under payload":    bearer(testSecret, naming(address)),
		"at the top level": bearer(testSecret, map[string]any{"url": address}),
		"host in capitals": bearer(testSecret, naming("HTTPS://MAIL.exemple.test/ng/office/content/"+sealed)),
	} {
		if err := o.CheckRequest(h, sealed, testNow); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, h := range map[string]string{
		"no header":      "",
		"empty bearer":   "Bearer ",
		"basic":          "Basic abc",
		"not a token":    "Bearer a.b.c",
		"another secret": bearer([]byte("not the shared secret, but long!"), naming(address)),
		"no address":     bearer(testSecret, map[string]any{}),
		"another file":   bearer(testSecret, naming("https://mail.exemple.test/ng/office/content/"+other)),
		"another host":   bearer(testSecret, naming("https://evil.test/ng/office/content/"+sealed)),
		"another prefix": bearer(testSecret, naming("https://mail.exemple.test/autre/office/content/"+sealed)),
		"with a query":   bearer(testSecret, naming(address+"?x=1")),
		"expired": bearer(testSecret, map[string]any{"payload": map[string]string{"url": address},
			"exp": testNow.Add(-time.Hour).Unix()}),
	} {
		if err := o.CheckRequest(h, sealed, testNow); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A token for this file, sent to fetch another: refused.
	if err := o.CheckRequest(bearer(testSecret, naming(address)), other, testNow); !errors.Is(err, ErrRefused) {
		t.Errorf("token of another file: %v", err)
	}
	if err := o.CheckRequest(bearer(testSecret, naming(address)), "", testNow); !errors.Is(err, ErrRefused) {
		t.Errorf("no access: %v", err)
	}
}

// Until f0a6a15, the seal key came from the secret shared with Document Server, which could thus
// open and make accesses. One sealed that way opens nothing any more.
func TestAccessSealedTheOldWayIsRefused(t *testing.T) {
	old := &Office{seal: sha256.Sum256(append([]byte("front office access\x00"), testSecret...))}
	sealed, err := old.sealAccess(Access{SessionToken: "s", FileID: "1", Expires: testNow.Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.OpenAccess(sealed, testNow); err != nil {
		t.Fatalf("the old way must still seal, for the test to mean something: %v", err)
	}
	if _, err := newOffice(t).OpenAccess(sealed, testNow); !errors.Is(err, ErrRefused) {
		t.Errorf("sealed with the old derivation: %v", err)
	}
}

// What Document Server names is fetched on -office: its path under the cache and its query, never
// its scheme, host or port.
func TestDownloadAddress(t *testing.T) {
	o := newOffice(t)
	for given, want := range map[string]string{
		"https://docs.exemple.test/cache/files/data/k_1/output.docx/output.docx?md5=x&expires=1&filename=output.docx": "https://docs.exemple.test/cache/files/data/k_1/output.docx/output.docx?md5=x&expires=1&filename=output.docx",
		// An alias of the public name, the scheme its browser saw, a port, a user: none is reached.
		"http://alias.exemple.test:8080/cache/files/a.pdf?md5=x":   "https://docs.exemple.test/cache/files/a.pdf?md5=x",
		"https://moi:secret@evil.test/cache/files/a.pdf?md5=x#ici": "https://docs.exemple.test/cache/files/a.pdf?md5=x",
		"/cache/files/a.pdf": "https://docs.exemple.test/cache/files/a.pdf",
		// An escaped name stays as Document Server signed it.
		"https://docs.exemple.test/cache/files/a%24b.pdf?md5=x":                                                     "https://docs.exemple.test/cache/files/a%24b.pdf?md5=x",
		"https://docs.exemple.test/cache/files/conv_k_pdf/output.pdf/Note%20de%20service%20%C3%A9t%C3%A9.pdf?md5=x": "https://docs.exemple.test/cache/files/conv_k_pdf/output.pdf/Note%20de%20service%20%C3%A9t%C3%A9.pdf?md5=x",
	} {
		if got, err := o.DownloadAddress(given); err != nil || got != want {
			t.Errorf("%q : %q, %v", given, got, err)
		}
	}
	for _, u := range []string{"https://docs.exemple.test/a", "https://docs.exemple.test/cache/a", "https://docs.exemple.test/cache/files",
		"https://docs.exemple.test/cache/filesX/a", "file:///racine/passwd", ":", "https://docs.exemple.test/cache/files/../../admin",
		"https://docs.exemple.test/cache/files/%2e%2e/%2e%2e/admin", "https://docs.exemple.test/cache/files/a%2f..%2f..%2fadmin",
		"https://docs.exemple.test/cache/files/a%2F..%2F..%2Fadmin", "https://docs.exemple.test/cache/files/a%2Fb",
		"https://docs.exemple.test/cache/files/a%2fb", "https://docs.exemple.test/cache/files/a%5c..%5cadmin",
		"https://docs.exemple.test/cache/files/a\\b", "https://docs.exemple.test/cache/files//a", "https://docs.exemple.test/cache/files/a/./b",
		"https://docs.exemple.test/cache/files/a/"} {
		if got, err := o.DownloadAddress(u); !errors.Is(err, ErrRefused) || got != "" {
			t.Errorf("%q : %q, %v", u, got, err)
		}
	}
	// Published under a path of a shared host: the cache under that path only.
	under, err := New(Config{PublicURL: "https://outils.exemple.test/ds/", FrontURL: "https://mail.exemple.test/ng/", Secret: testSecret, SealKey: testSealKey})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := under.DownloadAddress("http://alias.exemple.test/ds/cache/files/output.docx?md5=x"); err != nil || got != "https://outils.exemple.test/ds/cache/files/output.docx?md5=x" {
		t.Errorf("%q, %v", got, err)
	}
	for _, u := range []string{"https://outils.exemple.test/cache/files/a", "https://outils.exemple.test/autre/cache/files/a",
		"https://outils.exemple.test/dsX/cache/files/a", "https://outils.exemple.test/ds/../cache/files/a", "https://outils.exemple.test/ds%2fcache/files/a"} {
		if _, err := under.DownloadAddress(u); !errors.Is(err, ErrRefused) {
			t.Errorf("%q : %v", u, err)
		}
	}
}

func TestConvertAttachment(t *testing.T) {
	o := newOffice(t)
	if _, _, err := o.ConvertAttachment("42", "2", "photo.png", "k", "jeton", testNow); err == nil {
		t.Error("une image ne se convertit pas")
	}
	endpoint, body, err := o.ConvertAttachment("42", "2", "Contrat.DOCX", "cle", "jeton-de-session", testNow)
	if err != nil {
		t.Fatal(err)
	}
	var c convertRequest
	if err := json.Unmarshal(body, &c); err != nil {
		t.Fatal(err)
	}
	if endpoint != "https://docs.exemple.test/ConvertService.ashx" || c.FileType != "docx" || c.OutputType != "pdf" || c.Async || c.Key != "cle" {
		t.Errorf("%s %+v", endpoint, c)
	}
	if strings.Contains(string(body), "jeton-de-session") {
		t.Error("le jeton de session ne passe que scellé")
	}
	var signed convertRequest
	if err := verify(testSecret, c.Token, testNow, &signed); err != nil || signed.URL != c.URL || signed.ExpiresAt != testNow.Add(convertLifetime).Unix() {
		t.Errorf("requête signée : %v, échéance %d", err, signed.ExpiresAt)
	}
	if err := verify(testSecret, c.Token, testNow.Add(convertLifetime+time.Hour), &signed); err == nil {
		t.Error("la requête signée vaut plus longtemps que son accès")
	}
	access, err := o.OpenAccess(strings.TrimPrefix(c.URL, "https://mail.exemple.test/ng/office/content/"), testNow)
	if err != nil || access.Msg != "42" || access.Part != "2" || access.SessionToken != "jeton-de-session" || access.FileID != "" {
		t.Errorf("accès : %+v %v", access, err)
	}
	if _, err := o.OpenAccess(strings.TrimPrefix(c.URL, "https://mail.exemple.test/ng/office/content/"), testNow.Add(convertLifetime+time.Minute)); err == nil {
		t.Error("l'accès d'un aperçu ne dure que le temps de la conversion")
	}
}

func TestReadConversion(t *testing.T) {
	o := newOffice(t)
	if u, err := o.ReadConversion([]byte(`{"endConvert":true,"fileUrl":"http://alias.test/cache/files/a.pdf?md5=x"}`)); err != nil || u != "https://docs.exemple.test/cache/files/a.pdf?md5=x" {
		t.Errorf("%q %v", u, err)
	}
	if _, err := o.ReadConversion([]byte(`{"endConvert":false,"percent":40}`)); !errors.Is(err, ErrPending) {
		t.Errorf("en cours : %v", err)
	}
	if _, err := o.ReadConversion([]byte(`{"error":-4}`)); err == nil || errors.Is(err, ErrPending) {
		t.Errorf("erreur de Document Server : %v", err)
	}
	if _, err := o.ReadConversion([]byte(`{"endConvert":true,"fileUrl":"https://docs.exemple.test/a.pdf"}`)); !errors.Is(err, ErrRefused) {
		t.Errorf("un PDF ailleurs que dans le cache de Document Server : %v", err)
	}
}

// An address a browser gives is Document Server's only if it names its host, whatever the scheme its proxy shows or the port.
func TestNamesDocumentServer(t *testing.T) {
	o := newOffice(t)
	for address, want := range map[string]bool{
		"https://docs.exemple.test/cache/files/data/k/output.docx": true,
		"http://docs.exemple.test/cache/files/data/k/output.docx":  true,
		"https://DOCS.exemple.test:8443/cache/files/x":             true,
		"https://elsewhere.test/cache/files/x":                     false,
		"https://docs.exemple.test.elsewhere.test/cache/files/x":   false,
		"https://user@elsewhere.test/cache/files/x":                false,
		"/cache/files/x": false,
		"":               false,
	} {
		if got := o.NamesDocumentServer(address); got != want {
			t.Errorf("%q : %v", address, got)
		}
	}
}

package office

import (
	"encoding/json"
	"errors"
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
	if c.DocumentType != "cell" || c.Document.FileType != "xlsx" || c.Document.Title != f.Name || c.Document.Key != f.Key() ||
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
	if err != nil || a.SessionToken != "session-token" || a.FileID != "z1:501" || a.Version != 3 || a.Key != f.Key() {
		t.Errorf("%v %+v", err, a)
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
	a, b := File{UUID: "u", Version: 1}.Key(), File{UUID: "u", Version: 2}.Key()
	if a == b || a != (File{UUID: "u", Version: 1, Name: "x"}).Key() || len(a) != 32 {
		t.Errorf("%q %q", a, b)
	}
}

func TestKeyIsTheSameDocumentForEveryone(t *testing.T) {
	if (File{ID: "501", UUID: "u1", Version: 1}).Key() == (File{ID: "501", UUID: "u2", Version: 1}).Key() {
		t.Error("the same item number in two mailboxes is not the same document")
	}
	if (File{ID: "501", UUID: "u1", Version: 1}).Key() != (File{ID: "z1:501", UUID: "u1", Version: 1}).Key() {
		t.Error("an owner and a share must edit together")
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

func TestCheckRequest(t *testing.T) {
	o := newOffice(t)
	token, _ := sign(testSecret, map[string]any{"payload": map[string]string{"url": "x"}})
	if err := o.CheckRequest("Bearer "+token, testNow); err != nil {
		t.Error(err)
	}
	for _, h := range []string{"", "Bearer ", "Basic abc", "Bearer a.b.c"} {
		if err := o.CheckRequest(h, testNow); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v", h, err)
		}
	}
}

func TestCheckDownload(t *testing.T) {
	o := newOffice(t)
	if err := o.CheckDownload("https://docs.exemple.test/cache/files/output.docx?md5=x"); err != nil {
		t.Error(err)
	}
	for _, u := range []string{"https://evil.test/a", "http://docs.exemple.test/a", "https://docs.exemple.test.evil.test/a", "file:///etc/passwd", ":"} {
		if err := o.CheckDownload(u); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v", u, err)
		}
	}
}

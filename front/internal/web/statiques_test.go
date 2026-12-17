// SPDX-License-Identifier: AGPL-3.0-or-later
package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"testing/fstest"
)

// The interface's files: an ETag each, asked again at each page, gzipped for whoever accepts it;
// before, neither: the browser took them whole at each page, some 360 KB from one module to
// another.

func gunzip(t *testing.T, b string) []byte {
	t.Helper()
	z, err := gzip.NewReader(strings.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStaticFilesETagAndGzip(t *testing.T) {
	h := server(t)
	sub, _ := fs.Sub(staticFS, "static")
	n := 0
	err := fs.WalkDir(sub, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		n++
		want, _ := fs.ReadFile(sub, name)
		kind := mime.TypeByExtension(path.Ext(name))
		plainRes, plain := get(t, h, "/ng/static/"+name, nil)
		gzRes, gz := get(t, h, "/ng/static/"+name, map[string]string{"Accept-Encoding": "gzip, deflate, br"})
		for _, c := range []struct {
			how string
			res *http.Response
		}{{"sans gzip", plainRes}, {"avec gzip", gzRes}} {
			hd := c.res.Header
			if c.res.StatusCode != http.StatusOK || hd.Get("Content-Type") != kind || kind == "" || hd.Get("Cache-Control") != "no-cache" ||
				!strings.Contains(hd.Get("Vary"), "Accept-Encoding") || !strings.HasPrefix(hd.Get("ETag"), `"`) || hd.Get("Last-Modified") != "" {
				t.Errorf("%s, %s : code %d, type %q, Cache-Control %q, Vary %q, ETag %q", name, c.how, c.res.StatusCode, hd.Get("Content-Type"),
					hd.Get("Cache-Control"), hd.Get("Vary"), hd.Get("ETag"))
			}
		}
		if plain != string(want) || plainRes.Header.Get("Content-Encoding") != "" || strings.HasSuffix(plainRes.Header.Get("ETag"), `-gz"`) {
			t.Errorf("%s sans gzip : le fichier tel quel attendu, encodage %q", name, plainRes.Header.Get("Content-Encoding"))
		}
		switch gzRes.Header.Get("Content-Encoding") {
		case "gzip":
			if !bytes.Equal(gunzip(t, gz), want) || len(gz) >= len(want) || gzRes.Header.Get("ETag") == plainRes.Header.Get("ETag") ||
				!strings.HasSuffix(gzRes.Header.Get("ETag"), `-gz"`) {
				t.Errorf("%s : la copie gzip doit rendre le fichier, plus petite, sous son propre ETag (%q, %q)", name, gzRes.Header.Get("ETag"), plainRes.Header.Get("ETag"))
			}
		case "":
			if gz != string(want) || len(want) > 4096 {
				t.Errorf("%s (%d octets) : un fichier de cette taille doit partir compressé", name, len(want))
			}
		default:
			t.Errorf("%s : encodage %q", name, gzRes.Header.Get("Content-Encoding"))
		}
		return nil
	})
	if err != nil || n < 12 {
		t.Errorf("%d fichiers, erreur %v", n, err)
	}
}

// An unchanged file comes back without its body, each variant under its own ETag.
func TestStaticFilesNotModified(t *testing.T) {
	h := server(t)
	plainRes, _ := get(t, h, "/ng/static/front.js", nil)
	gzRes, _ := get(t, h, "/ng/static/front.js", map[string]string{"Accept-Encoding": "gzip"})
	plainTag, gzTag := plainRes.Header.Get("ETag"), gzRes.Header.Get("ETag")
	for _, c := range []struct {
		how      string
		headers  map[string]string
		code     int
		encoding string
	}{
		{"ETag simple, sans gzip", map[string]string{"If-None-Match": plainTag}, http.StatusNotModified, ""},
		{"ETag gzip, avec gzip", map[string]string{"If-None-Match": gzTag, "Accept-Encoding": "gzip"}, http.StatusNotModified, ""},
		{"les deux ETag, avec gzip", map[string]string{"If-None-Match": plainTag + ", " + gzTag, "Accept-Encoding": "gzip"}, http.StatusNotModified, ""},
		{"ETag simple, avec gzip", map[string]string{"If-None-Match": plainTag, "Accept-Encoding": "gzip"}, http.StatusOK, "gzip"},
		{"ETag gzip, sans gzip", map[string]string{"If-None-Match": gzTag}, http.StatusOK, ""},
		{"ETag d'un autre contenu", map[string]string{"If-None-Match": `"000000000000000000000000"`}, http.StatusOK, ""},
	} {
		res, body := get(t, h, "/ng/static/front.js", c.headers)
		if res.StatusCode != c.code || (c.code == http.StatusNotModified && body != "") ||
			(c.code == http.StatusOK && (body == "" || res.Header.Get("Content-Encoding") != c.encoding)) {
			t.Errorf("%s : code %d, %d octets, encodage %q", c.how, res.StatusCode, len(body), res.Header.Get("Content-Encoding"))
		}
	}
	// HEAD: the headers of the variant, not its body.
	r := httptest.NewRequest(http.MethodHead, "/ng/static/front.css", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("ETag") == "" {
		t.Errorf("HEAD : code %d, %d octets, encodage %q", w.Code, w.Body.Len(), w.Header().Get("Content-Encoding"))
	}
	if res, _ := get(t, h, "/ng/static/absent.js", map[string]string{"Accept-Encoding": "gzip"}); res.StatusCode != http.StatusNotFound {
		t.Errorf("fichier absent : code %d", res.StatusCode)
	}
}

// The pages never: they carry the CSRF token, which the size of a compressed answer would give away.
func TestPagesNeverCompressed(t *testing.T) {
	modules, others := interfacePages(t)
	for _, c := range append(modules, others...) {
		res, page := get(t, c.h, c.url, map[string]string{"Accept-Encoding": "gzip"})
		if res.Header.Get("Content-Encoding") != "" || !strings.HasPrefix(page, "<!doctype html>") || res.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s : encodage %q, Cache-Control %q", c.name, res.Header.Get("Content-Encoding"), res.Header.Get("Cache-Control"))
		}
	}
}

func TestAcceptsGzip(t *testing.T) {
	for header, want := range map[string]bool{
		"gzip": true, "gzip, deflate, br": true, "GZIP": true, "x-gzip": true, "deflate, gzip;q=1.0": true, "gzip; q=0.5": true, "*": true,
		"": false, "br": false, "identity": false, "gzip;q=0": false, "gzip; q=0.000": false, "*;q=0": false, "gzip;q=0, *": false,
		"gzip;q=abc": false, "br, *;q=0.1": true, "gzipped": false,
	} {
		if got := acceptsGzip([]string{header}); got != want {
			t.Errorf("Accept-Encoding %q : %v, attendu %v", header, got, want)
		}
	}
	if !acceptsGzip([]string{"br", "gzip"}) || acceptsGzip(nil) {
		t.Error("plusieurs en-têtes Accept-Encoding se lisent ensemble")
	}
}

// The ETag follows the content; a file too small to gain is not compressed.
func TestStaticETagFollowsContent(t *testing.T) {
	long := strings.Repeat("const a = 'zcs-ng';\n", 200)
	one, err := loadStatic(fstest.MapFS{"a.js": {Data: []byte(long)}, "b.js": {Data: []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}
	two, _ := loadStatic(fstest.MapFS{"a.js": {Data: []byte(long + "//")}})
	again, _ := loadStatic(fstest.MapFS{"a.js": {Data: []byte(long)}})
	if one["a.js"].etag == two["a.js"].etag || one["a.js"].etagGzip == two["a.js"].etagGzip || one["a.js"].etag != again["a.js"].etag {
		t.Errorf("ETag : %s, %s, %s", one["a.js"].etag, two["a.js"].etag, again["a.js"].etag)
	}
	if one["a.js"].gz == nil || one["b.js"].gz != nil || one["b.js"].etagGzip != "" {
		t.Errorf("gzip : a.js %d octets, b.js %d", len(one["a.js"].gz), len(one["b.js"].gz))
	}
}

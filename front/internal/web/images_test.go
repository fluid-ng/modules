// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
)

func TestPublicAddress(t *testing.T) {
	for _, c := range []struct {
		address string
		want    bool
	}{
		{"93.184.215.14:443", true}, {"93.184.215.14:80", true}, {"[2606:2800:21f:cb07::1]:443", true},
		{"93.184.215.14:8080", false}, {"93.184.215.14:7071", false}, {"93.184.215.14:22", false},
		{"0.0.0.0:80", false}, {"10.1.2.3:443", false}, {"100.64.0.1:443", false}, {"127.0.0.1:443", false},
		{"169.254.169.254:80", false}, {"172.16.5.4:443", false}, {"172.31.255.255:443", false},
		{"192.0.0.8:443", false}, {"192.168.1.1:80", false}, {"198.18.0.1:443", false}, {"224.0.0.1:80", false},
		{"240.0.0.1:80", false}, {"255.255.255.255:80", false},
		{"[::]:80", false}, {"[::1]:443", false}, {"[::10.0.0.1]:443", false}, {"[fc00::1]:443", false},
		{"[fd12:3456::1]:443", false}, {"[fe80::1]:443", false}, {"[ff02::1]:443", false},
		{"[::ffff:10.0.0.1]:443", false}, {"[::ffff:127.0.0.1]:80", false}, {"[::ffff:93.184.215.14]:443", true},
		{"[64:ff9b::a00:1]:443", false}, {"[2002:a00:1::1]:443", false}, {"[2001:0:a00:1::1]:443", false},
	} {
		if got := publicAddress(netip.MustParseAddrPort(c.address)); got != c.want {
			t.Errorf("%s : %v, attendu %v", c.address, got, c.want)
		}
	}
}

// loopbackProxy may fetch from the test servers, on 127.0.0.1: publicAddress refuses them.
func loopbackProxy(t *testing.T, allow func(netip.AddrPort) bool) *imageProxy {
	t.Helper()
	if allow == nil {
		allow = func(ap netip.AddrPort) bool { return ap.Addr().IsLoopback() }
	}
	p, err := newImageProxy(allow)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func pngImage(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestImageSeal(t *testing.T) {
	p := loopbackProxy(t, nil)
	mine, other := []byte("session A"), []byte("session B")
	raw := "https://images.exemple.fr/bandeau.jpg?d=jeton-du-destinataire"
	sealed, ok := p.seal(mine, raw)
	if !ok || strings.Contains(sealed, "exemple") || strings.Contains(sealed, "jeton") {
		t.Fatalf("scellé : %q", sealed)
	}
	if got, err := p.open(mine, sealed); err != nil || got != raw {
		t.Errorf("ouverture : %q %v", got, err)
	}
	if _, err := p.open(other, sealed); err == nil {
		t.Error("une autre session ouvre le scellé")
	}
	b := []byte(sealed)
	b[len(b)/2] ^= 1
	for _, bad := range []string{string(b), "", "abc", sealed[:20], strings.Repeat("A", 200)} {
		if _, err := p.open(mine, bad); err == nil {
			t.Errorf("scellé %q accepté", bad)
		}
	}
	if _, ok := p.seal(mine, "https://x.fr/"+strings.Repeat("a", maxImageURL)); ok {
		t.Error("une adresse trop longue est scellée")
	}
	if _, err := loopbackProxy(t, nil).open(mine, sealed); err == nil {
		t.Error("une autre clé ouvre le scellé")
	}
}

func TestImageFetch(t *testing.T) {
	img := pngImage(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/logo.png", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" || r.Header.Get("Referer") != "" || r.Header.Get("User-Agent") != "fluid-ng-front" {
			t.Errorf("en-têtes envoyés : %v", r.Header)
		}
		w.Header().Set("Content-Type", "text/html") // the bytes say otherwise
		w.Header().Set("Set-Cookie", "suivi=1")
		_, _ = w.Write(img)
	})
	mux.HandleFunc("/image.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`))
	})
	mux.HandleFunc("/page.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte(`<html><script>alert(1)</script></html>`))
	})
	mux.HandleFunc("/annonce", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "99999999")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/flux", func(w http.ResponseWriter, r *http.Request) { // no Content-Length
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(img)
		w.(http.Flusher).Flush()
		_, _ = w.Write(make([]byte, maxImage))
	})
	mux.HandleFunc("/absente", http.NotFound)
	mux.HandleFunc("/redirection", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/logo.png", http.StatusFound)
	})
	mux.HandleFunc("/boucle", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/boucle", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p := loopbackProxy(t, nil)

	body, typ, err := p.fetch(t.Context(), srv.URL+"/logo.png")
	if err != nil || typ != "image/png" || !bytes.Equal(body, img) {
		t.Fatalf("image : %s %v", typ, err)
	}
	if _, typ, err := p.fetch(t.Context(), srv.URL+"/redirection"); err != nil || typ != "image/png" {
		t.Errorf("redirection : %s %v", typ, err)
	}
	for _, path := range []string{"/image.svg", "/page.html", "/annonce", "/flux", "/absente", "/boucle"} {
		if _, typ, err := p.fetch(t.Context(), srv.URL+path); err == nil {
			t.Errorf("%s servie comme %s", path, typ)
		}
	}
	for _, raw := range []string{"ftp://exemple.fr/x.png", "file:///etc/hosts", "https://moi:secret@exemple.fr/x.png", "/relatif.png"} {
		if _, _, err := p.fetch(t.Context(), raw); err == nil {
			t.Errorf("%s acceptée", raw)
		}
	}
	// The address really contacted is checked: 127.0.0.1 is refused by the real rule, and a
	// redirect is checked again, here toward another port than the one allowed.
	if _, _, err := loopbackProxy(t, publicAddress).fetch(t.Context(), srv.URL+"/logo.png"); err == nil {
		t.Error("le proxy va chercher sur 127.0.0.1")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/logo.png", http.StatusFound)
	}))
	t.Cleanup(other.Close)
	port := netip.MustParseAddrPort(strings.TrimPrefix(other.URL, "http://")).Port()
	onlyOther := loopbackProxy(t, func(ap netip.AddrPort) bool { return ap.Port() == port })
	if _, _, err := onlyOther.fetch(t.Context(), other.URL+"/"); err == nil {
		t.Error("une redirection mène à une adresse refusée")
	}
}

func TestImageLimits(t *testing.T) {
	p := loopbackProxy(t, nil)
	now := time.Date(2026, 11, 8, 2, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return now }
	ctx := t.Context()
	// imagesPerSession at once: the next one waits for a slot.
	var releases []func()
	for range imagesPerSession {
		r, err := p.acquire(ctx, "A")
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, r)
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := p.acquire(short, "A"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("une septième image n'attend pas : %v", err)
	}
	if r, err := p.acquire(ctx, "B"); err != nil {
		t.Errorf("une autre session attend : %v", err)
	} else {
		r()
	}
	for _, r := range releases {
		r()
	}
	// imagesPerMinute in the minute, then 429; the next minute starts again.
	for i := 0; i < imagesPerMinute-imagesPerSession-1; i++ {
		r, err := p.acquire(ctx, "A")
		if err != nil {
			t.Fatalf("image %d : %v", i, err)
		}
		r()
	}
	if _, err := p.acquire(ctx, "A"); !errors.Is(err, errTooMany) {
		t.Errorf("au-delà de %d par minute : %v", imagesPerMinute, err)
	}
	now = now.Add(time.Minute)
	if r, err := p.acquire(ctx, "A"); err != nil {
		t.Errorf("minute suivante : %v", err)
	} else {
		r()
	}
}

func TestProxyRewrite(t *testing.T) {
	proxied := func(raw string) (string, bool) {
		u, err := url.Parse(strings.TrimSpace(raw))
		if strings.HasPrefix(raw, "//") || (err == nil && fetchable(u)) {
			return "/ng/image/X", true
		}
		return "", false
	}
	got := proxyBody(`<p style="background: url('https://a.fr/fond.jpg') no-repeat"><img src="https://a.fr/b.png" alt="b">`+
		`<img src="cid:logo@x"><img src="data:image/png;base64,AAAA"></p>`, proxied)
	for _, want := range []string{`style="background: url(&#34;/ng/image/X&#34;) no-repeat"`, `<img src="/ng/image/X" alt="b"/>`,
		`<img src="cid:logo@x"/>`, `<img src="data:image/png;base64,AAAA"/>`} {
		if !strings.Contains(got, want) {
			t.Errorf("manque %s dans %s", want, got)
		}
	}
	sheet := proxyCSS(`td{background-image:url(https://a.fr/x.gif)} .b{background:URL( "//cdn.a.fr/y.png" )} .c{background:url(data:image/gif;base64,R0)}`, proxied)
	if strings.Count(sheet, `url("/ng/image/X")`) != 2 || !strings.Contains(sheet, "url(data:image/gif;base64,R0)") {
		t.Errorf("feuille : %s", sheet)
	}
}

// With the proxy, the body shown with its images calls no remote address, and its CSP allows only
// the front. The image route serves what the body names, and nothing for another session.
func TestBodyThroughProxy(t *testing.T) {
	img := pngImage(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(img) }))
	t.Cleanup(upstream.Close)
	s, err := New(demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.images = loopbackProxy(t, nil)
	h := s.Handler()

	res, body := get(t, h, "/ng/d/2/m/7/msg/7/corps?images=1", nil)
	csp := res.Header.Get("Content-Security-Policy")
	if strings.Contains(csp, "https:") || !strings.Contains(csp, "img-src 'self' data:;") {
		t.Errorf("CSP : %s", csp)
	}
	if strings.Contains(body, "images.exemple.fr") || !strings.Contains(body, `src="/ng/image/`) {
		t.Errorf("corps : %s", body)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	sealed, _ := s.images.seal(sessionPrint(req), upstream.URL+"/logo.png")
	res, got := get(t, h, "/ng/image/"+sealed, nil)
	if res.StatusCode != http.StatusOK || got != string(img) || res.Header.Get("Content-Type") != "image/png" ||
		res.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "sandbox") ||
		res.Header.Get("Cache-Control") != "private, no-store" || res.Header.Get("Set-Cookie") != "" {
		t.Errorf("image servie : %d %v", res.StatusCode, res.Header)
	}
	other := httptest.NewRequest(http.MethodGet, "/", nil)
	other.AddCookie(&http.Cookie{Name: cookieSession, Value: sealedSession("une autre")})
	sealedOther, _ := s.images.seal(sessionPrint(other), upstream.URL+"/logo.png")
	if res, _ := get(t, h, "/ng/image/"+sealedOther, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("le scellé d'une autre session : %d", res.StatusCode)
	}
	if res, _ := get(t, h, "/ng/image/fabrique", nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("un scellé fabriqué : %d", res.StatusCode)
	}
}

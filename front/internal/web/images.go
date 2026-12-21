// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/fluid-ng/modules/front/internal/httpsec"
)

// The image proxy: a mail's remote images go through the front, which hides the reader's address
// from the sender. The design, its limits and the open relay it must not become are in
// docs/proxy-images.md.

const (
	maxImage         = 5 << 20 // bytes
	maxImageURL      = 2048
	imagesPerSession = 6 // at once; the others wait their turn
	imagesAtOnce     = 64
	imagesPerMinute  = 300
	maxImageSessions = 10_000
)

var (
	errImage    = errors.New("image refused")
	errTooMany  = errors.New("too many images")
	imageAccept = "image/avif,image/webp,image/png,image/jpeg,image/gif"
)

type imageProxy struct {
	aead   cipher.AEAD
	client *http.Client
	global chan struct{}
	now    func() time.Time

	mu       sync.Mutex
	sessions map[string]*imageSession
}

type imageSession struct {
	slots chan struct{}
	start time.Time // of the current minute
	count int       // images asked in it
	users int       // requests holding or waiting for a slot
}

// newImageProxy builds the proxy. allow says which address and port the front may connect to:
// publicAddress, except in tests. The sealing key is drawn at random: a restart only asks the next
// body for new addresses.
func newImageProxy(allow func(netip.AddrPort) bool) (*imageProxy, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// The check is made on the address really contacted, after resolution: a name that resolves
	// inside, or changes its answer between two requests, is refused all the same.
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !allow(ap) {
			return errImage
		}
		return nil
	}}
	transport := &http.Transport{
		Proxy:                 nil, // HTTP_PROXY must not send the requests elsewhere
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		DisableCompression:    true, // images are compressed already: a gzip bomb has nothing to gain
		MaxIdleConns:          32,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 3 || !fetchable(r.URL) {
				return errImage
			}
			r.Header.Del("Referer") // Go adds the previous address, often with the recipient's token
			return nil
		}}
	return &imageProxy{aead: aead, client: client, global: make(chan struct{}, imagesAtOnce), now: time.Now,
		sessions: map[string]*imageSession{}}, nil
}

// publicAddress says whether the front may fetch an image there: an address of the Internet, on
// port 80 or 443.
func publicAddress(ap netip.AddrPort) bool {
	return (ap.Port() == 80 || ap.Port() == 443) && internetAddress(ap.Addr())
}

// fetchable: an http(s) address with a host, and no user name or password in it.
func fetchable(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// sessionPrint is what a sealed address is bound to: the print of the session cookie. The account
// shown comes from a cookie the browser writes, and the image route does not ask Zimbra: the
// session is what an attacker does not have. The demo has none.
func sessionPrint(r *http.Request) []byte {
	v := ""
	if c, err := r.Cookie(cookieSession); err == nil {
		v = c.Value
	}
	h := sha256.Sum256([]byte("fluid-ng image\x00" + v))
	return h[:]
}

func (p *imageProxy) seal(session []byte, raw string) (string, bool) {
	if len(raw) > maxImageURL {
		return "", false
	}
	nonce := make([]byte, p.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", false
	}
	return base64.RawURLEncoding.EncodeToString(p.aead.Seal(nonce, nonce, []byte(raw), session)), true
}

func (p *imageProxy) open(session []byte, sealed string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(b) < p.aead.NonceSize() {
		return "", errImage
	}
	plain, err := p.aead.Open(nil, b[:p.aead.NonceSize()], b[p.aead.NonceSize():], session)
	if err != nil {
		return "", errImage
	}
	return string(plain), nil
}

// acquire takes a slot for one image of a session: imagesPerSession at once, imagesAtOnce for the
// whole front, the others waiting their turn as long as their request does; past imagesPerMinute
// in the minute, errTooMany.
func (p *imageProxy) acquire(ctx context.Context, session string) (func(), error) {
	p.mu.Lock()
	now := p.now()
	u := p.sessions[session]
	if u == nil {
		if len(p.sessions) >= maxImageSessions {
			for k, o := range p.sessions {
				if o.users == 0 && now.Sub(o.start) >= time.Minute {
					delete(p.sessions, k)
				}
			}
		}
		u = &imageSession{slots: make(chan struct{}, imagesPerSession), start: now}
		p.sessions[session] = u
	}
	if now.Sub(u.start) >= time.Minute {
		u.start, u.count = now, 0
	}
	if u.count >= imagesPerMinute {
		p.mu.Unlock()
		return nil, errTooMany
	}
	u.count++
	u.users++
	p.mu.Unlock()
	leave := func() {
		p.mu.Lock()
		u.users--
		p.mu.Unlock()
	}
	select {
	case u.slots <- struct{}{}:
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
	select {
	case p.global <- struct{}{}:
	case <-ctx.Done():
		<-u.slots
		leave()
		return nil, ctx.Err()
	}
	return func() { <-p.global; <-u.slots; leave() }, nil
}

// fetch gets an image: status 200, at most maxImage bytes, a type recognized from its bytes.
func (p *imageProxy) fetch(ctx context.Context, raw string) ([]byte, string, error) {
	u, err := url.Parse(raw)
	if err != nil || !fetchable(u) {
		return nil, "", errImage
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", errImage
	}
	req.Header.Set("User-Agent", "fluid-ng-front")
	req.Header.Set("Accept", imageAccept)
	res, err := httpsec.Do(p.client, req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address: it often names the recipient
		}
		return nil, "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > maxImage {
		return nil, "", errImage
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxImage+1))
	if err != nil {
		return nil, "", err
	}
	typ := imageType(body)
	if len(body) > maxImage || typ == "" {
		return nil, "", errImage
	}
	return body, typ, nil
}

// imageType recognizes a raster image from its bytes, whatever the header says. Never SVG: served
// from the front's origin and opened alone, it would run its scripts there.
func imageType(b []byte) string {
	if len(b) >= 12 && string(b[4:8]) == "ftyp" && (string(b[8:12]) == "avif" || string(b[8:12]) == "avis") {
		return "image/avif"
	}
	switch t := http.DetectContentType(b); t {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return t
	}
	return ""
}

// image serves a remote image through the proxy. Any failure is a 404 without a body: the sender's
// status and headers stay out.
func (s *Server) image(w http.ResponseWriter, r *http.Request) {
	p := s.images
	if p == nil {
		http.NotFound(w, r)
		return
	}
	session := sessionPrint(r)
	raw, err := p.open(session, r.PathValue("scelle"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	release, err := p.acquire(r.Context(), string(session))
	if err != nil {
		if errors.Is(err, errTooMany) {
			w.WriteHeader(http.StatusTooManyRequests)
		}
		return
	}
	defer release()
	body, typ, err := p.fetch(r.Context(), raw)
	if err != nil {
		host := ""
		if u, e := url.Parse(raw); e == nil {
			host = u.Hostname()
		}
		s.log.Info("remote image not served", "host", host, "err", err)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", typ)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "private, no-store") // nothing of the mail stays behind after logout
	_, _ = w.Write(body)
}

// UseImageProxy sends the remote images of mails through the front (docs/proxy-images.md).
func (s *Server) UseImageProxy() error {
	p, err := newImageProxy(publicAddress)
	if err != nil {
		return err
	}
	s.images = p
	return nil
}

// proxied gives, for a request's session, the address on the front of a remote image; false for
// what the proxy does not take (cid:, data:, a relative address).
func (s *Server) proxied(r *http.Request) func(string) (string, bool) {
	session := sessionPrint(r)
	return func(raw string) (string, bool) {
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "//") {
			raw = "https:" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || !fetchable(u) {
			return "", false
		}
		sealed, ok := s.images.seal(session, raw)
		if !ok {
			return "", false
		}
		return s.prefix + "/image/" + sealed, true
	}
}

// cssURL is a url() of CSS. ruleSafe and the style policy refuse the backslash: no escape to read.
var cssURL = regexp.MustCompile(`(?i)url\(\s*['"]?\s*([^'"()\s]+)\s*['"]?\s*\)`)

// proxyCSS sends the url() of a stylesheet or of a style attribute through the proxy. What it
// cannot rewrite stays, and the body's CSP will load nothing from it.
func proxyCSS(text string, proxied func(string) (string, bool)) string {
	return cssURL.ReplaceAllStringFunc(text, func(m string) string {
		if p, ok := proxied(cssURL.FindStringSubmatch(m)[1]); ok {
			return `url("` + p + `")`
		}
		return m
	})
}

// proxyBody sends the remote images of a sanitized body through the proxy: src of the images, and
// url() of the style attributes.
func proxyBody(propre string, proxied func(string) (string, bool)) string {
	body := parseBody(propre)
	if body == nil {
		return propre
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			for i, a := range n.Attr {
				switch {
				case a.Key == "src" && n.DataAtom == atom.Img:
					if p, ok := proxied(a.Val); ok {
						n.Attr[i].Val = p
					}
				case a.Key == "style":
					n.Attr[i].Val = proxyCSS(a.Val, proxied)
				}
			}
		}
		for e := n.FirstChild; e != nil; e = e.NextSibling {
			walk(e)
		}
	}
	walk(body)
	out, err := renderChildren(body)
	if err != nil {
		return propre
	}
	return out
}

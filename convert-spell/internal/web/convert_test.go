// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// falseConvert plays fluid-ng-convert on a Unix socket: it answers what answer says, and keeps what
// it was sent.
type falseConvert struct {
	socket string
	mu     sync.Mutex
	calls  []*http.Request
	bodies [][]byte
	answer func(w http.ResponseWriter)
}

func newFalseConvert(t *testing.T) *falseConvert {
	t.Helper()
	// A short directory: a socket's path is bound to about a hundred bytes.
	dir, err := os.MkdirTemp("", "cv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &falseConvert{socket: filepath.Join(dir, "c.sock")}
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	f.answer = func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/pdf")
		io.WriteString(w, "%PDF-1.4\n% aperçu\n")
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls, f.bodies = append(f.calls, r), append(f.bodies, body)
		answer := f.answer
		f.mu.Unlock()
		answer(w)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return f
}

func (f *falseConvert) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// serverConvert is serverAccount with fluid-ng-convert behind socket, and no Document Server.
func serverConvert(t *testing.T, socket string, store func(*demo.Store) mail.Store) (*demo.Store, http.Handler, *Server) {
	t.Helper()
	account := demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	var st mail.Store = account
	if store != nil {
		st = store(account)
	}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseConvert(socket, DefaultConvertMax); err != nil {
		t.Fatal(err)
	}
	return account, s.Handler(), s
}

const docxPreview = "/ng/d/2/m/4/msg/42/pj/2/apercu"

// Without Document Server, an office attachment opens in the viewer as the PDF fluid-ng-convert makes;
// without either, it has no preview link.
func TestConvertPreview(t *testing.T) {
	f := newFalseConvert(t)
	account, h, _ := serverConvert(t, f.socket, nil)
	_, page := get(t, h, "/ng/d/2/m/4", nil)
	if !strings.Contains(page, `href="`+docxPreview+`" target="_blank" rel="noopener" data-visionneuse="bureau"`) {
		t.Errorf("lien d'aperçu absent : %.300q", page)
	}
	if _, plain := get(t, server(t), "/ng/d/2/m/4", nil); strings.Contains(plain, "/apercu") {
		t.Error("sans Document Server ni fluid-ng-convert, pas d'aperçu")
	}
	res, body := get(t, h, docxPreview, nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(body, "%PDF-") ||
		!strings.Contains(res.Header.Get("Content-Disposition"), `filename=contrat-prestation-v2.pdf`) ||
		!strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Fatalf("aperçu : code %d, %v, %.80q", res.StatusCode, res.Header, body)
	}
	// What fluid-ng-convert gets: the raw bytes, and a neutral name that keeps the extension.
	blob, err := account.AttachmentBlob(t.Context(), "42", "2")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(blob.Body)
	if f.count() != 1 || f.calls[0].Method != http.MethodPost || f.calls[0].URL.Path != "/pdf" ||
		f.calls[0].Header.Get("X-Filename") != "document.docx" || string(f.bodies[0]) != string(raw) || len(raw) == 0 {
		t.Errorf("requête : %d appel(s), %+v", f.count(), f.calls)
	}
	// The viewer asks, then its frame loads: the second request finds the PDF kept.
	if res, _ = get(t, h, docxPreview, nil); res.StatusCode != http.StatusOK || f.count() != 1 {
		t.Errorf("seconde demande : code %d, %d conversion(s)", res.StatusCode, f.count())
	}
	// Neither another attachment nor a part that is not there.
	for _, u := range []string{"/ng/d/2/m/2/msg/2/pj/2/apercu", "/ng/d/2/m/4/msg/42/pj/9/apercu"} {
		if res, _ := get(t, h, u, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s : code %d", u, res.StatusCode)
		}
	}
	if f.count() != 1 {
		t.Errorf("%d conversion(s)", f.count())
	}
}

// The office formats fluid-ng-convert takes, whatever the case of the extension; nothing else.
func TestConvertible(t *testing.T) {
	f := newFalseConvert(t)
	_, _, s := serverConvert(t, f.socket, nil)
	for name, want := range map[string]bool{"rapport.docx": true, "RAPPORT.DOCX": true, "budget.Ods": true, "notes.odp": true,
		"archive.zip": false, "note.txt": false, "docx": false, "rapport.docx.exe": false} {
		if got := s.previewOffice(name); got != want {
			t.Errorf("%s : %v", name, got)
		}
	}
}

// What fluid-ng-convert refuses comes back in words the viewer shows, with its code.
func TestConvertRefusals(t *testing.T) {
	f := newFalseConvert(t)
	for _, c := range []struct {
		code      int
		retry     string
		body      string
		want      int
		wantRetry string
		words     string
	}{
		{http.StatusRequestEntityTooLarge, "", "", http.StatusRequestEntityTooLarge, "", "trop gros pour un aperçu"},
		{http.StatusUnsupportedMediaType, "", "", http.StatusUnsupportedMediaType, "", "n’a pas d’aperçu"},
		{http.StatusServiceUnavailable, "7", "", http.StatusServiceUnavailable, "7", "réessayez dans un moment"},
		{http.StatusServiceUnavailable, "99999", "", http.StatusServiceUnavailable, "", "réessayez dans un moment"},
		{http.StatusServiceUnavailable, "bientôt", "", http.StatusServiceUnavailable, "", "réessayez dans un moment"},
		{http.StatusGatewayTimeout, "", "", http.StatusGatewayTimeout, "", "a pris trop de temps"},
		{http.StatusBadGateway, "", "", http.StatusBadGateway, "", "n’a pas pu être préparé"},
		{http.StatusInternalServerError, "", "", http.StatusBadGateway, "", "n’a pas pu être préparé"},
		{http.StatusBadRequest, "", "", http.StatusBadGateway, "", "n’a pas pu être préparé"},
		{http.StatusOK, "", "<html>pas un PDF</html>", http.StatusBadGateway, "", "n’a pas pu être préparé"},
	} {
		f.mu.Lock()
		f.answer = func(w http.ResponseWriter) {
			if c.retry != "" {
				w.Header().Set("Retry-After", c.retry)
			}
			w.WriteHeader(c.code)
			io.WriteString(w, c.body+"texte du service, jamais montré")
		}
		f.mu.Unlock()
		_, h, _ := serverConvert(t, f.socket, nil)
		res, body := get(t, h, docxPreview, nil)
		// No Retry-After at all, rather than an empty one, when there is nothing to say.
		if _, has := res.Header["Retry-After"]; has != (c.wantRetry != "") {
			t.Errorf("%d %q : Retry-After %v", c.code, c.retry, res.Header["Retry-After"])
		}
		if res.StatusCode != c.want || res.Header.Get("Retry-After") != c.wantRetry || !strings.Contains(body, c.words) ||
			!strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") || strings.Contains(body, "jamais montré") {
			t.Errorf("%d %q : code %d, Retry-After %q, %q", c.code, c.retry, res.StatusCode, res.Header.Get("Retry-After"), body)
		}
		// A failure is not kept: the next request asks again.
		before := f.count()
		if get(t, h, docxPreview, nil); f.count() != before+1 {
			t.Errorf("%d : l'échec ne doit pas rester", c.code)
		}
	}
}

// A service that does not answer is « indisponible »; a document goes to it as it comes, and stops
// at its bound: fluid-ng-convert never gets more than it takes.
func TestConvertUnreachableAndTooBig(t *testing.T) {
	_, h, _ := serverConvert(t, filepath.Join(os.TempDir(), "absent-fluid-ng-convert.sock"), nil)
	if res, body := get(t, h, docxPreview, nil); res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "Aperçu indisponible") {
		t.Errorf("injoignable : code %d, %q", res.StatusCode, body)
	}
	f := newFalseConvert(t)
	_, h, _ = serverConvert(t, f.socket, func(s *demo.Store) mail.Store { return sizedAttachment{s, maxConvertInput + 1} })
	if res, body := get(t, h, docxPreview, nil); res.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, "trop gros") {
		t.Errorf("trop gros : code %d, %q", res.StatusCode, body)
	}
	waitFor(t, func() bool { return f.count() == 1 })
	f.mu.Lock()
	if n := len(f.bodies[0]); n > maxConvertInput || n < maxConvertInput/2 {
		t.Errorf("fluid-ng-convert a reçu %d octets", n)
	}
	f.mu.Unlock()
	// Its bound itself goes through.
	_, h, _ = serverConvert(t, f.socket, func(s *demo.Store) mail.Store { return sizedAttachment{s, maxConvertInput} })
	if res, _ := get(t, h, docxPreview, nil); res.StatusCode != http.StatusOK {
		t.Errorf("%d octets : code %d", maxConvertInput, res.StatusCode)
	}
	// A service that reads the document and falls without a word: it may come back.
	f.mu.Lock()
	f.answer = func(w http.ResponseWriter) {
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			c.Close()
		}
	}
	f.mu.Unlock()
	_, h, _ = serverConvert(t, f.socket, nil)
	if res, body := get(t, h, docxPreview, nil); res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "Aperçu indisponible") {
		t.Errorf("tombé : code %d, %q", res.StatusCode, body)
	}
}

// An attachment Zimbra does not give whole is not « trop gros » nor « indisponible »: the preview
// failed.
func TestConvertBrokenAttachment(t *testing.T) {
	f := newFalseConvert(t)
	_, h, _ := serverConvert(t, f.socket, func(s *demo.Store) mail.Store { return brokenAttachment{s} })
	if res, body := get(t, h, docxPreview, nil); res.StatusCode != http.StatusBadGateway || !strings.Contains(body, "n’a pas pu être préparé") {
		t.Errorf("code %d, %q", res.StatusCode, body)
	}
}

type brokenAttachment struct{ *demo.Store }

func (brokenAttachment) AttachmentBlob(context.Context, string, string) (*mail.AttachmentBlob, error) {
	return &mail.AttachmentBlob{Name: "coupé.docx", Body: io.NopCloser(io.MultiReader(strings.NewReader("PK\x03\x04"), iotest.ErrReader(errors.New("connexion coupée"))))}, nil
}

// Conversions in flight are bounded, for the whole front and for each account, before the attachment
// is read: past the bound, « réessayez dans un moment », and the places come back when they end.
func TestConvertBounds(t *testing.T) {
	f := newFalseConvert(t)
	gate, peak := f.hold()
	var accounts, blobs atomic.Int64
	_, h, s := serverConvert(t, f.socket, func(st *demo.Store) mail.Store { return eachOwnAccount{st, &accounts, &blobs} })
	if err := s.UseConvert(f.socket, 3); err != nil {
		t.Fatal(err)
	}
	codes := make(chan int, 3)
	for range 3 {
		go func() { res, _ := get(t, h, docxPreview, nil); codes <- res.StatusCode }()
	}
	waitFor(t, func() bool { return f.count() == 3 })
	res, body := get(t, h, docxPreview, nil)
	if res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Retry-After") != convertBusyRetry || !strings.Contains(body, "réessayez dans un moment") {
		t.Errorf("la quatrième : code %d, Retry-After %q, %q", res.StatusCode, res.Header.Get("Retry-After"), body)
	}
	if blobs.Load() != 3 || f.count() != 3 {
		t.Errorf("la quatrième ne lit rien : %d pièce(s) lue(s), %d conversion(s)", blobs.Load(), f.count())
	}
	close(gate)
	for range 3 {
		if c := <-codes; c != http.StatusOK {
			t.Errorf("code %d", c)
		}
	}
	if peak.Load() != 3 {
		t.Errorf("%d conversions à la fois", peak.Load())
	}
	// The places came back.
	for range 4 {
		if res, _ := get(t, h, docxPreview, nil); res.StatusCode != http.StatusOK {
			t.Errorf("ensuite : code %d", res.StatusCode)
		}
	}
	// Each account its own conversion: a PDF kept never goes to another account.
	if f.count() != 7 {
		t.Errorf("%d conversions pour 7 comptes", f.count())
	}
	if s.converting.total != 0 || len(s.converting.accounts) != 0 {
		t.Errorf("rien en cours : %d, %v", s.converting.total, s.converting.accounts)
	}

	// One account: two at once, whatever the front's bound.
	f = newFalseConvert(t)
	gate, _ = f.hold()
	_, h, _ = serverConvert(t, f.socket, nil)
	for range 2 {
		go func() { res, _ := get(t, h, docxPreview, nil); codes <- res.StatusCode }()
	}
	waitFor(t, func() bool { return f.count() == 2 })
	if res, _ := get(t, h, "/ng/d/2/m/4/msg/42/pj/2/apercu", nil); res.StatusCode != http.StatusServiceUnavailable || f.count() != 2 {
		t.Errorf("la troisième du compte : code %d, %d conversion(s)", res.StatusCode, f.count())
	}
	close(gate)
	for range 2 {
		if c := <-codes; c != http.StatusOK {
			t.Errorf("code %d", c)
		}
	}
	if err := s.UseConvert(f.socket, 0); err == nil {
		t.Error("au moins une conversion")
	}
	if err := s.UseConvert(f.socket, 65); err == nil {
		t.Error("64 au plus")
	}
}

// hold makes fluid-ng-convert wait until gate is closed, and counts the conversions at once.
func (f *falseConvert) hold() (gate chan struct{}, peak *atomic.Int64) {
	gate, peak = make(chan struct{}), new(atomic.Int64)
	var now atomic.Int64
	f.mu.Lock()
	f.answer = func(w http.ResponseWriter) {
		n := now.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		<-gate
		now.Add(-1)
		w.Header().Set("Content-Type", "application/pdf")
		io.WriteString(w, "%PDF-1.4\n")
	}
	f.mu.Unlock()
	return gate, peak
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("rien ne vient")
		}
	}
}

// eachOwnAccount is the demo where each request is another account's; the attachments read are
// counted.
type eachOwnAccount struct {
	*demo.Store
	n, blobs *atomic.Int64
}

func (e eachOwnAccount) Identity(ctx context.Context) (mail.Identity, error) {
	me, err := e.Store.Identity(ctx)
	me.Account = fmt.Sprintf("compte-%d@exemple.fr", e.n.Add(1))
	return me, err
}

func (e eachOwnAccount) AttachmentBlob(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	e.blobs.Add(1)
	return e.Store.AttachmentBlob(ctx, msg, part)
}

// sizedAttachment is the demo whose attachments are size bytes.
type sizedAttachment struct {
	*demo.Store
	size int64
}

func (s sizedAttachment) AttachmentBlob(context.Context, string, string) (*mail.AttachmentBlob, error) {
	return &mail.AttachmentBlob{Name: "gros.docx", Type: "application/octet-stream",
		Body: io.NopCloser(io.LimitReader(zeros{}, s.size))}, nil
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// The PDFs are kept a moment, within a bound: the oldest leave first, one too big is not kept.
func TestPreviewCache(t *testing.T) {
	c := &previewCache{items: map[string]previewItem{}}
	t0 := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	c.put("a", []byte("A"), t0)
	if pdf, ok := c.get("a", t0.Add(previewKept-time.Second)); !ok || string(pdf) != "A" {
		t.Error("gardé un moment")
	}
	if _, ok := c.get("a", t0.Add(previewKept)); ok || c.bytes != 0 {
		t.Errorf("puis oublié : %d octets", c.bytes)
	}
	quarter := previewsBytes / 4
	for i, k := range []string{"1", "2", "3", "4"} {
		c.put(k, make([]byte, quarter), t0.Add(time.Duration(i)*time.Second))
	}
	c.put("5", make([]byte, 10), t0.Add(5*time.Second))
	if _, ok := c.get("1", t0.Add(6*time.Second)); ok {
		t.Error("le plus ancien part pour faire de la place")
	}
	if _, ok := c.get("2", t0.Add(6*time.Second)); !ok || c.bytes != 3*quarter+10 {
		t.Errorf("les autres restent : %d octets", c.bytes)
	}
	c.put("2", []byte("B"), t0.Add(7*time.Second))
	if pdf, _ := c.get("2", t0.Add(7*time.Second)); string(pdf) != "B" || c.bytes != 2*quarter+11 {
		t.Errorf("remplacé : %d octets", c.bytes)
	}
	// The biggest PDF fluid-ng-convert may give is kept: the frame's request does not convert it again.
	c.put("gros", make([]byte, maxConvertOutput), t0.Add(8*time.Second))
	if _, ok := c.get("gros", t0.Add(8*time.Second)); !ok || c.bytes > previewsBytes {
		t.Errorf("le plus gros PDF : %d octets", c.bytes)
	}
	c.put("trop", make([]byte, previewsBytes+1), t0.Add(9*time.Second))
	if _, ok := c.get("trop", t0.Add(9*time.Second)); ok {
		t.Error("plus que tout le cache")
	}
}

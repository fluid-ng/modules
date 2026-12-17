// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// exportVia is the demo, whose export asks a real Zimbra client.
type exportVia struct {
	*demo.Store
	z *zimbra.Store
}

func (s exportVia) ExportArchive(ctx context.Context, e mail.ArchiveExport) (*mail.AttachmentBlob, error) {
	return s.z.ExportArchive(ctx, e)
}

// Zimbra breaks the connection of an export: the log says where the front went, the path without
// the search the user typed.
func TestExportFailureKeepsTheSearchOutOfTheLog(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			c.Close()
		}
	}))
	defer broken.Close()
	var journal bytes.Buffer
	st := exportVia{demo.New(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)), zimbra.New(zimbra.NewClient(broken.URL))}
	s, err := New(st, "/ng", slog.New(slog.NewTextHandler(&journal, nil)))
	if err != nil {
		t.Fatal(err)
	}
	q := withKinds(url.Values{"requete": {"from:temoin-secret"}}, "message,conversation")
	res, _ := get(t, s.Handler(), "/ng/reglages/archive/exporter?"+q.Encode(), nil)
	line := journal.String()
	if res.StatusCode != http.StatusInternalServerError || !strings.Contains(line, "msg=request") ||
		!strings.Contains(line, broken.URL+"/service/home/~/?-") || strings.Contains(line, "temoin-secret") {
		t.Errorf("%d\n%s", res.StatusCode, line)
	}
}

// Document Server's link breaks while the front fetches the edited document: the log keeps the
// link without its signature.
func TestOfficeFailureKeepsTheSignedLinkOutOfTheLog(t *testing.T) {
	o := openInEditor(t)
	w := o.call(office.StatusReady, o.server.URL+"/cache/files/coupe?md5=temoin-signature&expires=1893456000&filename=output.docx")
	line := o.journal.String()
	if w.Code != http.StatusInternalServerError || !strings.Contains(line, "office: version not saved") ||
		!strings.Contains(line, o.server.URL+"/cache/files/coupe?-") || strings.Contains(line, "temoin-signature") {
		t.Errorf("%d\n%s", w.Code, line)
	}
}

// What a kept version and a refused report leave in the log: the file, the version, the status and
// a short reason, so that the save can be followed; never the file's name, an address, the account
// nor the key.
func TestOfficeJournalLines(t *testing.T) {
	o := openInEditor(t)
	output := o.server.URL + "/cache/files/output.docx"
	lines := func() []string {
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(o.journal.String()), "\n") {
			if _, rest, ok := strings.Cut(l, " "); ok && strings.HasPrefix(l, "time=") {
				out = append(out, rest)
			} else if l != "" {
				out = append(out, l)
			}
		}
		o.journal.Reset()
		return out
	}
	lines()
	check := func(what string, want ...string) {
		t.Helper()
		if got := lines(); !slices.Equal(got, want) {
			t.Errorf("%s :\n%q\nau lieu de\n%q", what, got, want)
		}
	}
	post := func(target string, body io.Reader) {
		t.Helper()
		o.h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, target, body))
	}
	o.call(office.StatusReady, output)
	check("status 2", `level=INFO msg="office: version saved" file=f3 version=2 status=2`)
	o.call(office.StatusForceSave, output)
	check("status 6", `level=INFO msg="office: version saved" file=f3 version=3 status=6`)

	o.callWith([]byte("not the shared secret, but long!"), o.key, office.StatusReady, output)
	check("autre secret", `level=WARN msg="office: callback refused" reason=token suppressed=0 file=f3`)
	o.callWith(testOfficeSecret, "another-key", office.StatusReady, output)
	check("autre clé", `level=WARN msg="office: callback refused" reason=key suppressed=0 file=f3 status=2`)
	post("/ng/office/callback/pas-un-sceau", strings.NewReader("{}"))
	check("adresse sans sceau", `level=WARN msg="office: callback refused" reason=access suppressed=0`)
	post(o.report, iotest.ErrReader(errors.New("coupé")))
	check("corps illisible", `level=WARN msg="office: callback refused" reason=read suppressed=0 file=f3`)
	for range maxOfficeCallbacks {
		o.front.callbacks.take("")
	}
	o.call(office.StatusReady, output)
	check("trop de rapports", `level=WARN msg="office: callback refused" reason=busy suppressed=0 file=f3`)
	if o.version() != 3 {
		t.Errorf("un refus a gardé une version : %d", o.version())
	}
}

// lockedJournal is a log the window's end writes from its own goroutine.
type lockedJournal struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (j *lockedJournal) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.b.Write(p)
}

// lines are the log's lines without their time.
func (j *lockedJournal) lines() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(j.b.String()), "\n") {
		if _, rest, ok := strings.Cut(l, " "); ok && strings.HasPrefix(l, "time=") {
			out = append(out, rest)
		}
	}
	return out
}

// A burst of refused reports leaves one line, then their number at the window's end: anyone can
// send them, before any proof of origin, and journald's limit would drop the service's other lines.
func TestOfficeRefusalsQuiet(t *testing.T) {
	o := openInEditor(t)
	j := &lockedJournal{}
	q := newQuietLog(slog.New(slog.NewTextHandler(j, nil)), "office: callback refused", time.Now)
	q.window = 400 * time.Millisecond
	o.front.refused = q
	forged := func() {
		o.h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/ng/office/callback/pas-un-sceau", strings.NewReader("{}")))
	}
	wait := func(n int) []string {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if l := j.lines(); len(l) >= n {
				return l
			}
		}
		return j.lines()
	}
	start := time.Now()
	for range 1000 {
		forged()
	}
	o.callWith([]byte("not the shared secret, but long!"), o.key, office.StatusReady, "")
	if time.Since(start) > q.window/2 {
		t.Skip("rafale trop lente pour la fenêtre de l'essai")
	}
	burst := []string{`level=WARN msg="office: callback refused" reason=access suppressed=0`,
		`level=WARN msg="office: callback refused" reason=token suppressed=0 file=f3`}
	if l := j.lines(); !slices.Equal(l, burst) {
		t.Fatalf("pendant la rafale :\n%q", l)
	}
	after := append(burst, `level=WARN msg="office: callback refused" reason=access suppressed=999`)
	if l := wait(3); !slices.Equal(l, after) {
		t.Fatalf("à la fin de la fenêtre :\n%q", l)
	}
	// That line opened the next window: a refusal within it is counted, then written at its end.
	forged()
	if l := j.lines(); len(l) != 3 {
		t.Fatalf("dans la fenêtre suivante :\n%q", l)
	}
	if l := wait(4); !slices.Equal(l, append(after, `level=WARN msg="office: callback refused" reason=access suppressed=1`)) {
		t.Fatalf("fin de la fenêtre suivante :\n%q", l)
	}
	// A quiet window ends without a line; the next refusal is written at once.
	time.Sleep(q.window + 100*time.Millisecond)
	if l := j.lines(); len(l) != 4 {
		t.Fatalf("fenêtre calme :\n%q", l)
	}
	forged()
	if l := j.lines(); len(l) != 5 || l[4] != `level=WARN msg="office: callback refused" reason=access suppressed=0` {
		t.Fatalf("après le calme :\n%q", l)
	}
}

// A window whose end comes before its timer: the next refusal carries the count.
func TestQuietLogCarriesTheCount(t *testing.T) {
	j := &lockedJournal{}
	now := time.Date(2026, 11, 9, 23, 0, 0, 0, time.UTC)
	q := newQuietLog(slog.New(slog.NewTextHandler(j, nil)), "office: callback refused", func() time.Time { return now })
	q.window = time.Hour // the timer does not come within the test
	for range 3 {
		q.refuse("token", "file", "f3")
	}
	late := q.reasons["token"]
	now = now.Add(time.Hour)
	q.refuse("token", "file", "f4")
	q.end("token", late) // its timer, after the refusal that wrote its count
	want := []string{`level=WARN msg="office: callback refused" reason=token suppressed=0 file=f3`,
		`level=WARN msg="office: callback refused" reason=token suppressed=2 file=f4`}
	if l := j.lines(); !slices.Equal(l, want) {
		t.Errorf("%q", l)
	}
}

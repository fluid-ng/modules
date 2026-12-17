package web

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// scriptedStore answers WaitForChange from a list, then waits for the end of the request.
type scriptedStore struct {
	*demo.Store
	answers  []error
	changes  []bool
	gives    string // session handed out
	received string // session asked for
}

func (s *scriptedStore) WaitForChange(ctx context.Context, state *mail.WaitState) (bool, error) {
	s.received = state.Session
	state.Session = s.gives
	if len(s.changes) == 0 {
		<-ctx.Done()
		return false, ctx.Err()
	}
	changed, err := s.changes[0], s.answers[0]
	s.changes, s.answers = s.changes[1:], s.answers[1:]
	return changed, err
}

func readEvents(t *testing.T, store mail.Store, want int) (string, *http.Response) {
	return readEventsFrom(t, store, "/ng/evenements", want)
}

func readEventsFrom(t *testing.T, store mail.Store, path string, want int) (string, *http.Response) {
	return readEventsAt(t, store, path, want, 0)
}

func readEventsAt(t *testing.T, store mail.Store, path string, want int, pace time.Duration) (string, *http.Response) {
	t.Helper()
	s, err := New(store, "/ng", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.eventPace = pace
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got strings.Builder
	lines := bufio.NewScanner(res.Body)
	for seen := 0; seen < want && lines.Scan(); {
		if lines.Text() == "" {
			seen++
		}
		got.WriteString(lines.Text() + "\n")
	}
	return got.String(), res
}

func TestEventsReportChanges(t *testing.T) {
	store := &scriptedStore{Store: demo.New(time.Now()), changes: []bool{false, true}, answers: []error{nil, nil}}
	got, res := readEvents(t, store, 3)
	if res.Header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("%v", res.Header)
	}
	if !strings.Contains(got, ": still here") || !strings.Contains(got, "event: change") {
		t.Errorf("%q", got)
	}
}

// Zimbra answers at once when sessions push each other out: the loop must not follow it.
func TestEventsKeepTheirPace(t *testing.T) {
	store := &scriptedStore{Store: demo.New(time.Now()), changes: []bool{true, true, true}, answers: []error{nil, nil, nil}}
	start := time.Now()
	got, _ := readEventsAt(t, store, "/ng/evenements", 4, 100*time.Millisecond)
	if took := time.Since(start); took < 200*time.Millisecond {
		t.Errorf("three immediate answers in %v: %q", took, got)
	}
}

func TestEventsReuseTheServerSession(t *testing.T) {
	store := &scriptedStore{Store: demo.New(time.Now()), changes: []bool{false}, answers: []error{nil}, gives: "77"}
	got, _ := readEventsFrom(t, store, "/ng/evenements", 3)
	if !strings.Contains(got, "event: session\ndata: 77") {
		t.Errorf("the browser must learn the session: %q", got)
	}
	store = &scriptedStore{Store: demo.New(time.Now()), changes: []bool{false}, answers: []error{nil}, gives: "77"}
	got, _ = readEventsFrom(t, store, "/ng/evenements?session=77", 2)
	if store.received != "77" || strings.Contains(got, "event: session") {
		t.Errorf("received %q, stream %q", store.received, got)
	}
	store = &scriptedStore{Store: demo.New(time.Now()), changes: []bool{false}, answers: []error{nil}}
	readEventsFrom(t, store, "/ng/evenements?session=a%22b", 2)
	if store.received != "" {
		t.Errorf("a malformed session must be ignored: %q", store.received)
	}
}

func TestEventsEndWithTheSession(t *testing.T) {
	store := &scriptedStore{Store: demo.New(time.Now()), changes: []bool{false}, answers: []error{mail.ErrSession}}
	if got, _ := readEvents(t, store, 2); !strings.Contains(got, "event: end") {
		t.Errorf("%q", got)
	}
}

func TestFilesState(t *testing.T) {
	_, h := serverAccount(t)
	res, body := get(t, h, "/ng/fichiers/d/16/etat?ouvert=f1&ver=3", nil)
	if res.StatusCode != http.StatusOK || res.Header.Get("HX-Trigger") != "" || !strings.Contains(body, `hx-swap-oob="innerHTML"`) {
		t.Errorf("up to date: %d %v", res.StatusCode, res.Header)
	}
	if !strings.Contains(body, `class="ligne sel"`) {
		t.Error("the open file keeps its highlight")
	}
	if res, _ = get(t, h, "/ng/fichiers/d/16/etat?ouvert=f1&ver=2", nil); res.Header.Get("HX-Trigger") != "fiche-changee" {
		t.Errorf("a new version must reload the file: %v", res.Header)
	}
	if res, _ = get(t, h, "/ng/fichiers/d/16/etat?ouvert=inconnu&ver=1", nil); res.StatusCode != http.StatusOK {
		t.Errorf("a file that left: %d", res.StatusCode)
	}
}

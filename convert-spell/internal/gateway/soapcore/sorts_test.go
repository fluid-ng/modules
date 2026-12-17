// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// phase sets the bounds of a phase for one test.
func phase(t *testing.T, d time.Duration, parallel int) {
	t.Helper()
	oldTime, oldParallel := headerTime, headerParallel
	headerTime, headerParallel = d, parallel
	t.Cleanup(func() { headerTime, headerParallel = oldTime, oldParallel })
}

// hits is a search's answer: the messages ids, in folder 2.
func hits(ids ...string) func(map[string]any) any {
	return func(map[string]any) any {
		m := make([]any, len(ids))
		for i, id := range ids {
			m[i] = map[string]any{"id": id, "l": "2", "d": 1793400000000 - i}
		}
		return map[string]any{"m": m}
	}
}

var inbox = core.Query{In: []string{"2"}, Limit: 50}

// endless serves a header block that never ends, and counts what it wrote. It stops writing at
// endlessMost on its own and waits for the reader to go: the test proves the reader's bound, it
// does not fill the machine.
type endless struct {
	written  atomic.Int64
	proto    atomic.Int32
	encoding atomic.Value // the Accept-Encoding asked
	done     chan struct{}
}

const endlessMost = 32 << 20

func (e *endless) serve(w http.ResponseWriter, r *http.Request) {
	defer close(e.done)
	e.proto.Store(int32(r.ProtoMajor))
	e.encoding.Store(r.Header.Get("Accept-Encoding"))
	w.Header().Set("Content-Type", "text/plain")
	line := []byte("X-Remplissage: " + strings.Repeat("a", 1000) + "\r\n")
	for e.written.Load() < endlessMost {
		n, err := w.Write(line)
		e.written.Add(int64(n))
		if err != nil {
			return
		}
	}
	<-r.Context().Done()
}

// A header block without its end: the gateway reads headerBlockMax bytes at most, and closes. The
// fake stops writing soon after, which proves the closing: over HTTP/1.1, the transport closes the
// connection; over HTTP/2, it resets the stream. The block is its message's: the next message,
// read after it with one place, has its headers.
func TestHeaderBlockEndless(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		t.Run("HTTP/"+map[bool]string{false: "1.1", true: "2"}[h2], func(t *testing.T) {
			phase(t, 3*time.Second, 1)
			d, c := newMailboxdOver(t, h2)
			mb := d.open(t, c)
			e := &endless{done: make(chan struct{})}
			d.soap["Search"] = hits("501", "502")
			d.sources["501"] = e.serve
			d.sources["502"] = source("text/plain", "List-Id: <a.example.org>\r\n")
			start := time.Now()
			page, err := mb.Search(context.Background(), inbox)
			took := time.Since(start)
			if err != nil || len(page.Items) != 2 {
				t.Fatalf("%+v %v", page, err)
			}
			if want := (core.SortHeaders{ListID: []string{" <a.example.org>"}}); !reflect.DeepEqual(page.Items[1].Sort, want) {
				t.Errorf("502: %#v", page.Items[1].Sort)
			}
			select {
			case <-e.done:
			case <-time.After(time.Second):
				t.Error("the fake still writes a second after the call")
			}
			if want := map[bool]int32{false: 1, true: 2}[h2]; e.proto.Load() != want {
				t.Errorf("HTTP/%d", e.proto.Load())
			}
			if enc := e.encoding.Load(); enc != "identity" {
				t.Errorf("the block asked with Accept-Encoding %q", enc)
			}
			if !page.Items[0].Sort.Unavailable || !reflect.DeepEqual(page.Items[0].Sort, core.SortHeaders{Unavailable: true}) {
				t.Errorf("%#v", page.Items[0].Sort)
			}
			if took >= time.Second {
				t.Errorf("the call took %v", took)
			}
			w := e.written.Load()
			if w >= 8<<20 {
				t.Errorf("the fake wrote %d bytes", w)
			}
			t.Logf("the fake wrote %d bytes, the call took %v", w, took)
			if mb.SessionLost() {
				t.Error("session lost")
			}
		})
	}
}

// A block served drop by drop, past headerTime: the page comes out at the end of the phase, with
// the other hits read, and the call goes on.
func TestHeaderBlockDrip(t *testing.T) {
	phase(t, 500*time.Millisecond, 2)
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	d.soap["Search"] = hits("501", "502")
	d.sources["501"] = source("text/plain", "List-Id: <a.example.org>\r\n")
	d.sources["502"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		for {
			if _, err := w.Write([]byte("X-Remplissage: a\r\n")); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	page, err := mb.Search(ctx, inbox)
	took := time.Since(start)
	if err != nil || len(page.Items) != 2 || ctx.Err() != nil {
		t.Fatalf("%+v %v %v", page, err, ctx.Err())
	}
	if took < headerTime || took > headerTime+time.Second {
		t.Errorf("the page came out in %v", took)
	}
	if want := (core.SortHeaders{ListID: []string{" <a.example.org>"}}); !reflect.DeepEqual(page.Items[0].Sort, want) {
		t.Errorf("%#v", page.Items[0].Sort)
	}
	if !page.Items[1].Sort.Unavailable {
		t.Errorf("%#v", page.Items[1].Sort)
	}
}

// The end of the call during the phase: unavailable, as before.
func TestHeaderBlockCallEnds(t *testing.T) {
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	d.soap["Search"] = hits("501")
	started := make(chan struct{}, 1)
	d.sources["501"] = func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()
	if _, err := mb.Search(ctx, inbox); !errors.Is(err, core.ErrUnavailable) {
		t.Fatal(err)
	}
}

// A read that fails leaves its hit unavailable, never the page, and never loses the session. Any
// failure but a message gone, or a block past its bound, stops the phase: the next hit is not
// read. A block past its bound is its message's, not mailboxd's.
func TestHeaderBlockErrors(t *testing.T) {
	block := "Precedence: bulk\r\n"
	long := "X-Remplissage: " + strings.Repeat("a", headerBlockMax) + "\r\n"
	for name, c := range map[string]struct {
		serve http.HandlerFunc
		goOn  bool
	}{
		"401":                {status(http.StatusUnauthorized), false},
		"403":                {status(http.StatusForbidden), false},
		"404":                {status(http.StatusNotFound), true},
		"429":                {status(http.StatusTooManyRequests), false},
		"500":                {status(http.StatusInternalServerError), false},
		"503":                {status(http.StatusServiceUnavailable), false},
		"204":                {status(http.StatusNoContent), false},
		"200 text/html":      {source("text/html", block), false},
		"200 untyped":        {source("", block), false},
		"200 past the bound": {source("text/plain", long+block), true},
	} {
		t.Run(name, func(t *testing.T) {
			phase(t, headerTime, 1)
			d, cr := newMailboxd(t)
			mb := d.open(t, cr)
			d.soap["Search"] = hits("501", "502")
			d.sources["501"] = c.serve
			d.sources["502"] = source("text/plain", block)
			page, err := mb.Search(context.Background(), inbox)
			if err != nil || len(page.Items) != 2 {
				t.Fatalf("%+v %v", page, err)
			}
			if !reflect.DeepEqual(page.Items[0].Sort, core.SortHeaders{Unavailable: true}) {
				t.Errorf("501: %#v", page.Items[0].Sort)
			}
			want, reads := core.SortHeaders{Unavailable: true}, []string{"id=501"}
			if c.goOn {
				want, reads = core.SortHeaders{Precedence: []string{" bulk"}}, []string{"id=501", "id=502"}
			}
			if !reflect.DeepEqual(page.Items[1].Sort, want) {
				t.Errorf("502: %#v", page.Items[1].Sort)
			}
			if got := d.contentReads(); !slices.Equal(got, reads) {
				t.Errorf("reads %v", got)
			}
			if mb.SessionLost() {
				t.Error("session lost")
			}
		})
	}
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }
}

// The type of a message's source, with its parameters.
func TestHeaderBlockCharset(t *testing.T) {
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	d.soap["Search"] = hits("501")
	d.sources["501"] = source("text/plain; charset=utf-8", "Precedence: list\r\n")
	page, err := mb.Search(context.Background(), inbox)
	if err != nil || len(page.Items) != 1 || !slices.Equal(page.Items[0].Sort.Precedence, []string{" list"}) {
		t.Fatalf("%+v %v", page, err)
	}
}

// Four calls at once on one account share its places: never more than headerParallel reads at
// once, and each call has its blocks.
func TestHeaderBlockShared(t *testing.T) {
	phase(t, headerTime, 2)
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	ids := []string{"601", "602", "603", "604", "605"}
	d.soap["Search"] = hits(ids...)
	for _, id := range ids {
		d.sources[id] = func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(30 * time.Millisecond)
			source("text/plain", "Message-ID: <"+id+"@example.org>\r\n")(w, r)
		}
	}
	var wg sync.WaitGroup
	pages := make([]core.Page, 4)
	errs := make([]error, 4)
	for i := range pages {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pages[i], errs[i] = mb.Search(context.Background(), inbox)
		}()
	}
	wg.Wait()
	for i := range pages {
		if errs[i] != nil || len(pages[i].Items) != len(ids) {
			t.Fatalf("%d: %+v %v", i, pages[i], errs[i])
		}
		for j, h := range pages[i].Items {
			if want := []string{" <" + ids[j] + "@example.org>"}; !slices.Equal(h.Sort.MessageID, want) || h.Sort.Unavailable {
				t.Errorf("%d, %s: %#v", i, h.ID, h.Sort)
			}
		}
	}
	d.mu.Lock()
	peak := d.peak[d.token]
	d.mu.Unlock()
	if peak != 2 {
		t.Errorf("%d reads at once", peak)
	}
	if len(c.slots) != 0 {
		t.Errorf("places left: %v", c.slots)
	}
}

// Two accounts do not share their places, and an account's places go with its last call.
func TestSlots(t *testing.T) {
	phase(t, headerTime, 2)
	_, c := newMailboxd(t)
	a1, a2, b := c.take("a"), c.take("a"), c.take("b")
	if a1 != a2 || a1 == b {
		t.Fatal("places by call")
	}
	ctx := context.Background()
	if !a1.hold(ctx) || !a2.hold(ctx) {
		t.Fatal("two places")
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if a1.hold(short) {
		t.Fatal("a third place")
	}
	if !b.hold(ctx) {
		t.Fatal("b waits for a")
	}
	a1.release()
	a2.release()
	b.release()
	c.leave("a", a1)
	c.leave("b", b)
	if len(c.slots) != 1 || c.slots["a"] != a2 {
		t.Fatalf("%v", c.slots)
	}
	c.leave("a", a2)
	if len(c.slots) != 0 {
		t.Fatalf("%v", c.slots)
	}
	ended, end := context.WithCancel(ctx)
	end()
	if b := c.take("b"); b.hold(ended) {
		t.Fatal("a place for a call that ended")
	}
}

// At most maxHeaderReads reads in a phase: past it, the hits are unavailable.
func TestHeaderBlockMost(t *testing.T) {
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	ids := make([]string, maxHeaderReads+2)
	for i := range ids {
		ids[i] = strconv.Itoa(700 + i)
		d.sources[ids[i]] = source("text/plain", "Precedence: bulk\r\n")
	}
	d.soap["Search"] = hits(ids...)
	page, err := mb.Search(context.Background(), core.Query{In: []string{"2"}, Limit: 100})
	if err != nil || len(page.Items) != len(ids) {
		t.Fatalf("%d %v", len(page.Items), err)
	}
	for i, h := range page.Items {
		if h.Sort.Unavailable != (i >= maxHeaderReads) {
			t.Errorf("%d: %#v", i, h.Sort)
		}
	}
	if n := len(d.contentReads()); n != maxHeaderReads {
		t.Errorf("%d reads", n)
	}
}

// One block past its bound in a full page, after the first places: its message alone is
// unavailable, and every other is read with its headers.
func TestHeaderBlockOnePastBound(t *testing.T) {
	d, c := newMailboxd(t)
	mb := d.open(t, c)
	ids := make([]string, maxHeaderReads)
	long := "X-Remplissage: " + strings.Repeat("a", headerBlockMax) + "\r\n"
	for i := range ids {
		ids[i] = strconv.Itoa(800 + i)
		d.sources[ids[i]] = source("text/plain", "Precedence: bulk\r\n")
	}
	const past = 2
	d.sources[ids[past]] = source("text/plain", long+"Precedence: bulk\r\n")
	d.soap["Search"] = hits(ids...)
	page, err := mb.Search(context.Background(), core.Query{In: []string{"2"}, Limit: maxHeaderReads})
	if err != nil || len(page.Items) != len(ids) {
		t.Fatalf("%d %v", len(page.Items), err)
	}
	bulk := core.SortHeaders{Precedence: []string{" bulk"}}
	for i, h := range page.Items {
		want := bulk
		if i == past {
			want = core.SortHeaders{Unavailable: true}
		}
		if !reflect.DeepEqual(h.Sort, want) {
			t.Errorf("%d: %#v", i, h.Sort)
		}
	}
	if n := len(d.contentReads()); n != len(ids) {
		t.Errorf("%d reads", n)
	}
	if mb.SessionLost() {
		t.Error("session lost")
	}
}

// counting reads without an end, and counts what was read.
type counting struct{ n int }

func (c *counting) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	c.n += len(p)
	return len(p), nil
}

type failing struct{}

var errRead = errors.New("read")

func (failing) Read([]byte) (int, error) { return 0, errRead }

func TestReadBlock(t *testing.T) {
	// field is a field whose line, CRLF included, is n bytes long.
	field := func(n int) string { return "X:" + strings.Repeat("a", n-4) + "\r\n" }
	exact := field(headerBlockMax-2) + "\r\n"
	type want struct {
		block string
		err   error
	}
	cases := map[string]struct {
		in   string
		want want
	}{
		"64 KiB exactly with its empty line":      {exact + "body", want{exact, nil}},
		"64 KiB and one more without the end":     {field(headerBlockMax+1) + "\r\n", want{"", errNoEnd}},
		"the stream ending at 64 KiB, no end":     {field(headerBlockMax), want{"", errNoEnd}},
		"the stream ending before, no empty line": {"A: b\r\nC: d", want{"A: b\r\nC: d", nil}},
		"LF CRLF ends it":                         {"A: b\n\r\nC: d\r\n\r\n", want{"A: b\n\r\n", nil}},
		"LF LF ends it":                           {"A: b\n\nC: d\r\n\r\n", want{"A: b\n\n", nil}},
		"an empty first line":                     {"\r\nC: d\r\n\r\n", want{"\r\n", nil}},
		"a CR alone is no end":                    {"A: b\r\r\nC: d\r\n\r\nbody", want{"A: b\r\r\nC: d\r\n\r\n", nil}},
		"nothing":                                 {"", want{"", nil}},
	}
	// A line longer than the reader's buffer comes in slices: a slice that is « \n » or « \r\n »
	// does not end the block.
	for _, n := range []int{4095, 4096, 4097, 4098, 8192, 8193} {
		long := strings.Repeat("a", n) + "\r\nList-Id: <a.example.org>\r\n\r\n"
		cases["a line of "+strconv.Itoa(n)+" bytes before its CRLF"] = struct {
			in   string
			want want
		}{long + "body", want{long, nil}}
		long = strings.Repeat("a", n) + "\nList-Id: <a.example.org>\n\n"
		cases["a line of "+strconv.Itoa(n)+" bytes before its LF"] = struct {
			in   string
			want want
		}{long + "body", want{long, nil}}
	}
	for name, c := range cases {
		block, err := readBlock(strings.NewReader(c.in))
		if string(block) != c.want.block || !errors.Is(err, c.want.err) || (err != nil) != (c.want.err != nil) {
			t.Errorf("%s: %d bytes, %v", name, len(block), err)
		}
	}
	t.Run("a stream without an end is read up to the bound", func(t *testing.T) {
		r := &counting{}
		if _, err := readBlock(r); !errors.Is(err, errNoEnd) || r.n > headerBlockMax {
			t.Fatalf("%d bytes read, %v", r.n, err)
		}
	})
	t.Run("a stream that fails", func(t *testing.T) {
		if _, err := readBlock(io.MultiReader(strings.NewReader("A: b\r\n"), failing{})); !errors.Is(err, errRead) {
			t.Fatal(err)
		}
	})
}

// FuzzHeaderBlock reads any stream as a message's source: never a panic, never more than
// headerBlockMax bytes read, the block that wantBlock finds or none, and no occurrence kept past
// maxOccurrence bytes, nor more occurrences than a field counts. repeat makes a source longer than
// the bound out of a short input, and its top bit reads it one byte at a time.
func FuzzHeaderBlock(f *testing.F) {
	for _, s := range []string{"", "\n", "\r\n", "\n\r\n", "\r", "A: b\r\n\r\nbody", "List-Id: <a.example.org>\n\n",
		"Message-ID: <a@b>\r\n c\r\n\r\n", "Message-ID:\r\n\t<a@b>\r\n\r\n", "\x00: \xff\r\n\r\n", " a\r\n\r\n",
		strings.Repeat("Delivered-To: a@b\n", 60) + "\n", "X: " + strings.Repeat("a", 5000) + "\r\n\r\n",
		strings.Repeat("a", 4095) + "\r\n\r\n", "Auto-Submitted: auto-replied (zimbra; vacation)\r\n"} {
		f.Add([]byte(s), uint16(0))
		f.Add([]byte(s), uint16(0x8000|40))
	}
	f.Add([]byte("X-Remplissage: "+strings.Repeat("a", 83)+"\r\n"), uint16(0x7ff)) // 128 KiB without an end
	f.Fuzz(func(t *testing.T, in []byte, repeat uint16) {
		count := min(int(repeat&0x7ff)+1, 1+2*headerBlockMax/max(1, len(in)))
		src := bytes.Repeat(in, count)
		r := &counted{r: bytes.NewReader(src)}
		var from io.Reader = r
		if repeat&0x8000 != 0 {
			from = iotest.OneByteReader(r)
		}
		block, err := readBlock(from)
		if r.n > headerBlockMax {
			t.Fatalf("%d bytes read", r.n)
		}
		want, ok := wantBlock(src)
		switch {
		case ok && (err != nil || !bytes.Equal(block, want)):
			t.Fatalf("%d bytes and %v, %d bytes wanted", len(block), err, len(want))
		case !ok && (!errors.Is(err, errNoEnd) || block != nil):
			t.Fatalf("%d bytes and %v, errNoEnd wanted", len(block), err)
		}
		if ok {
			boundSorts(t, sortHeaders(block))
		}
		boundSorts(t, sortHeaders(in))
	})
}

// wantBlock is readBlock's block, found another way: up to its first empty line, a CR before the LF
// removed, or the whole stream when it has none; never past headerBlockMax bytes.
func wantBlock(src []byte) ([]byte, bool) {
	for start := 0; ; {
		i := bytes.IndexByte(src[start:], '\n')
		if i < 0 {
			return src, len(src) < headerBlockMax
		}
		end := start + i + 1
		if len(bytes.TrimSuffix(src[start:start+i], []byte("\r"))) == 0 {
			return src[:end], end <= headerBlockMax
		}
		start = end
	}
}

func boundSorts(t *testing.T, s core.SortHeaders) {
	t.Helper()
	if s.Unavailable {
		t.Fatal("a block decoded as unavailable")
	}
	for name, f := range sortFields {
		values := *f.values(&s)
		if len(values) > f.most {
			t.Fatalf("%s: %d occurrences kept, %d count", name, len(values), f.most)
		}
		for _, v := range values {
			if len(v) > maxOccurrence {
				t.Fatalf("%s: an occurrence of %d bytes kept", name, len(v))
			}
		}
	}
}

// counted counts the bytes read from r.
type counted struct {
	r io.Reader
	n int
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

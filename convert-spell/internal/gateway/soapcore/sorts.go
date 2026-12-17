// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// headerBlockMax bounds the reading of one header block. Past it without the empty line, the
// block is not read: never a part of one, which could miss a field or cut one.
const headerBlockMax = 64 << 10

// The bounds of a phase, variables for the tests.
//
// The reads carry the token in the cookie: mailboxd counts them in the account's limits, with the
// user's own clients, 10 requests at once and 30 a second (the README says where they apply).
// headerParallel places per account, shared by all its calls, leave 8 of the 10 to the user's
// clients.
var (
	headerTime     = 2 * time.Second
	headerParallel = 2
	maxHeaderReads = 50
)

// slots are the places of one account's header reads, shared by all its calls: a place is held
// while a value is in free.
type slots struct {
	free  chan struct{}
	users int
}

// take gives an account's places to one more call, which gives them back by leave. An account
// has places only while a call reads: at most as many as the door admits calls.
func (c *Core) take(account string) *slots {
	c.slotsMu.Lock()
	defer c.slotsMu.Unlock()
	s := c.slots[account]
	if s == nil {
		s = &slots{free: make(chan struct{}, headerParallel)}
		c.slots[account] = s
	}
	s.users++
	return s
}

func (c *Core) leave(account string, s *slots) {
	c.slotsMu.Lock()
	defer c.slotsMu.Unlock()
	s.users--
	if s.users == 0 {
		delete(c.slots, account)
	}
}

// hold waits for a place within ctx.
func (s *slots) hold(ctx context.Context) bool {
	select {
	case s.free <- struct{}{}:
		if ctx.Err() != nil {
			<-s.free
			return false
		}
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *slots) release() { <-s.free }

// readSorts reads the headers that sort mail from the header blocks of messages ids, in their
// order, within headerTime: a message whose block is not read is Unavailable. The end of the phase
// is not the end of the call: the caller looks at its own context after.
//
// A read refused for any reason but a message gone stops the phase, the reads under way finishing:
// a limit reached, a blocking page or mailboxd unwell cost one read, not fifty. A block past
// headerBlockMax is no refusal: it is its message's, which alone is unavailable, and the phase
// goes on. A refusal never marks the session lost: mailboxd refuses the cookie when the account
// may not download, and the search has just passed with the same token. A session truly lost
// shows on the next request.
func (m *Mailbox) readSorts(ctx context.Context, ids []string) []core.SortHeaders {
	out := make([]core.SortHeaders, len(ids))
	for i := range out {
		out[i].Unavailable = true
	}
	if len(ids) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, headerTime)
	defer cancel()
	s := m.core.take(m.account.ID)
	defer m.core.leave(m.account.ID, s)
	var wg sync.WaitGroup
	var stopped atomic.Bool
	for i := range ids[:min(len(ids), maxHeaderReads)] {
		if !s.hold(ctx) {
			break
		}
		if stopped.Load() {
			s.release()
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer s.release()
			block, err := m.headerBlock(ctx, ids[i])
			if err != nil {
				// A message gone, or a block past its bound, is the message's: the others are read.
				if !errors.Is(err, mail.ErrNotFound) && !errors.Is(err, errNoEnd) {
					stopped.Store(true)
				}
				return
			}
			out[i] = sortHeaders(block)
		}()
	}
	wg.Wait()
	return out
}

// headerBlock reads the header block of message id, as it was received, by the content servlet
// and with the call's token, uncompressed. Only text/plain is a message's source: a blocking page
// is not. A block read once ctx is over is not read: when ctx calls the read off, the transport says
// goodbye to the server before it closes (TLS close_notify), and a server may answer by ending the
// body, cleanly. That end, which readBlock would take for a message without a body, is not the
// block's.
func (m *Mailbox) headerBlock(ctx context.Context, id string) ([]byte, error) {
	blob, err := m.core.mail.RawSourceHead(ctx, m.token, id)
	if err != nil {
		return nil, err
	}
	defer blob.Body.Close()
	if ct, _, err := mime.ParseMediaType(blob.Type); err != nil || ct != "text/plain" {
		return nil, fmt.Errorf("soapcore: the source of %s is %q", id, blob.Type)
	}
	block, err := readBlock(blob.Body)
	if err == nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return block, err
}

var errNoEnd = errors.New("soapcore: a header block without its end")

// readBlock reads a header block up to its empty line, by sortHeaders' rule of lines: a line ends
// at LF, and is empty once a CR before it is removed. « LF CRLF » ends a block too, where looking
// for CRLF CRLF or LF LF would read the body as headers. A message without a body ends at the end
// of the stream. Past headerBlockMax bytes without the end: errNoEnd, the stream reaching its end
// there or not. The caller closes the stream, which the reader never reads past the bound.
func readBlock(r io.Reader) ([]byte, error) {
	lr := &io.LimitedReader{R: r, N: headerBlockMax}
	br := bufio.NewReader(lr)
	var block []byte
	start := true // the slice read starts a line: a line longer than the buffer comes in slices
	for {
		line, err := br.ReadSlice('\n')
		block = append(block, line...)
		switch {
		case err == nil:
			if start && (len(line) == 1 || len(line) == 2 && line[0] == '\r') {
				return block, nil
			}
			start = true
		case errors.Is(err, bufio.ErrBufferFull):
			start = false
		case err == io.EOF && lr.N > 0:
			return block, nil
		case err == io.EOF:
			return nil, errNoEnd
		default:
			return nil, err
		}
	}
}

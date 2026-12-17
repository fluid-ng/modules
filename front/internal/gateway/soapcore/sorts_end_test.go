// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/soapcore/wire"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// At the end of the phase the transport calls the read off: it says goodbye to the server over TLS
// (close_notify), then closes the connection. A server may answer the goodbye by ending the body,
// cleanly, and that end can come in before the close: the reader then sees the end of a stream, as
// for a message without a body, once the phase is over. Under load the window between the goodbye
// and the close is the scheduler's; lateClose holds it open, so that the tests say no time.

// lateClose: a connection that waits before it closes.
type lateClose struct {
	net.Conn
	wait time.Duration
}

func (c *lateClose) Close() error {
	time.Sleep(c.wait)
	return c.Conn.Close()
}

// lateTransport: a transport toward d whose connections close late.
func lateTransport(t *testing.T, d *mailboxd) (*http.Transport, *tls.Config) {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(d.srv.Certificate())
	tc := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	var dialer net.Dialer
	tr := &http.Transport{TLSClientConfig: tc, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &lateClose{Conn: conn, wait: 300 * time.Millisecond}, nil
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return tr, tc
}

// endless serves a block that never ends, until the client says goodbye: the handler then returns,
// and net/http ends the body cleanly.
func endlessUntilGoodbye(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	for {
		if _, err := w.Write([]byte("X-Remplissage: a\r\n")); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// The window, as the client gives it: a message's source read under a deadline ends without an
// error, after the deadline. Without it, TestHeaderBlockEndAfterPhase would prove nothing.
func TestTransportCleanEndAfterDeadline(t *testing.T) {
	d, _ := newMailboxd(t)
	tr, _ := lateTransport(t, d)
	d.sources["501"] = endlessUntilGoodbye
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	blob, err := zimbra.NewClientVia(d.srv.URL, tr, nil).RawSourceHead(ctx, d.token, "501")
	if err != nil {
		t.Fatal(err)
	}
	defer blob.Body.Close()
	body, err := io.ReadAll(blob.Body)
	if err != nil || ctx.Err() == nil || len(body) == 0 {
		t.Fatalf("%d bytes, %v, deadline %v: the transport no longer ends a body cleanly after the deadline", len(body), err, ctx.Err())
	}
}

// A block that never ends, ended by its server on the client's goodbye at the end of the phase: that
// end is not the block's. The block is unavailable, as one the phase cut.
func TestHeaderBlockEndAfterPhase(t *testing.T) {
	phase(t, 300*time.Millisecond, 2)
	d, _ := newMailboxd(t)
	tr, tc := lateTransport(t, d)
	c, err := New(Config{Mail: wire.New(zimbra.NewClientVia(d.srv.URL, tr, nil)), AuthURL: d.srv.URL, AuthTLS: tc})
	if err != nil {
		t.Fatal(err)
	}
	mb := d.open(t, c)
	d.soap["Search"] = hits("501")
	d.sources["501"] = endlessUntilGoodbye
	page, err := mb.Search(context.Background(), inbox)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
	if want := (core.SortHeaders{Unavailable: true}); !reflect.DeepEqual(page.Items[0].Sort, want) {
		t.Errorf("%#v: an end that came after the phase is taken for the block's", page.Items[0].Sort)
	}
}

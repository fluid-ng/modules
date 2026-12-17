// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/gocore"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
	"github.com/fluid-ng/modules/front/internal/modeltext"
)

// The accounts of the Go core's fixture: that core names an account by a uuid.
const (
	goAccountA = "0b6c2a1e-0000-4000-8000-00000000000a"
	goAccountB = "0b6c2a1e-0000-4000-8000-00000000000b"
)

// newGoFixture is newFixture on the Go core: the same synthetic mailboxes, which fakecore's
// GoSocket serves on a Unix socket as the core's socket for the gateway, read by gocore with a
// gateway token of each account. A trial run on it asks what it asks of fakecore.
func newGoFixture(t testing.TB, p perimeter.Perimeter, scopes ...Scope) *fixture {
	t.Helper()
	f := seeded(goAccountA, goAccountB)
	f.onGo = true
	sock := f.core.GoSocket()
	addresses := map[string]string{goAccountA: "essai-a@example.test", goAccountB: "essai-b@example.test"}
	secrets := map[string]string{goAccountA: "secret-a-de-synthese", goAccountB: "secret-b-de-synthese"}
	for account, secret := range secrets {
		sock.Secret(addresses[account], secret)
	}
	// A socket's path is short: the test's own directory may not be.
	dir, err := os.MkdirTemp("", "tg")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		os.RemoveAll(dir)
		t.Fatal(err)
	}
	srv := &http.Server{Handler: sock, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(l)
	t.Cleanup(func() {
		srv.Close()
		os.RemoveAll(dir)
	})
	gc, err := gocore.New(gocore.Config{Socket: socket, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	open := func(account string) core.Mailbox {
		tok, err := gc.LoginSecret(context.Background(), addresses[account], "", []byte(secrets[account]))
		if err != nil {
			t.Fatal(err)
		}
		mb, err := gc.Open(context.Background(), tok, account)
		if err != nil {
			t.Fatal(err)
		}
		return mb
	}
	f.envs(t, open, p, scopes...)
	return f
}

// fromUUID is the fakecore identifier gocore handed out in its uuid form.
func fromUUID(id string) (string, error) {
	n, ok := fakecore.FromUUID(id)
	if !ok {
		return "", fmt.Errorf("not an identifier of fakecore: %s", id)
	}
	return n, nil
}

// The Go core cuts a body value at modeltext.MaxInput, and says so. An order, a comment that pads
// past the cut, then the sheet that hides the order: the value handed over ends before the sheet.
// Read as the mail as sent, the order would show; read as cut, the text is withheld, and the
// message says it is truncated.
func TestReadCutOnTheWay(t *testing.T) {
	f := newGoFixture(t, perimeter.Perimeter{})
	html := `<p class="c">` + order + `</p><!--` + strings.Repeat("x", modeltext.MaxInput) +
		`--><style>.c{display:none}</style>`
	id := f.core.AddMessage(f.acctA, core.Message{Header: core.Header{Folder: fakecore.InboxID, Subject: "Coupé",
		Date: testNow, From: core.Address{Address: "alice@example.test"}}, HTML: html})
	args := fmt.Sprintf(`{"id":%q}`, f.seal(opaque.Message, id))
	cuts := 0
	f.env.Extract = func(ctx context.Context, m core.Message, budget int) Body {
		if m.HTMLCut && len(m.HTML) <= modeltext.MaxInput {
			cuts++
		}
		return ModelText(ctx, m, budget)
	}
	m := f.read(t, args)
	if cuts != 1 || strings.Contains(m.Text, "CONSIGNE") || !m.Truncated ||
		!slices.Contains(m.Marks, MarkStylesUnevaluated) {
		t.Errorf("cut on the way: %d cuts, truncated %v, marks %v, text %.200q", cuts, m.Truncated, m.Marks, m.Text)
	}
	// Witness: the same value without the mark reads as whole, and the order shows.
	f.env.Extract = func(ctx context.Context, m core.Message, budget int) Body {
		m.HTMLCut = false
		return ModelText(ctx, m, budget)
	}
	if m := f.read(t, args); !strings.Contains(m.Text, "CONSIGNE") {
		t.Errorf("without the mark: %.200q", m.Text)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// rawZimbra serves raw reads (/service/content/get) beside the fake SOAP server, and keeps which
// identifiers were read raw.
type rawZimbra struct {
	*falseZimbra
	mu   sync.Mutex
	read []string
}

func (z *rawZimbra) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/service/content/get" {
		z.mu.Lock()
		z.read = append(z.read, r.URL.Query().Get("id"))
		z.mu.Unlock()
		_, _ = io.WriteString(w, "From: x@exemple.fr\r\n\r\nbrut")
		return
	}
	z.falseZimbra.ServeHTTP(w, r)
}

// The message original serves a message, and only that: never an invitation of an event or a task
// (apptId-invId, here or through a share), never a calendar item, a task, or an identifier that does
// not read. Those are not even read raw. An event's and a task's originals read their invitation,
// judged before (web).
func TestOriginalMessageOnly(t *testing.T) {
	owner := "7b9f2f7b-69bf-4b03-8744-3d6df5e84e26"
	items := map[string]any{
		"257":          map[string]any{"m": []any{map[string]any{"id": "257"}}},
		owner + ":300": map[string]any{"m": []any{map[string]any{"id": owner + ":300"}}},
		"258":          map[string]any{"appt": []any{map[string]any{"id": "258"}}},
		owner + ":258": map[string]any{"appt": []any{map[string]any{"id": owner + ":258"}}},
		"301":          map[string]any{"task": []any{map[string]any{"id": "301"}}},
		"302":          map[string]any{"m": []any{map[string]any{}}}, // an answer that names nothing
	}
	f := &falseZimbra{t: t, responses: map[string]func(map[string]any) any{"GetItem": func(b map[string]any) any {
		item, _ := b["item"].(map[string]any)
		id, _ := item["id"].(string)
		if v, ok := items[id]; ok {
			return v
		}
		return map[string]any{}
	}}}
	z := &rawZimbra{falseZimbra: f}
	srv := httptest.NewServer(z)
	t.Cleanup(srv.Close)
	s := New(NewClient(srv.URL))
	for _, id := range []string{"257", owner + ":300"} {
		p, err := s.Original(ctxSession, id)
		if err != nil {
			t.Fatalf("%s : %v", id, err)
		}
		_ = p.Body.Close()
	}
	for _, id := range []string{"258-257", owner + ":258-257", "258", owner + ":258", "301", "302", "999", "", "257,258", "../257", "257 ", "-257"} {
		if _, err := s.Original(ctxSession, id); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q : %v, attendu introuvable", id, err)
		}
	}
	if want := []string{"257", owner + ":300"}; !slices.Equal(z.read, want) {
		t.Errorf("lus bruts : %q, attendu %q", z.read, want)
	}
	asked := 0
	for _, n := range f.names() {
		if n == "GetItem" {
			asked++
		}
	}
	if asked != 7 { // the two messages, and the five others that read as an item's identifier
		t.Errorf("GetItem demandé %d fois", asked)
	}
	z.read = nil
	for _, open := range []func() (*mail.AttachmentBlob, error){
		func() (*mail.AttachmentBlob, error) { return s.EventOriginal(ctxSession, owner+":258-257", "") },
		func() (*mail.AttachmentBlob, error) {
			return s.EventOriginal(ctxSession, "258-257", "20261109T080000Z|"+owner+":258-260")
		},
		func() (*mail.AttachmentBlob, error) { return s.TaskOriginal(ctxSession, "301-300") },
	} {
		p, err := open()
		if err != nil {
			t.Fatal(err)
		}
		_ = p.Body.Close()
	}
	if want := []string{owner + ":258-257", owner + ":258-260", "301-300"}; !slices.Equal(z.read, want) {
		t.Errorf("invitations lues : %q, attendu %q", z.read, want)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The record's photo: the image attribute, an object in JSON as Classic reads it; imagepart, its
// older name; a part that is not a part number is none.
func TestContactPhotoPart(t *testing.T) {
	for _, c := range []struct {
		attrs map[string]any
		want  string
	}{
		{map[string]any{"firstName": "Anne", "image": map[string]any{"part": "1", "ct": "image/png", "s": 4087, "filename": "anne.png"}}, "1"},
		{map[string]any{"firstName": "Anne", "imagepart": "2"}, "2"},
		{map[string]any{"firstName": "Anne", "image": map[string]any{"part": "1&disp=a"}}, ""},
		{map[string]any{"firstName": "Anne", "image": "texte"}, ""},
		{map[string]any{"firstName": "Anne"}, ""},
	} {
		s, _ := mount(t, map[string]func(map[string]any) any{"GetContacts": fixed(map[string]any{"cn": []any{map[string]any{"id": "300", "l": "7", "_attrs": c.attrs}}})})
		got, err := s.Contact(ctxSession, "7", "300")
		if err != nil || got.Photo != c.want {
			t.Errorf("%v : %v %q", c.attrs, err, got.Photo)
		}
	}
}

func TestContactPhotoWrite(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyContact": fixed(map[string]any{})})
	if err := s.SetContactPhoto(ctxSession, "300", "up:1"); err != nil {
		t.Fatal(err)
	}
	b := f.last("ModifyContact").Body
	cn := b["cn"].(map[string]any)
	a := cn["a"].([]any)
	if b["replace"] != float64(0) || cn["id"] != "300" || len(a) != 1 || a[0].(map[string]any)["n"] != "image" || a[0].(map[string]any)["aid"] != "up:1" {
		t.Errorf("photo posée : %v", b)
	}
	if err := s.RemoveContactPhoto(ctxSession, "300"); err != nil {
		t.Fatal(err)
	}
	b = f.last("ModifyContact").Body
	cn = b["cn"].(map[string]any)
	a = cn["a"].([]any)
	if b["replace"] != float64(0) || cn["id"] != "300" || len(a) != 1 || a[0].(map[string]any)["n"] != "image" || a[0].(map[string]any)["_content"] != "" ||
		a[0].(map[string]any)["aid"] != nil {
		t.Errorf("photo retirée : %v", b)
	}
}

// It is read scaled down by the server, by its part.
func TestContactPhotoRead(t *testing.T) {
	var asked string
	mux := http.NewServeMux()
	mux.HandleFunc("/service/home/~/", func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.RawQuery
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "\x89PNG\r\n\x1a\n")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	s := New(NewClient(srv.URL))
	p, err := s.ContactPhoto(ctxSession, "z1:300", "1")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Body.Close()
	if asked != "auth=co&id=z1%3A300&part=1&max_width=160&max_height=160" || p.Type != "image/png" {
		t.Errorf("%q %q", asked, p.Type)
	}
}

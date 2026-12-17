// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"encoding/base64"
	"errors"
	"io"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A directory entry's photo: its thumbnailPhoto, base64 in the entry, as Classic shows it.
func TestDirectoryPhoto(t *testing.T) {
	photo := "\x89PNG\r\n\x1a\nportrait"
	coded := base64.StdEncoding.EncodeToString([]byte(photo))
	gal := func(thumbnail string) map[string]any {
		return map[string]any{"cn": []any{
			map[string]any{"id": "x1", "_attrs": map[string]any{"email": "autre@exemple.test", "fullName": "Autre", "thumbnailPhoto": base64.StdEncoding.EncodeToString([]byte("autre"))}},
			map[string]any{"id": "x2", "_attrs": map[string]any{"email": "anne@exemple.test", "fullName": "Anne", "thumbnailPhoto": thumbnail}},
		}}
	}
	s, f := mount(t, map[string]func(map[string]any) any{"SearchGal": fixed(gal(coded[:10] + "\n" + coded[10:]))})
	l, err := s.ListContacts(ctxSession, mail.AddressBookDirectory, "anne", 0, 10)
	if err != nil || len(l) != 2 || l[1].Photo != mail.PhotoDirectory {
		t.Fatalf("%v %+v", err, l)
	}
	p, err := s.ContactPhoto(ctxSession, "Anne@exemple.test", mail.PhotoDirectory)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(p.Body)
	if string(b) != photo || p.Type != "" {
		t.Errorf("%q %q", b, p.Type)
	}
	if q := f.last("SearchGal").Body; q["name"] != "Anne@exemple.test" || q["type"] != "account" {
		t.Errorf("%v", q)
	}
	// Larger than the front would show: not even decoded.
	s, _ = mount(t, map[string]func(map[string]any) any{"SearchGal": fixed(gal(base64.StdEncoding.EncodeToString(make([]byte, maxDirectoryPhoto+3))))})
	if _, err := s.ContactPhoto(ctxSession, "anne@exemple.test", mail.PhotoDirectory); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("trop grande : %v", err)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"SearchGal": fixed(gal(base64.StdEncoding.EncodeToString(make([]byte, maxDirectoryPhoto))))})
	if _, err := s.ContactPhoto(ctxSession, "anne@exemple.test", mail.PhotoDirectory); err != nil {
		t.Errorf("à la borne : %v", err)
	}
	for _, bad := range []string{"", "pas du base64 !"} {
		s, _ = mount(t, map[string]func(map[string]any) any{"SearchGal": fixed(gal(bad))})
		if _, err := s.ContactPhoto(ctxSession, "anne@exemple.test", mail.PhotoDirectory); !errors.Is(err, mail.ErrNotFound) {
			t.Errorf("%q : %v", bad, err)
		}
		if l, _ := s.ListContacts(ctxSession, mail.AddressBookDirectory, "anne", 0, 10); bad == "" && l[1].Photo != "" {
			t.Error("sans photo, aucune")
		}
	}
	if _, err := s.ContactPhoto(ctxSession, "absente@exemple.test", mail.PhotoDirectory); !errors.Is(err, mail.ErrNotFound) {
		t.Errorf("entrée absente : %v", err)
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"errors"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// The note of an editing session lives on the file, section zwc:zcsng-office, with the front's seal:
// read back, erased by a section without attributes, never written when it names no session or
// has no seal.
func TestOfficeNote(t *testing.T) {
	for _, c := range []struct {
		answer any
		want   mail.OfficeNote
	}{
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng-office", "_attrs": map[string]any{"base": "3", "forcee": "5", "sceau": "abc"}}}}, mail.OfficeNote{Base: 3, Forced: 5, Seal: "abc"}},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng-office", "_attrs": map[string]any{"base": "3", "forcee": "5"}}}}, mail.OfficeNote{Base: 3, Forced: 5}},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:autre", "_attrs": map[string]any{"base": "3", "forcee": "5"}}}}, mail.OfficeNote{}},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng-office", "_attrs": map[string]any{"base": "5", "forcee": "3"}}}}, mail.OfficeNote{}},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng-office", "_attrs": map[string]any{"base": "trois", "forcee": "5"}}}}, mail.OfficeNote{}},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng-office", "_attrs": map[string]any{"base": "3"}}}}, mail.OfficeNote{}},
		{map[string]any{"meta": []any{map[string]any{"section": "zwc:zcsng-office"}}}, mail.OfficeNote{}},
		{map[string]any{}, mail.OfficeNote{}},
	} {
		s, f := mount(t, map[string]func(map[string]any) any{"GetCustomMetadata": fixed(c.answer)})
		got, err := s.OfficeNote(ctxSession, "501")
		if err != nil || got != c.want {
			t.Errorf("%v : %+v %v", c.answer, got, err)
		}
		if asked := mustJSON(t, f.last("GetCustomMetadata").Body); asked != `{"_jsns":"urn:zimbraMail","id":"501","meta":{"section":"zwc:zcsng-office"}}` {
			t.Errorf("demandé : %s", asked)
		}
	}
	s, _ := mount(t, map[string]func(map[string]any) any{"GetCustomMetadata": fixed(newFault("mail.NO_SUCH_ITEM"))})
	if _, err := s.OfficeNote(ctxSession, "501"); err == nil {
		t.Error("un fichier disparu se dit")
	}
	s, f := mount(t, map[string]func(map[string]any) any{"SetCustomMetadata": fixed(map[string]any{})})
	if err := s.WriteOfficeNote(ctxSession, "501", mail.OfficeNote{Base: 3, Forced: 5, Seal: "abc"}); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("SetCustomMetadata").Body); got != `{"_jsns":"urn:zimbraMail","id":"501","meta":{"_attrs":{"base":"3","forcee":"5","sceau":"abc"},"section":"zwc:zcsng-office"}}` {
		t.Errorf("écrit : %s", got)
	}
	if err := s.WriteOfficeNote(ctxSession, "501", mail.OfficeNote{}); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("SetCustomMetadata").Body); got != `{"_jsns":"urn:zimbraMail","id":"501","meta":{"section":"zwc:zcsng-office"}}` {
		t.Errorf("effacé : %s", got)
	}
	before := len(f.names())
	for _, bad := range []mail.OfficeNote{{Base: 5, Forced: 5, Seal: "abc"}, {Base: 0, Forced: 2, Seal: "abc"}, {Base: 3, Seal: "abc"}, {Base: 3, Forced: 5}} {
		if s.WriteOfficeNote(ctxSession, "501", bad) == nil {
			t.Errorf("%+v écrite", bad)
		}
	}
	if len(f.names()) != before {
		t.Error("une note incohérente ne part pas")
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"SetCustomMetadata": fixed(newFault("service.PERM_DENIED"))})
	if err := s.WriteOfficeNote(ctxSession, "501", mail.OfficeNote{Base: 3, Forced: 5, Seal: "abc"}); !errors.Is(err, mail.ErrRefused) {
		t.Errorf("refus : %v", err)
	}
}

// A version is purged alone, never the older ones with it, as Classic's « Supprimer ».
func TestPurgeVersion(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"PurgeRevision": fixed(map[string]any{})})
	if err := s.PurgeVersion(ctxSession, "501", 4); err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(t, f.last("PurgeRevision").Body); got != `{"_jsns":"urn:zimbraMail","revision":{"id":"501","includeOlderRevisions":false,"ver":4}}` {
		t.Errorf("demandé : %s", got)
	}
	before := len(f.names())
	if s.PurgeVersion(ctxSession, "501", 0) == nil || len(f.names()) != before {
		t.Error("une version 0 ne part pas")
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"PurgeRevision": fixed(newFault("mail.MODIFY_CONFLICT"))})
	if err := s.PurgeVersion(ctxSession, "501", 4); !errors.Is(err, mail.ErrConflict) {
		t.Errorf("conflit : %v", err)
	}
}

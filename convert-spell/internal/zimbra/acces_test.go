// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// POP and IMAP: the POP feature and the preferences in one GetInfo, IMAP offered when its
// preference is there; only what is offered is written, in one ModifyPrefs.
func TestExternalAccess(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyPrefs": fixed(map[string]any{}),
		"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraPop3Enabled": "TRUE"}},
			"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefPop3Enabled": "TRUE", "zimbraPrefPop3DownloadSince": "20261101120000Z",
				"zimbraPrefPop3DeleteOption": "trash", "zimbraPrefPop3IncludeSpam": "TRUE", "zimbraPrefImapEnabled": "FALSE"}}})})
	a, err := s.ExternalAccess(ctxSession)
	want := mail.ExternalAccess{PopOffered: true, Pop: true, PopSince: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC), PopDelete: mail.PopDeleteTrash,
		PopSpam: true, ImapOffered: true}
	if err != nil || a != want {
		t.Errorf("%+v %v", a, err)
	}
	if b := f.last("GetInfo").Body; b["sections"] != "attrs,prefs" {
		t.Errorf("GetInfo : %v", b)
	}
	f.responses["GetInfo"] = fixed(map[string]any{"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefPop3Enabled": "TRUE", "zimbraPrefPop3DeleteOption": "x"}}})
	if a, _ = s.ExternalAccess(ctxSession); a != (mail.ExternalAccess{Pop: true, PopDelete: mail.PopDeleteHard}) {
		t.Errorf("sans fonction ni IMAP : %+v", a)
	}
	f.responses["GetInfo"] = fixed(map[string]any{"prefs": map[string]any{"_attrs": map[string]any{"zimbraPrefImapEnabled": "TRUE"}}})
	if a, _ = s.ExternalAccess(ctxSession); !a.ImapOffered || !a.Imap {
		t.Errorf("IMAP : %+v", a)
	}

	write := func(a mail.ExternalAccess) map[string]any {
		t.Helper()
		before := len(f.names())
		if err := s.WriteExternalAccess(ctxSession, a); err != nil {
			t.Fatal(err)
		}
		if len(f.names()) == before {
			return nil
		}
		return f.last("ModifyPrefs").Body["_attrs"].(map[string]any)
	}
	got := write(mail.ExternalAccess{PopOffered: true, PopSince: time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC), PopDelete: "read", ImapOffered: true, Imap: true})
	if len(got) != 5 || got["zimbraPrefPop3Enabled"] != "FALSE" || got["zimbraPrefPop3DownloadSince"] != "20261104120000Z" ||
		got["zimbraPrefPop3DeleteOption"] != "read" || got["zimbraPrefPop3IncludeSpam"] != "FALSE" || got["zimbraPrefImapEnabled"] != "TRUE" {
		t.Errorf("les deux : %v", got)
	}
	if got = write(mail.ExternalAccess{PopOffered: true, Pop: true, PopSpam: true, PopDelete: "?"}); len(got) != 4 || got["zimbraPrefPop3DownloadSince"] != "" ||
		got["zimbraPrefPop3DeleteOption"] != "delete" || got["zimbraPrefPop3IncludeSpam"] != "TRUE" || got["zimbraPrefPop3Enabled"] != "TRUE" {
		t.Errorf("POP seul : %v", got)
	}
	if got = write(mail.ExternalAccess{Pop: true, ImapOffered: true}); len(got) != 1 || got["zimbraPrefImapEnabled"] != "FALSE" {
		t.Errorf("IMAP seul : %v", got)
	}
	before := slices.Clone(f.names())
	if got = write(mail.ExternalAccess{Pop: true, Imap: true}); got != nil || len(f.names()) != len(before) {
		t.Errorf("rien d'offert : %v", got)
	}
}

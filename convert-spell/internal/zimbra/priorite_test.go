// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"

	"github.com/fluid-ng/modules/front/internal/i18n"
)

// Classic's flags: a message goes out with « ! » or « ? », and comes back with them in its list
// row, its conversation and its full view.
func TestImportanceFlags(t *testing.T) {
	if f := messageZ(&mail.Compose{Importance: mail.ImportanceHigh})["f"]; f != "!" {
		t.Errorf("haute : %v", f)
	}
	if f, ok := messageZ(&mail.Compose{})["f"]; ok {
		t.Errorf("normale : %v", f)
	}
	if c := (convZ{ID: "1", F: "u!"}).toMail(i18n.Choose("fr"), "2", nil); c.Importance != mail.ImportanceHigh {
		t.Errorf("conversation : %q", c.Importance)
	}
	if c := rowOf(i18n.Choose("fr"), msgZ{ID: "1", F: "?"}, "2", nil); c.Importance != mail.ImportanceLow {
		t.Errorf("ligne : %q", c.Importance)
	}
	if m := summary(msgZ{ID: "1", F: "!s"}); m.Importance != mail.ImportanceHigh {
		t.Errorf("message : %q", m.Importance)
	}
}

// Two features of the class of service, as GetInfo gives them: off when absent.
func TestInfoPriority(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraFeatureMailPriorityEnabled": "TRUE", "zimbraFeatureGroupCalendarEnabled": "TRUE"}}}),
	})
	if i, err := s.Info(ctxSession); err != nil || !i.Priority || !i.GroupCalendar {
		t.Errorf("offerte : %+v %v", i, err)
	}
	s, _ = mount(t, map[string]func(map[string]any) any{"GetInfo": fixed(map[string]any{})})
	if i, err := s.Info(ctxSession); err != nil || i.Priority || i.GroupCalendar {
		t.Errorf("par défaut : %+v %v", i, err)
	}
}

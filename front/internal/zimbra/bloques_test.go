// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"slices"
	"testing"
)

// The lists as GetWhiteBlackList gives them, an empty one included, and the limits of GetInfo: one
// given, one missing that is the server's default.
func TestSenderListsRead(t *testing.T) {
	s, _ := mount(t, map[string]func(map[string]any) any{
		"GetWhiteBlackList": fixed(map[string]any{"whiteList": []any{map[string]any{"addr": []any{map[string]any{"_content": "ami@exemple.fr"},
			map[string]any{"_content": "@exemple.org"}}}}, "blackList": []any{map[string]any{}}}),
		"GetInfo": fixed(map[string]any{"attrs": map[string]any{"_attrs": map[string]any{"zimbraMailBlacklistMaxNumEntries": "5"}}}),
	})
	l, err := s.SenderLists(ctxSession)
	if err != nil || len(l.Blocked) != 0 || !slices.Equal(l.Allowed, []string{"ami@exemple.fr", "@exemple.org"}) || l.MaxBlocked != 5 || l.MaxAllowed != 100 {
		t.Errorf("%+v %v", l, err)
	}
}

// Writing replaces both lists: addresses without « op », and an empty element to empty one.
func TestSenderListsWrite(t *testing.T) {
	s, f := mount(t, map[string]func(map[string]any) any{"ModifyWhiteBlackList": fixed(map[string]any{}), "GetInfo": fixed(map[string]any{})})
	if err := s.WriteSenderLists(ctxSession, []string{"spam@exemple.com", "@pub.exemple.com"}, nil); err != nil {
		t.Fatal(err)
	}
	body := f.last("ModifyWhiteBlackList").Body
	black := body["blackList"].(map[string]any)["addr"].([]any)
	if len(black) != 2 || black[0].(map[string]any)["_content"] != "spam@exemple.com" || black[0].(map[string]any)["op"] != nil {
		t.Errorf("bloqués : %v", black)
	}
	if white := body["whiteList"].(map[string]any); len(white) != 0 {
		t.Errorf("autorisés : %v", white)
	}
}

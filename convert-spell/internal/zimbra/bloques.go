// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

type senderListZ []struct {
	Addr []struct {
		Content string `json:"_content"`
	} `json:"addr"`
}

func (l senderListZ) values() []string {
	var out []string
	for _, e := range l {
		for _, a := range e.Addr {
			out = append(out, a.Content)
		}
	}
	return out
}

// SenderLists reads the lists (GetWhiteBlackList) and their limits, which GetInfo gives. A limit
// the server does not give is its default.
func (s *Store) SenderLists(ctx context.Context) (mail.SenderLists, error) {
	var rep struct {
		White senderListZ `json:"whiteList"`
		Black senderListZ `json:"blackList"`
	}
	if err := s.call(ctx, "GetWhiteBlackList", map[string]any{"_jsns": "urn:zimbraAccount"}, &rep); err != nil {
		return mail.SenderLists{}, err
	}
	var info struct {
		Attrs struct {
			Attrs struct {
				Black *whole `json:"zimbraMailBlacklistMaxNumEntries"`
				White *whole `json:"zimbraMailWhitelistMaxNumEntries"`
			} `json:"_attrs"`
		} `json:"attrs"`
	}
	if err := s.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "attrs"}, &info); err != nil {
		return mail.SenderLists{}, err
	}
	limit := func(w *whole) int {
		if w == nil {
			return mail.SenderListMax
		}
		return int(*w)
	}
	return mail.SenderLists{Blocked: rep.Black.values(), Allowed: rep.White.values(),
		MaxBlocked: limit(info.Attrs.Attrs.Black), MaxAllowed: limit(info.Attrs.Attrs.White)}, nil
}

// WriteSenderLists replaces both lists (ModifyWhiteBlackList): addresses without « op » replace
// the attribute's values, and an empty list empties it.
func (s *Store) WriteSenderLists(ctx context.Context, blocked, allowed []string) error {
	list := func(v []string) map[string]any {
		if len(v) == 0 {
			return map[string]any{}
		}
		addrs := make([]any, len(v))
		for i, a := range v {
			addrs[i] = map[string]any{"_content": a}
		}
		return map[string]any{"addr": addrs}
	}
	return s.call(ctx, "ModifyWhiteBlackList", map[string]any{"_jsns": "urn:zimbraAccount", "blackList": list(blocked), "whiteList": list(allowed)}, nil)
}

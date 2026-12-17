// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Info is the account's space: what it uses, and its limit (the core has one Quota per account, "mail"; an
// account without a limit has none). The rest of the account's preferences come with the core's preferences.
func (s *Store) Info(ctx context.Context) (mail.Info, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return mail.Info{}, err
	}
	var info mail.Info
	if _, ok := j.Capabilities[capQuota]; !ok {
		return info, nil
	}
	_, rs, err := s.api(ctx, []string{capCore, capQuota}, call("Quota/get", map[string]any{"accountId": j.mailAccount()}, "q"))
	if err != nil {
		return info, err
	}
	var got struct {
		List []struct {
			ResourceType string `json:"resourceType"`
			Used         int64  `json:"used"`
			HardLimit    int64  `json:"hardLimit"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Quota/get", &got); err != nil {
		return info, err
	}
	for _, q := range got.List {
		if q.ResourceType == "octets" {
			info.Used, info.Quota = q.Used, q.HardLimit
		}
	}
	return info, nil
}

// Identity is who the account is: its address (the name of the session), and, from its identity, what it writes
// under and signs with.
func (s *Store) Identity(ctx context.Context) (mail.Identity, error) {
	j, _, err := s.jmapSession(ctx)
	if err != nil {
		return mail.Identity{}, err
	}
	id := mail.Identity{Email: j.Username, Account: j.Username}
	_, rs, err := s.api(ctx, []string{capCore, capMail, "urn:ietf:params:jmap:submission"},
		call("Identity/get", map[string]any{"accountId": j.mailAccount()}, "i"))
	if err != nil {
		return id, err
	}
	var got struct {
		List []struct {
			Name          string `json:"name"`
			Email         string `json:"email"`
			HTMLSignature string `json:"htmlSignature"`
		} `json:"list"`
	}
	if err := decode(rs[0], "Identity/get", &got); err != nil {
		return id, err
	}
	for _, i := range got.List {
		if i.Email == j.Username {
			id.Name, id.Signature = i.Name, i.HTMLSignature
			break
		}
	}
	return id, nil
}

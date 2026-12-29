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
	// The importance of a message is offered: the core has no switch of the class of service for it, and Zimbra offers it by default
	// (zimbraFeatureMailPriorityEnabled). The composer sends it as the headers X-Priority and Importance (brouillon.go).
	info := mail.Info{Priority: true}
	prefsInfo(&info, prefsRow{}) // the front's own defaults stand where the core says nothing, or fails to say it
	// One request for what the login reads: the quota, the automatic reply for its reminder, and the preferences for the format of a
	// new message. A capability the account does not offer is not asked: an unknown one would fail the whole request.
	using, calls := []string{capCore}, []invocation(nil)
	quotaAt, awayAt, prefsAt := -1, -1, -1
	if _, ok := j.Capabilities[capQuota]; ok {
		using, calls, quotaAt = append(using, capQuota), append(calls, call("Quota/get", map[string]any{"accountId": j.mailAccount()}, "q")), len(calls)
	}
	if j.offers(capVacation) {
		using, calls, awayAt = append(using, capVacation), append(calls, j.vacationGet()), len(calls)
	}
	if j.offers(capPreferences) {
		using, calls, prefsAt = append(using, capPreferences), append(calls, j.prefsGet()), len(calls)
	}
	if len(calls) == 0 {
		return info, nil
	}
	_, rs, err := s.api(ctx, using, calls...)
	if err != nil {
		return info, err
	}
	// An error of one of these methods leaves what it tells at its defaults: the login must not fail for it.
	if awayAt >= 0 {
		if v, err := readVacation(rs[awayAt]); err == nil {
			absenceInfo(&info, v)
		}
	}
	if prefsAt >= 0 {
		if p, err := readPrefs(rs[prefsAt]); err == nil {
			prefsInfo(&info, p)
		}
	}
	if quotaAt < 0 {
		return info, nil
	}
	var got struct {
		List []struct {
			ResourceType string `json:"resourceType"`
			Used         int64  `json:"used"`
			HardLimit    int64  `json:"hardLimit"`
		} `json:"list"`
	}
	if err := decode(rs[quotaAt], "Quota/get", &got); err != nil {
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

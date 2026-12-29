// SPDX-License-Identifier: AGPL-3.0-or-later

package coreweb

import (
	"context"
	"strings"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// capScheduling is the capability of the core's scheduling (iTIP) beyond JMAP Calendars: what the server does with the messages of a meeting. The
// server lists it only when it has it, and each account says in it what the server follows for the account: forceSend (the flag
// scheduleForceSend of a participant), counter, answerOffered (CalendarEvent/answerOffered).
const capScheduling = "https://fluid-ng.com/ns/jmap/scheduling"

// scheduling says whether the account follows one of the flags of the scheduling capability. Read each time, never kept: the
// answer is the server's, and a server may change what it follows.
func (j *jmapSession) scheduling(account, flag string) bool {
	if _, ok := j.Capabilities[capScheduling]; !ok {
		return false
	}
	c, _ := j.Accounts[account].Capabilities[capScheduling].(map[string]any)
	v, _ := c[flag].(bool)
	return v
}

// NoProposal says that « propose another time » (a COUNTER, which the core's iTIP neither reads nor writes) is not offered.
func (s *Store) NoProposal() bool { return true }

// ResendOffered says whether sending an invitation again is offered to the account: the server says it follows scheduleForceSend.
func (s *Store) ResendOffered(ctx context.Context) bool {
	j, _, err := s.jmapSession(ctx)
	return err == nil && j.scheduling(j.calendarsAccount(), "forceSend")
}

var errNobodyToTell = mail.Say(i18n.New("Nobody can be told again: the participants have no address to send to, or send their own messages."))

// ResendInvitation sends an invitation again: see ResendInvitationCounted.
func (s *Store) ResendInvitation(ctx context.Context, id, occurrence string) error {
	_, err := s.ResendInvitationCounted(ctx, id, occurrence)
	return err
}

// localKey writes a date of a series as the key of its override (20261218T100000 → 2026-12-18T10:00:00).
func localKey(date string) string {
	if !occurrenceKey.MatchString(date) {
		return ""
	}
	return date[0:4] + "-" + date[4:6] + "-" + date[6:8] + "T" + date[9:11] + ":" + date[11:13] + ":" + date[13:15]
}

// ResendInvitationCounted sends the invitation of an event the account organizes to its participants again, by the flag scheduleForceSend of
// RFC 8984 (4.4.6) on each of them, in one CalendarEvent/set that asks the core to send its scheduling messages. The core sends each of them the
// whole meeting, cut for them (the dates they are invited to): a guest of a series is told the series, whatever date was asked for, and a guest
// of one date alone is told that date. The date asked for is sent by itself only when it was changed (it has an override: its synthetic
// identifier is then the event); any other date is the series.
//
// The flag is put only on those the core will tell: the core keeps no trace of a flag, and says it took the participants even when nothing
// goes out, so that « sent again » is said by what was counted before the call. Not forced: the organizer and the account's own addresses
// (nothing goes to them), and those who send their own messages (scheduleAgent client, or none: forced, a client would be told twice). A guest the
// server tells that has no calendar address of mailto: is not left out: the core refuses the whole update for it, even when it is not forced, so
// that nothing is asked and the page says that someone invited cannot be reached (errUnreachable).
func (s *Store) ResendInvitationCounted(ctx context.Context, id, occurrence string) (told int, err error) {
	j, _, err := s.calMap(ctx)
	if err != nil {
		return 0, err
	}
	acct, raw, err := j.calendarAccountOf(id)
	if err != nil {
		return 0, err
	}
	if !j.scheduling(acct, "forceSend") {
		return 0, mail.ErrNotOffered
	}
	self, err := s.identities(ctx, j)
	if err != nil {
		return 0, err
	}
	cur, err := s.readForResend(ctx, acct, raw)
	if err != nil {
		return 0, err
	}
	target := raw
	if occurrence != "" {
		key := localKey(occurrence)
		if key == "" {
			return 0, mail.ErrNotFound
		}
		if _, changed := cur.Overrides[key]; changed {
			target = raw + "_" + occurrence
			if cur, err = s.readForResend(ctx, acct, target); err != nil {
				return 0, err
			}
		}
	}
	patch := map[string]any{}
	for key, p := range cur.Participants {
		if p.IsOwner || p.isMine(self) {
			continue
		}
		if agent := strings.ToLower(p.ScheduleAgent); agent == "client" || agent == "none" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(p.CalendarAddress), "mailto:") {
			return 0, errUnreachable // the core refuses the whole update when a guest it tells has no address: nothing is asked
		}
		patch["participants/"+key+"/scheduleForceSend"] = true
		told++
	}
	if told == 0 {
		return 0, errNobodyToTell
	}
	if err := s.eventSet(ctx, acct, map[string]any{"update": map[string]any{target: patch}}, target, true); err != nil {
		return 0, err
	}
	return told, nil
}

// readForResend reads what a renewed invitation needs of an event: who is invited, how, and which dates of a series were changed.
func (s *Store) readForResend(ctx context.Context, acct, id string) (*coreEvent, error) {
	_, rs, err := s.api(ctx, []string{capCore, capCalendars}, call("CalendarEvent/get", map[string]any{"accountId": acct, "ids": []string{id},
		"properties": []string{"id", "participants", "recurrenceOverrides", "status"}}, "g"))
	if err != nil {
		return nil, setError(err)
	}
	var g struct {
		List []coreEvent `json:"list"`
	}
	if err := decode(rs[0], "CalendarEvent/get", &g); err != nil {
		return nil, setError(err)
	}
	if len(g.List) != 1 {
		return nil, mail.ErrNotFound
	}
	return &g.List[0], nil
}

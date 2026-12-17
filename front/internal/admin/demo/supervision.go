// SPDX-License-Identifier: AGPL-3.0-or-later

package demo

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// demoServer is the one server of the demo.
const demoServer = "mail.exemple.test"

// ServiceStatus: one server, the antivirus stopped. GetServiceStatus leaves out the servers on
// which the administrator has no getServiceStatus: the delegated administrator of the demo sees
// none, without a refusal.
func (d *Directory) ServiceStatus(ctx context.Context) ([]admin.ServiceState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !global(me) {
		return nil, nil
	}
	at := time.Now().Add(-70 * time.Second).Truncate(time.Second)
	var out []admin.ServiceState
	for _, s := range []string{"amavis", "antispam", "antivirus", "ldap", "logger", "mailbox", "memcached", "mta", "opendkim",
		"proxy", "snmp", "spell", "stats", "zmconfigd"} {
		out = append(out, admin.ServiceState{Server: demoServer, Service: s, Up: s != "antivirus", At: at})
	}
	return out, nil
}

// queueNames are the queues of Postfix that zmqstat counts.
var queueNames = []string{"incoming", "active", "deferred", "hold", "corrupt"}

// seedQueues: a migration day, mail for a former server that no longer answers, and a full box.
func (d *Directory) seedQueues(now time.Time) {
	m := func(id, from, to, reason string, ago time.Duration, size int64) admin.QueueMessage {
		return admin.QueueMessage{ID: id, From: from, To: []string{to}, Reason: reason, Time: now.Add(-ago).Truncate(time.Second),
			Size: size, Host: "mx.ancien-hebergeur.test", Received: "mail.exemple.test"}
	}
	timeout := "connect to mx.ancien-hebergeur.test[203.0.113.25]:25: connection timed out"
	d.queues = map[string][]admin.QueueMessage{
		"deferred": {
			m("4B3F2A1C9D", "camille.bernard@exemple.test", "contact@client-ancien.test", timeout, 3*time.Hour, 48213),
			m("7C1E0D5B2A", "louis.moreau@exemple.test", "devis@client-ancien.test", timeout, 2*time.Hour, 1204551),
			m("9A8B7C6D5E", "ines.david@exemple.test", "contact@client-ancien.test", timeout, 95*time.Minute, 15022),
			m("1F2E3D4C5B", "facturation@exemple.test", "compta@fournisseur.test",
				"host mx.fournisseur.test[198.51.100.7] said: 452 4.2.2 Mailbox full", 40*time.Minute, 88120),
		},
		"hold": {m("5D6C7B8A9F", "inconnu@spam.test", "camille.bernard@exemple.test", "held by the content filter", 20*time.Minute, 5021)},
	}
}

func (d *Directory) manageQueue(ctx context.Context, server string) error {
	me, err := d.me(ctx)
	if err != nil {
		return err
	}
	if server != demoServer {
		return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "server with name " + server + " could not be found"}
	}
	if !global(me) {
		return refused("manageMailQueue", "server", server)
	}
	return nil
}

// MailServers: listServer, which the delegated administrator of the demo does not hold.
func (d *Directory) MailServers(ctx context.Context) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !global(me) {
		return nil, nil
	}
	return []string{demoServer}, nil
}

func (d *Directory) QueueCounts(ctx context.Context, server string) ([]admin.QueueCount, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.manageQueue(ctx, server); err != nil {
		return nil, err
	}
	var out []admin.QueueCount
	for _, q := range queueNames {
		out = append(out, admin.QueueCount{Name: q, N: len(d.queues[q])})
	}
	return out, nil
}

func matches(m admin.QueueMessage, f admin.QueueFilter) bool {
	switch f.Field {
	case "":
		return true
	case "id":
		return m.ID == f.Value
	case "from":
		return m.From == f.Value
	case "fromdomain":
		return domainOf(m.From) == f.Value
	case "reason":
		return m.Reason == f.Value
	}
	for _, to := range m.To {
		if (f.Field == "to" && to == f.Value) || (f.Field == "todomain" && domainOf(to) == f.Value) {
			return true
		}
	}
	return false
}

func (d *Directory) Queue(ctx context.Context, server, queue string, scan bool, f admin.QueueFilter, offset, limit int) (admin.QueuePage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.manageQueue(ctx, server); err != nil {
		return admin.QueuePage{}, err
	}
	all := d.queues[queue]
	page := admin.QueuePage{ScannedAt: time.Now().Truncate(time.Second), Total: len(all), Summary: map[string][]admin.QueueTerm{}}
	count := map[string]map[string]int{"todomain": {}, "reason": {}, "from": {}}
	var hits []admin.QueueMessage
	for _, m := range all {
		count["from"][m.From]++
		count["reason"][m.Reason]++
		for _, to := range m.To {
			count["todomain"][domainOf(to)]++
		}
		if matches(m, f) {
			hits = append(hits, m)
		}
	}
	for field, terms := range count {
		for v, n := range terms {
			page.Summary[field] = append(page.Summary[field], admin.QueueTerm{Value: v, N: n})
		}
		slices.SortFunc(page.Summary[field], func(a, b admin.QueueTerm) int { return cmp.Or(b.N-a.N, strings.Compare(a.Value, b.Value)) })
	}
	if offset < len(hits) {
		page.Messages = slices.Clone(hits[offset:min(len(hits), offset+limit)])
	}
	page.More = offset+limit < len(hits)
	return page, nil
}

// QueueAction: as RemoteMailQueue.action, the single id ALL means the whole queue.
func (d *Directory) QueueAction(ctx context.Context, server, queue, op string, ids []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.manageQueue(ctx, server); err != nil {
		return err
	}
	if !slices.Contains([]string{"hold", "release", "delete", "requeue"}, op) {
		return &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "bad op:" + op}
	}
	if len(ids) == 1 && ids[0] == "ALL" {
		d.queues[queue] = nil
		return nil
	}
	// requeue: delivered at once in the demo; hold moves to hold; release back to deferred.
	keep := d.queues[queue][:0:0]
	for _, m := range d.queues[queue] {
		if !slices.Contains(ids, m.ID) {
			keep = append(keep, m)
			continue
		}
		switch op {
		case "hold":
			d.queues["hold"] = append(d.queues["hold"], m)
		case "release":
			d.queues["deferred"] = append(d.queues["deferred"], m)
		}
	}
	d.queues[queue] = keep
	return nil
}

// QueueFlush: the former server still does not answer; the full box has room again.
func (d *Directory) QueueFlush(ctx context.Context, server string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.manageQueue(ctx, server); err != nil {
		return err
	}
	keep := d.queues["deferred"][:0:0]
	for _, m := range d.queues["deferred"] {
		if !strings.Contains(m.Reason, "Mailbox full") {
			keep = append(keep, m)
		}
	}
	d.queues["deferred"] = keep
	return nil
}

// demoSession is an open session of the demo, with its type.
type demoSession struct {
	admin.Session
	Type string
}

// seedSessions: someone in the webmail and on IMAP, and an account locked by failed sign-ins.
func (d *Directory) seedSessions(now time.Time) {
	add := func(typ, name, id string, created, accessed time.Duration) {
		a := d.accounts[name]
		if a == nil {
			return
		}
		d.sessions = append(d.sessions, demoSession{Type: typ, Session: admin.Session{AccountID: a.ID, Account: name, ID: id,
			Created: now.Add(-created).Truncate(time.Second), Accessed: now.Add(-accessed).Truncate(time.Second)}})
	}
	add("soap", "camille.bernard@exemple.test", "s-101", 3*time.Hour, 2*time.Minute)
	add("soap", "camille.bernard@exemple.test", "s-102", 40*time.Minute, 30*time.Second)
	add("imap", "camille.bernard@exemple.test", "i-201", 26*time.Hour, 5*time.Minute)
	add("imap", "louis.moreau@exemple.test", "i-202", 2*time.Hour, 10*time.Minute)
	for _, a := range d.accounts {
		if a.Attrs.Get("zimbraAccountStatus") == "lockout" {
			locked := now.Add(-25 * time.Minute)
			a.Attrs.Set("zimbraPasswordLockoutLockedTime", locked.UTC().Format("20060102150405Z"))
			for i := range 10 {
				a.Attrs["zimbraPasswordLockoutFailureTime"] = append(a.Attrs["zimbraPasswordLockoutFailureTime"],
					locked.Add(-time.Duration(i)*time.Minute).UTC().Format("20060102150405.000Z"))
			}
		}
	}
}

// Sessions: getSessions on the server, the global administrator's only. The admin sessions are the
// demo's live tokens, the console's included, as on a real mailboxd.
func (d *Directory) Sessions(ctx context.Context, typ string) ([]admin.Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	me, err := d.me(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"soap", "imap", "admin"}, typ) {
		return nil, &admin.Invalid{Code: "service.INVALID_REQUEST", Reason: "invalid session type: " + typ}
	}
	if !global(me) {
		return nil, refused("getSessions", "server", demoServer)
	}
	var out []admin.Session
	if typ == "admin" {
		for t, name := range d.tokens {
			if a := d.accounts[name]; a != nil {
				out = append(out, admin.Session{AccountID: a.ID, Account: name, ID: "a-" + t[:6], Created: time.Now().Truncate(time.Second),
					Accessed: time.Now().Truncate(time.Second)})
			}
		}
	}
	for _, s := range d.sessions {
		if s.Type == typ {
			out = append(out, s.Session)
		}
	}
	slices.SortFunc(out, func(a, b admin.Session) int {
		return cmp.Or(strings.Compare(a.Account, b.Account), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

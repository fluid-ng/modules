// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// GetServiceStatusResponse as JAXB writes it (soap/admin/type/ServiceStatus): server, service and t
// as attributes, the state, 1 or 0, as the value.
func TestAdminServiceStatus(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetServiceStatus": `{"timezone":{"id":"Europe/Paris","displayName":"CET"},"status":[
			{"server":"mail.f.test","service":"mailbox","t":1762560000,"_content":"1"},
			{"server":"mail.f.test","service":"antivirus","t":1762560000,"_content":"0"}]}`,
	})
	got, err := s.ServiceStatus(admin.WithToken(context.Background(), "j"))
	if err != nil {
		t.Fatal(err)
	}
	want := []admin.ServiceState{{Server: "mail.f.test", Service: "mailbox", Up: true, At: time.Unix(1762560000, 0)},
		{Server: "mail.f.test", Service: "antivirus", At: time.Unix(1762560000, 0)}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("services = %+v", got)
	}
	if len(f.got["GetServiceStatus"]) > 1 {
		t.Errorf("requête = %v", f.got["GetServiceStatus"])
	}
	// No logger on the monitoring host: no status at all, which is not an error.
	f.answers["GetServiceStatus"] = `{"timezone":{"id":"UTC"}}`
	if got, err = s.ServiceStatus(admin.WithToken(context.Background(), "j")); err != nil || len(got) != 0 {
		t.Errorf("sans logger : %v, %v", got, err)
	}
}

// The queues, as the handlers of zm-mailbox read and write them (GetMailQueueInfo, GetMailQueue,
// MailQueueAction, MailQueueFlush): the server by name, the query element always there.
func TestAdminQueueShapes(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetAllServers":    `{"server":[{"name":"mta.f.test","id":"s1"}]}`,
		"GetMailQueueInfo": `{"server":[{"name":"mta.f.test","queue":[{"name":"deferred","n":"4"},{"name":"hold","n":1}]}]}`,
		"GetMailQueue": `{"server":[{"name":"mta.f.test","queue":[{"name":"deferred","time":1762560000000,"scan":false,"total":4,"more":true,
			"qs":[{"type":"todomain","qsi":[{"n":2,"t":"client.test"}]}],
			"qi":[{"id":"4B3F2A1C9D","from":"a@f.test","to":"b@client.test,c@client.test","time":"1762559000000","size":"48213","reason":"connection timed out"}]}]}]}`,
		"MailQueueAction": `{}`,
		"MailQueueFlush":  `{}`,
	})
	ctx := admin.WithToken(context.Background(), "j")
	if got, err := s.MailServers(ctx); err != nil || len(got) != 1 || got[0] != "mta.f.test" || f.got["GetAllServers"]["service"] != "mta" {
		t.Errorf("serveurs = %v, %v, %v", got, err, f.got["GetAllServers"])
	}
	counts, err := s.QueueCounts(ctx, "mta.f.test")
	if err != nil || len(counts) != 2 || counts[0] != (admin.QueueCount{Name: "deferred", N: 4}) || counts[1].N != 1 {
		t.Errorf("comptes = %+v, %v", counts, err)
	}
	p, err := s.Queue(ctx, "mta.f.test", "deferred", true, admin.QueueFilter{Field: "todomain", Value: "client.test"}, 30, 30)
	if err != nil {
		t.Fatal(err)
	}
	m := p.Messages[0]
	if p.Total != 4 || !p.More || len(p.Messages) != 1 || m.ID != "4B3F2A1C9D" || len(m.To) != 2 || m.Size != 48213 ||
		!m.Time.Equal(time.UnixMilli(1762559000000)) || !p.ScannedAt.Equal(time.UnixMilli(1762560000000)) || p.Summary["todomain"][0].N != 2 {
		t.Errorf("file = %+v", p)
	}
	delete(f.got["GetMailQueue"], "_jsns")
	b, _ := json.Marshal(f.got["GetMailQueue"])
	if got := string(b); got != `{"server":{"name":"mta.f.test","queue":{"name":"deferred","query":{"field":[{"match":[{"value":"client.test"}],"name":"todomain"}],"limit":30,"offset":30},"scan":"1","wait":3}}}` {
		t.Errorf("GetMailQueue = %s", got)
	}
	if err := s.QueueAction(ctx, "mta.f.test", "deferred", "delete", []string{"4B3F2A1C9D"}); err != nil {
		t.Fatal(err)
	}
	delete(f.got["MailQueueAction"], "_jsns")
	b, _ = json.Marshal(f.got["MailQueueAction"])
	if got := string(b); got != `{"server":{"name":"mta.f.test","queue":{"action":{"_content":"4B3F2A1C9D","by":"id","op":"delete"},"name":"deferred"}}}` {
		t.Errorf("MailQueueAction = %s", got)
	}
	if err := s.QueueFlush(ctx, "mta.f.test"); err != nil {
		t.Fatal(err)
	}
	if srv, _ := f.got["MailQueueFlush"]["server"].(map[string]any); srv["name"] != "mta.f.test" {
		t.Errorf("MailQueueFlush = %v", f.got["MailQueueFlush"])
	}
}

// GetSessions: no filter by account in the handler; each s carries zid, name, sid, and its dates
// in milliseconds (Session.getCreationTime, getLastAccessTime).
func TestAdminSessions(t *testing.T) {
	f, s := newFakeAdmin(t, map[string]string{
		"GetSessions": `{"more":false,"total":2,"s":[{"zid":"u1","name":"a@f.test","sid":"101","cd":1762550000000,"ld":"1762559000000"},
			{"zid":"u2","name":"b@f.test","sid":"102","cd":1762551000000,"ld":1762551000000}]}`,
	})
	got, err := s.Sessions(admin.WithToken(context.Background(), "j"), "imap")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (admin.Session{AccountID: "u1", Account: "a@f.test", ID: "101", Created: time.UnixMilli(1762550000000),
		Accessed: time.UnixMilli(1762559000000)}) {
		t.Errorf("sessions = %+v", got)
	}
	req := f.got["GetSessions"]
	if req["type"] != "imap" || req["refresh"] != "1" || req["limit"] != float64(maxSessions) {
		t.Errorf("requête = %v", req)
	}
}

// A scan asked while another runs is refused by the server (RemoteMailQueue.startScan:
// ALREADY_IN_PROGRESS): the queue is read as it stands, and the page says the server is still on it.
func TestAdminQueueScanAlreadyRunning(t *testing.T) {
	f, s := newFakeAdmin(t, nil)
	f.by = map[string]func(map[string]any) string{"GetMailQueue": func(body map[string]any) string {
		srv, _ := body["server"].(map[string]any)
		q, _ := srv["queue"].(map[string]any)
		if q["scan"] == "1" {
			return "FAULT service.ALREADY_IN_PROGRESS scan server=mta.f.test queue=deferred"
		}
		return `{"server":[{"name":"mta.f.test","queue":[{"name":"deferred","scan":true,"total":0}]}]}`
	}}
	ctx := admin.WithToken(context.Background(), "j")
	p, err := s.Queue(ctx, "mta.f.test", "deferred", true, admin.QueueFilter{}, 0, 30)
	if err != nil || !p.Scanning || len(f.calls["GetMailQueue"]) != 2 {
		t.Fatalf("file = %+v, %v, %d appels", p, err, len(f.calls["GetMailQueue"]))
	}
	// Without a scan asked, the fault is the caller's: nothing is tried again.
	f.by["GetMailQueue"] = func(map[string]any) string { return "FAULT service.ALREADY_IN_PROGRESS en cours" }
	if _, err := s.Queue(ctx, "mta.f.test", "deferred", false, admin.QueueFilter{}, 0, 30); err == nil || len(f.calls["GetMailQueue"]) != 3 {
		t.Errorf("sans lecture demandée : %v, %d appels", err, len(f.calls["GetMailQueue"]))
	}
	// Another fault, scan asked: the caller's too.
	f.by["GetMailQueue"] = func(map[string]any) string { return "FAULT service.FAILURE exception occurred searching mail queue" }
	if _, err := s.Queue(ctx, "mta.f.test", "deferred", true, admin.QueueFilter{}, 0, 30); err == nil || len(f.calls["GetMailQueue"]) != 4 {
		t.Errorf("autre faute : %v, %d appels", err, len(f.calls["GetMailQueue"]))
	}
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

// Supervision (docs/admin/conception.md, § 4, slice 3), through the administration API:
// GetServiceStatus of zm-mailbox (service/admin), which the monitoring host answers, and the mail
// queues (GetMailQueueInfo, GetMailQueue, MailQueueAction, MailQueueFlush), which mailboxd reads on
// the MTA through its remote manager.

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/admin"
)

// ServiceStatus reads the services of every server. Each status is a ServiceStatus of the
// response: server, service, t (seconds) and 1 or 0 as its value.
func (s *AdminStore) ServiceStatus(ctx context.Context) ([]admin.ServiceState, error) {
	var rep struct {
		Status []struct {
			Server  string          `json:"server"`
			Service string          `json:"service"`
			T       json.RawMessage `json:"t"`
			Content json.RawMessage `json:"_content"`
		} `json:"status"`
	}
	if err := s.call(ctx, "GetServiceStatus", map[string]any{}, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.ServiceState, 0, len(rep.Status))
	for _, x := range rep.Status {
		st := admin.ServiceState{Server: x.Server, Service: x.Service, Up: text(x.Content) == "1"}
		if t, err := strconv.ParseInt(text(x.T), 10, 64); err == nil && t > 0 {
			st.At = time.Unix(t, 0)
		}
		out = append(out, st)
	}
	return out, nil
}

// MailServers lists the servers with the mta service that the administrator may list (listServer).
func (s *AdminStore) MailServers(ctx context.Context) ([]string, error) {
	var rep struct {
		Server []adminObject `json:"server"`
	}
	if err := s.call(ctx, "GetAllServers", map[string]any{"service": "mta"}, &rep); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rep.Server))
	for _, x := range rep.Server {
		out = append(out, x.Name)
	}
	return out, nil
}

// QueueCounts reads GetMailQueueInfoResponse: server, then one queue element per queue, its count as n.
func (s *AdminStore) QueueCounts(ctx context.Context, server string) ([]admin.QueueCount, error) {
	var rep struct {
		Server one[struct {
			Queue []struct {
				Name string          `json:"name"`
				N    json.RawMessage `json:"n"`
			} `json:"queue"`
		}] `json:"server"`
	}
	if err := s.call(ctx, "GetMailQueueInfo", map[string]any{"server": map[string]any{"name": server}}, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.QueueCount, 0, len(rep.Server.v.Queue))
	for _, q := range rep.Server.v.Queue {
		n, _ := strconv.Atoi(text(q.N))
		out = append(out, admin.QueueCount{Name: q.Name, N: n})
	}
	return out, nil
}

// Queue reads GetMailQueueResponse. The query element is required by the handler, even empty; the
// summary (qs) counts the whole queue, the items (qi) are the page. Times are in milliseconds.
//
// A reading is a background scan on the MTA (zmqstat, through the remote manager), which empties the
// server's index of the queue first: while it runs, the page is short or empty, and the response says
// scan. A second scan asked meanwhile is refused (RemoteMailQueue.startScan: ALREADY_IN_PROGRESS):
// the queue is then read as it stands, still scanning.
func (s *AdminStore) Queue(ctx context.Context, server, queue string, scan bool, filter admin.QueueFilter, offset, limit int) (admin.QueuePage, error) {
	p, err := s.queue(ctx, server, queue, scan, filter, offset, limit)
	var f *Fault
	if scan && errors.As(err, &f) && f.Code == "service.ALREADY_IN_PROGRESS" {
		return s.queue(ctx, server, queue, false, filter, offset, limit)
	}
	return p, err
}

func (s *AdminStore) queue(ctx context.Context, server, queue string, scan bool, filter admin.QueueFilter, offset, limit int) (admin.QueuePage, error) {
	query := map[string]any{"offset": offset, "limit": limit}
	if filter.Field != "" {
		query["field"] = []map[string]any{{"name": filter.Field, "match": []map[string]any{{"value": filter.Value}}}}
	}
	q := map[string]any{"name": queue, "query": query, "scan": "0"}
	if scan {
		q["scan"], q["wait"] = "1", 3
	}
	var rep struct {
		Server one[struct {
			Queue one[struct {
				Time  json.RawMessage `json:"time"`
				Scan  flag            `json:"scan"`
				Total json.RawMessage `json:"total"`
				More  flag            `json:"more"`
				QS    []struct {
					Type string `json:"type"`
					QSI  []struct {
						N json.RawMessage `json:"n"`
						T string          `json:"t"`
					} `json:"qsi"`
				} `json:"qs"`
				QI []map[string]json.RawMessage `json:"qi"`
			}] `json:"queue"`
		}] `json:"server"`
	}
	if err := s.call(ctx, "GetMailQueue", map[string]any{"server": map[string]any{"name": server, "queue": q}}, &rep); err != nil {
		return admin.QueuePage{}, err
	}
	r := rep.Server.v.Queue.v
	page := admin.QueuePage{Scanning: bool(r.Scan), More: bool(r.More), Summary: map[string][]admin.QueueTerm{}}
	page.Total, _ = strconv.Atoi(text(r.Total))
	if ms, err := strconv.ParseInt(text(r.Time), 10, 64); err == nil && ms > 0 {
		page.ScannedAt = time.UnixMilli(ms)
	}
	for _, qs := range r.QS {
		for _, it := range qs.QSI {
			n, _ := strconv.Atoi(text(it.N))
			page.Summary[qs.Type] = append(page.Summary[qs.Type], admin.QueueTerm{Value: it.T, N: n})
		}
	}
	for _, it := range r.QI {
		m := admin.QueueMessage{ID: text(it["id"]), From: text(it["from"]), Reason: text(it["reason"]), Host: text(it["host"]),
			Received: text(it["received"])}
		for _, to := range strings.Split(text(it["to"]), ",") {
			if to = strings.TrimSpace(to); to != "" {
				m.To = append(m.To, to)
			}
		}
		if ms, err := strconv.ParseInt(text(it["time"]), 10, 64); err == nil && ms > 0 {
			m.Time = time.UnixMilli(ms)
		}
		m.Size, _ = strconv.ParseInt(text(it["size"]), 10, 64)
		page.Messages = append(page.Messages, m)
	}
	return page, nil
}

// QueueAction sends the ids, comma-separated, by="id". The handler reads the single id ALL as the
// whole queue: callers check their ids.
func (s *AdminStore) QueueAction(ctx context.Context, server, queue, op string, ids []string) error {
	return s.call(ctx, "MailQueueAction", map[string]any{"server": map[string]any{"name": server, "queue": map[string]any{
		"name": queue, "action": map[string]any{"op": op, "by": "id", "_content": strings.Join(ids, ",")}}}}, nil)
}

// QueueFlush: postqueue -f on that server.
func (s *AdminStore) QueueFlush(ctx context.Context, server string) error {
	return s.call(ctx, "MailQueueFlush", map[string]any{"server": map[string]any{"name": server}}, nil)
}

// Sessions reads GetSessionsResponse: one s element per session, its dates in milliseconds. The
// handler has no filter by account: all the sessions of that type come, and the caller picks.
func (s *AdminStore) Sessions(ctx context.Context, sessionType string) ([]admin.Session, error) {
	var rep struct {
		S []struct {
			ZID  string          `json:"zid"`
			Name string          `json:"name"`
			SID  string          `json:"sid"`
			CD   json.RawMessage `json:"cd"`
			LD   json.RawMessage `json:"ld"`
		} `json:"s"`
	}
	if err := s.call(ctx, "GetSessions", map[string]any{"type": sessionType, "sortBy": "nameAsc", "offset": 0, "limit": maxSessions,
		"refresh": "1"}, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.Session, 0, len(rep.S))
	for _, x := range rep.S {
		se := admin.Session{AccountID: x.ZID, Account: x.Name, ID: x.SID}
		if ms, err := strconv.ParseInt(text(x.CD), 10, 64); err == nil && ms > 0 {
			se.Created = time.UnixMilli(ms)
		}
		if ms, err := strconv.ParseInt(text(x.LD), 10, 64); err == nil && ms > 0 {
			se.Accessed = time.UnixMilli(ms)
		}
		out = append(out, se)
	}
	return out, nil
}

// maxSessions bounds one reading of the sessions of a type: the sessions past it are not read, so an
// account's may be missing on a server that holds more (docs/admin/console.md says so).
const maxSessions = 20000

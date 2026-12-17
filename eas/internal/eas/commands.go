// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// text gives the content of an element, opaque included, or "" if it is absent.
func text(root *wbxml.Element, name string) string {
	return string(contentOf(root.Find(name)))
}

func contentOf(el *wbxml.Element) []byte {
	if el == nil {
		return nil
	}
	var b bytes.Buffer
	for _, c := range el.Children {
		switch v := c.(type) {
		case wbxml.Text:
			b.WriteString(string(v))
		case wbxml.Opaque:
			b.Write(v)
		}
	}
	return b.Bytes()
}

// provision answers the Provision command. No policy is imposed (status 2 of Policy), as in SOGo, so
// an ordinary Provision carries no PolicyKey. A pending remote wipe is delivered here: the response
// carries an empty RemoteWipe, and the device's next Provision acknowledges it with a status, which
// clears it (server.go forces the device to Provision with a 449 while a wipe is pending). A full
// wipe is the only kind at 14.1; account-only needs 16.1 and is refused earlier, at RequestWipe.
func (s *Server) provision(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageProvision
	acked := false
	if rq.doc != nil {
		if rw := rq.doc.Find("RemoteWipe"); rw != nil {
			acked = true
			if text(rw, "Status") == "1" {
				if err := s.store.ClearWipe(rq.owner, rq.device); err != nil {
					return nil, err
				}
			}
		}
	}
	if !acked {
		kind, err := s.store.WipePending(rq.owner, rq.device)
		if err != nil {
			return nil, err
		}
		if kind == WipeFull {
			// A server response's RemoteWipe has no children (MS-ASPROV §2.2.2.54).
			return wbxml.E(p, "Provision", e(p, "Status", "1"), wbxml.E(p, "RemoteWipe")), nil
		}
	}
	return wbxml.E(p, "Provision", e(p, "Status", "1"), wbxml.E(p, "Policies", wbxml.E(p, "Policy",
		e(p, "PolicyType", "MS-EAS-Provisioning-WBXML"), e(p, "Status", "2")))), nil
}

func byID(l []Folder) map[string]Folder {
	m := make(map[string]Folder, len(l))
	for _, d := range l {
		m[d.ID] = d
	}
	return m
}

// folderSync compares the account's hierarchy with the one sent to the device.
func (s *Server) folderSync(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageFolderHierarchy
	key := text(rq.doc, "SyncKey")
	list, err := s.src.Folders(rq.ctx)
	if err != nil {
		return nil, err
	}
	a, write, release, err := s.store.Open(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	defer release()

	var base map[string]Folder
	switch {
	case key == "":
		return wbxml.E(p, "FolderSync", e(p, "Status", "9")), nil
	case key == "0":
		*a = Device{Key: "0", Collections: map[string]*Collection{}}
	case key == a.Key:
		base = a.Folders
	case key == a.PrevKey:
		base = a.PrevFolders
	default:
		return wbxml.E(p, "FolderSync", e(p, "Status", "9")), nil
	}

	var changes []wbxml.Node
	current := byID(list)
	for _, d := range list {
		old, ok := base[d.ID]
		if ok && old == d {
			continue
		}
		name := "Add"
		if ok {
			name = "Update"
		}
		changes = append(changes, wbxml.E(p, name, e(p, "ServerId", d.ID), e(p, "ParentId", d.Parent),
			e(p, "DisplayName", d.Name), e(p, "Type", strconv.Itoa(d.Type))))
	}
	for _, id := range folderIDs(base) {
		if _, ok := current[id]; !ok {
			changes = append(changes, wbxml.E(p, "Delete", e(p, "ServerId", id)))
			delete(a.Collections, id)
		}
	}
	response := key
	if len(changes) > 0 {
		a.PrevKey, a.PrevFolders = key, base
		a.Folders = current
		a.Key = nextKey(key)
		response = a.Key
		if err := write(); err != nil {
			return nil, err
		}
	}
	nodes := append([]wbxml.Node{e(p, "Count", strconv.Itoa(len(changes)))}, changes...)
	return wbxml.E(p, "FolderSync", e(p, "Status", "1"), e(p, "SyncKey", response), wbxml.E(p, "Changes", nodes...)), nil
}

func folderIDs(m map[string]Folder) []string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}

// filterStart turns a FilterType into a date; the values come from MS-ASCMD, as in SOGo.
func filterStart(filter string) time.Time {
	days := map[string]int{"1": 1, "2": 3, "3": 7, "4": 14, "5": 30, "6": 90, "7": 180}[filter]
	if days == 0 {
		return time.Time{}
	}
	return time.Now().AddDate(0, 0, -days)
}

// toSend takes out of a delta what the device does not know and need not forget, and puts the
// newest messages first.
func toSend(delta *Delta, known map[string]string) []Change {
	var out []Change
	for _, id := range delta.Deleted {
		if _, ok := known[id]; ok {
			out = append(out, Change{ID: id, Removed: true})
		}
	}
	present := slices.Clone(delta.Present)
	slices.SortFunc(present, func(a, b string) int {
		x, _ := strconv.Atoi(a)
		y, _ := strconv.Atoi(b)
		return y - x
	})
	removed := make(map[string]bool, len(delta.Deleted))
	for _, id := range delta.Deleted {
		removed[id] = true
	}
	for _, id := range present {
		if !removed[id] {
			out = append(out, Change{ID: id})
		}
	}
	return out
}

// estimate answers GetItemEstimate.
func (s *Server) estimate(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageGetItemEstimate
	a, err := s.store.Read(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	var responses []wbxml.Node
	estimates := rq.doc.FindAll("Collection")
	if len(estimates) > maxCollections {
		return nil, errTooMany
	}
	for _, col := range estimates {
		id, key := text(col, "CollectionId"), text(col, "SyncKey")
		c := a.Collections[id]
		status := "1"
		switch {
		case a.Folders[id] == (Folder{}):
			status = "2"
		case key == "0" || c == nil:
			status = "3"
		case key != c.Key:
			status = "4"
		}
		if status != "1" {
			responses = append(responses, wbxml.E(p, "Response", e(p, "Status", status),
				wbxml.E(p, "Collection", e(p, "CollectionId", id))))
			continue
		}
		n := len(c.Pending)
		if n == 0 {
			delta, err := s.src.Changes(rq.ctx, id, c.Token, filterStart(c.Options.Filter))
			if errors.Is(err, mail.ErrNotFound) || errors.Is(err, ErrResync) {
				status := "2"
				if errors.Is(err, ErrResync) {
					status = "4"
				}
				responses = append(responses, wbxml.E(p, "Response", e(p, "Status", status),
					wbxml.E(p, "Collection", e(p, "CollectionId", id))))
				continue
			}
			if err != nil {
				return nil, err
			}
			n = len(toSend(delta, c.Known))
		}
		responses = append(responses, wbxml.E(p, "Response", e(p, "Status", "1"), wbxml.E(p, "Collection",
			e(p, "Class", classOf(a.Folders[id].Type)), e(p, "CollectionId", id), e(p, "Estimate", strconv.Itoa(n)))))
	}
	return wbxml.E(p, "GetItemEstimate", responses...), nil
}

// ping waits for a folder to change. SOGo polls each folder at a fixed interval; here the front's
// long NoOp wakes the loop, which then reads the folders again.
func (s *Server) ping(rq *request) (*wbxml.Element, error) {
	p := wbxml.PagePing
	heartbeat := 0
	var folders []string
	if rq.doc != nil {
		heartbeat, _ = strconv.Atoi(text(rq.doc, "HeartbeatInterval"))
		list := rq.doc.FindAll("Folder")
		if len(list) > maxPingFolders {
			return wbxml.E(p, "Ping", e(p, "Status", "6")), nil // too many folders monitored
		}
		for _, f := range list {
			folders = append(folders, text(f, "Id"))
		}
	}

	a, write, release, err := s.store.Open(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	empty := len(folders) == 0
	if empty {
		// An empty Ping takes the list of the previous one; without it, the client must send it
		// again. A folder gone since then is dropped: a device that learnt it from FolderSync sends
		// no new list, and status 7 would send it round in circles.
		folders, heartbeat = slices.Clone(a.PingFolders), a.PingHeartbeat
		folders = slices.DeleteFunc(folders, func(id string) bool { return a.Folders[id] == (Folder{}) })
		if len(folders) == 0 {
			release()
			return wbxml.E(p, "Ping", e(p, "Status", "3")), nil
		}
	}
	if heartbeat == 0 {
		heartbeat = a.PingHeartbeat // a device may send its folders alone
	}
	s.logger.Info("eas: ping", "folders", strings.Join(folders, ","), "heartbeat", heartbeat, "resumed", empty)
	// SOGo silently raises a heartbeat that is too short, and the client waits longer than it
	// thinks. The specification asks for status 5 with the bound, in both directions.
	if bound := max(s.MinHeartbeat, min(heartbeat, s.MaxHeartbeat)); heartbeat == 0 || bound != heartbeat {
		if heartbeat == 0 {
			bound = s.MaxHeartbeat
		}
		release()
		return wbxml.E(p, "Ping", e(p, "Status", "5"), e(p, "HeartbeatInterval", strconv.Itoa(bound))), nil
	}
	for _, id := range folders {
		if a.Folders[id] == (Folder{}) {
			release()
			return wbxml.E(p, "Ping", e(p, "Status", "7")), nil
		}
	}
	if !slices.Equal(folders, a.PingFolders) || heartbeat != a.PingHeartbeat {
		a.PingFolders, a.PingHeartbeat = folders, heartbeat
		if err := write(); err != nil {
			release()
			return nil, err
		}
	}
	release()

	ctx, cancel := context.WithTimeout(rq.ctx, time.Duration(heartbeat)*time.Second)
	defer cancel()
	key := rq.owner + "\x00" + rq.device
	mine := &pinger{cancel: cancel}
	s.mu.Lock()
	replacing := s.pings[key] != nil
	// One Ping holds a long Zimbra wait, and the webmail shares the account's session budget: an
	// account that invents DeviceIds could otherwise open a Ping under each. A new device beyond the
	// limit is answered at once, with no change, rather than given a long-lived wait.
	if !replacing && s.pingsByAccount[rq.owner] >= maxPingsPerAccount {
		s.mu.Unlock()
		return wbxml.E(p, "Ping", e(p, "Status", "1")), nil
	}
	if other := s.pings[key]; other != nil {
		other.cancel() // one Ping per device: the new one replaces the old one
	}
	s.pings[key] = mine
	if !replacing {
		s.pingsByAccount[rq.owner]++
	}
	state := s.waits[key]
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if _, ok := s.waits[key]; !ok && len(s.waits) >= maxWaits {
			for k := range s.waits { // bounded: drop one arbitrary wait to make room
				delete(s.waits, k)
				break
			}
		}
		s.waits[key] = state
		// Release the account's slot only if this call still owns the device's Ping: a newer Ping for
		// the same device may have taken it over.
		if s.pings[key] == mine {
			delete(s.pings, key)
			if s.pingsByAccount[rq.owner]--; s.pingsByAccount[rq.owner] <= 0 {
				delete(s.pingsByAccount, rq.owner)
			}
		}
		s.mu.Unlock()
	}()

	for ctx.Err() == nil {
		changes, hierarchyChanged, err := s.changedFolders(ctx, rq, folders)
		switch {
		case errors.Is(err, mail.ErrSession):
			return nil, err
		case err != nil && ctx.Err() == nil:
			// A passing failure must not send the device into a series of errors.
			s.logger.Warn("eas: Ping scan", "error", err)
		case hierarchyChanged:
			return wbxml.E(p, "Ping", e(p, "Status", "7")), nil
		case len(changes) > 0:
			var nodes []wbxml.Node
			for _, id := range changes {
				nodes = append(nodes, e(p, "Folder", id))
			}
			return wbxml.E(p, "Ping", e(p, "Status", "2"), wbxml.E(p, "Folders", nodes...)), nil
		}
		if _, err := s.src.WaitForChange(ctx, &state); err != nil && ctx.Err() == nil {
			if errors.Is(err, mail.ErrSession) {
				return nil, err
			}
			s.logger.Warn("eas: wait", "error", err)
			pause(ctx, 5*time.Second)
		}
	}
	if rq.ctx.Err() != nil {
		return nil, rq.ctx.Err()
	}
	return wbxml.E(p, "Ping", e(p, "Status", "1")), nil
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// changedFolders reads the folders of a Ping again, and says if the hierarchy moved: for that, SOGo
// waits for the next FolderSync, which an idle device does not start on its own.
func (s *Server) changedFolders(ctx context.Context, rq *request, folders []string) ([]string, bool, error) {
	a, err := s.store.Read(rq.owner, rq.device)
	if err != nil {
		return nil, false, err
	}
	list, err := s.src.Folders(ctx)
	if err != nil {
		return nil, false, err
	}
	if !maps.Equal(byID(list), a.Folders) {
		return nil, true, nil
	}
	var out []string
	device := rq.owner + "\x00" + rq.device
	for _, id := range folders {
		c := a.Collections[id]
		if c == nil {
			continue
		}
		change := ""
		if len(c.Pending) > 0 {
			change = c.Key + "/pending"
		} else {
			delta, err := s.src.Changes(ctx, id, c.Token, filterStart(c.Options.Filter))
			switch {
			case errors.Is(err, mail.ErrNotFound):
				return nil, true, nil
			case errors.Is(err, ErrResync):
				change = c.Key + "/resync" // the next Sync will reset it
			case err != nil:
				return nil, false, err
			case len(toSend(delta, c.Known)) > 0:
				change = c.Key + "/" + delta.Token
			}
		}
		if change != "" && s.firstNotice(device, id, change) {
			out = append(out, id)
		}
	}
	return out, false, nil
}

// noticeRepeat is how long a device may ignore a change before hearing of it again: a response may
// have been lost.
const noticeRepeat = 5 * time.Minute

// notice is the last change a device heard of in a folder.
type notice struct {
	change string
	at     time.Time
}

// firstNotice says whether to tell a device about a change. A device that does not synchronise a
// folder at once, Mail being busy or stuck, would otherwise get the same answer to every Ping, and
// ask again two seconds later.
func (s *Server) firstNotice(device, folder, change string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := device + "\x00" + folder
	if n := s.notices[key]; n.change == change && time.Since(n.at) < noticeRepeat {
		return false
	}
	if _, ok := s.notices[key]; !ok && len(s.notices) >= maxNotices {
		s.evictNotices()
	}
	s.notices[key] = notice{change, time.Now()}
	return true
}

// evictNotices makes room in the notices map: stale entries first, then one arbitrary entry.
// Called under s.mu. Losing a notice only lets a change be told to a device twice.
func (s *Server) evictNotices() {
	for k, n := range s.notices {
		if time.Since(n.at) >= noticeRepeat {
			delete(s.notices, k)
		}
	}
	if len(s.notices) < maxNotices {
		return
	}
	for k := range s.notices {
		delete(s.notices, k)
		break
	}
}

// operations answers Fetch in ItemOperations: an attachment, or a whole message.
func (s *Server) operations(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageItemOperations
	var responses []wbxml.Node
	budget := s.MaxResponseSize
	fetches := rq.doc.FindAll("Fetch")
	if len(fetches) > maxFetches {
		return nil, errTooMany
	}
	for _, f := range fetches {
		if budget <= 0 {
			responses = append(responses, wbxml.E(p, "Fetch", e(p, "Status", "11")))
			continue
		}
		if ref := text(f, "FileReference"); ref != "" {
			n, err := s.readAttachment(rq.ctx, ref, text(f, "Range"), budget)
			if err != nil {
				return nil, err
			}
			budget -= weight([]wbxml.Node{n})
			responses = append(responses, n)
			continue
		}
		// A search names its results by LongId, and iOS reads them back that way.
		long := text(f, "LongId")
		id := text(f, "ServerId")
		if long != "" {
			id = long
		}
		m, err := s.src.Message(rq.ctx, id)
		if errors.Is(err, mail.ErrNotFound) || errors.Is(err, ErrMessage) {
			responses = append(responses, wbxml.E(p, "Fetch", e(p, "Status", "6"), e(wbxml.PageAirSync, "ServerId", id)))
			continue
		}
		if err != nil {
			return nil, err
		}
		d, err := messageData(rq.ctx, s.src, m, readOptions(f, Options{Body: "1"}))
		if err != nil {
			return nil, err
		}
		budget -= weight(d)
		if long != "" {
			responses = append(responses, wbxml.E(p, "Fetch", e(p, "Status", "1"), e(wbxml.PageAirSync, "Class", "Email"),
				e(wbxml.PageSearch, "LongId", long), wbxml.E(p, "Properties", d...)))
			continue
		}
		responses = append(responses, wbxml.E(p, "Fetch", e(p, "Status", "1"),
			e(wbxml.PageAirSync, "CollectionId", text(f, "CollectionId")), e(wbxml.PageAirSync, "ServerId", id),
			wbxml.E(p, "Properties", d...)))
	}
	return wbxml.E(p, "ItemOperations", e(p, "Status", "1"), wbxml.E(p, "Response", responses...)), nil
}

// readAttachment serves an attachment. budget bounds what it may weigh, base64 included.
func (s *Server) readAttachment(ctx context.Context, ref, rangeSpec string, budget int) (*wbxml.Element, error) {
	p := wbxml.PageItemOperations
	base := wbxml.PageAirSyncBase
	msg, part, ok := strings.Cut(ref, "/")
	fail := func(status string) *wbxml.Element {
		return wbxml.E(p, "Fetch", e(p, "Status", status), e(base, "FileReference", ref))
	}
	if !ok {
		return fail("15"), nil
	}
	att, err := s.src.Attachment(ctx, msg, part)
	if errors.Is(err, mail.ErrNotFound) {
		return fail("6"), nil
	}
	if err != nil {
		return nil, err
	}
	defer att.Body.Close()
	b, tooBig, err := readLimited(att.Body, base64.StdEncoding.DecodedLen(budget))
	if err != nil {
		return nil, err
	}
	if tooBig {
		return fail("11"), nil
	}
	typ, _, _ := strings.Cut(att.Type, ";") // Zimbra leaves name=… there
	props := []wbxml.Node{e(base, "ContentType", strings.TrimSpace(typ))}
	if rangeSpec != "" {
		start, end, err := parseRange(rangeSpec, len(b))
		if err != nil {
			return fail("8"), nil
		}
		props = append(props, e(p, "Range", fmt.Sprintf("%d-%d", start, end)), e(p, "Total", strconv.Itoa(len(b))))
		b = b[start : end+1]
	}
	props = append(props, e(p, "Data", base64.StdEncoding.EncodeToString(b)))
	return wbxml.E(p, "Fetch", e(p, "Status", "1"), e(base, "FileReference", ref), wbxml.E(p, "Properties", props...)), nil
}

// parseRange reads "start-end", both included, and brings the end back to the size of the file.
func parseRange(s string, size int) (int, int, error) {
	a, b, ok := strings.Cut(s, "-")
	start, err1 := strconv.Atoi(a)
	end, err2 := strconv.Atoi(b)
	if !ok || err1 != nil || err2 != nil || start < 0 || start > end || start >= size {
		return 0, 0, fmt.Errorf("unreadable range: %q", s)
	}
	return start, min(end, size-1), nil
}

// moveItems answers MoveItems. Zimbra keeps the identifier of a moved message, which avoids the
// detour of SOGo, whose IMAP UIDs change from folder to folder.
func (s *Server) moveItems(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageMove
	a, write, release, err := s.store.Open(rq.owner, rq.device)
	if err != nil {
		return nil, err
	}
	defer release()
	var responses []wbxml.Node
	moves := rq.doc.FindAll("Move")
	if len(moves) > maxMoves {
		return nil, errTooMany
	}
	for _, mv := range moves {
		id, src, dst := text(mv, "SrcMsgId"), text(mv, "SrcFldId"), text(mv, "DstFldId")
		s.logger.Info("eas: move", "id", id, "from", src, "to", dst)
		r := []wbxml.Node{e(p, "SrcMsgId", id)}
		var err error
		if classOf(a.Folders[src].Type) == classCalendar {
			err = s.src.MoveAppointment(rq.ctx, id, dst)
		} else {
			err = s.src.Move(rq.ctx, id, dst)
		}
		switch {
		case errors.Is(err, mail.ErrNotFound):
			r = append(r, e(p, "Status", "1"))
		case errors.Is(err, mail.ErrRefused):
			r = append(r, e(p, "Status", "2"))
		case err != nil:
			return nil, err
		default:
			r = append(r, e(p, "Status", "3"), e(p, "DstMsgId", id))
			if c := a.Collections[src]; c != nil {
				for _, i := range c.snapshots() {
					delete(i.Known, id)
					i.Pending = slices.DeleteFunc(i.Pending, func(ch Change) bool { return ch.ID == id })
				}
			}
			if c := a.Collections[dst]; c != nil {
				for _, i := range c.snapshots() {
					if i.Known != nil {
						i.Known[id] = "?" // the device already knows it is there: no duplicate add
					}
				}
			}
		}
		responses = append(responses, wbxml.E(p, "Response", r...))
	}
	if err := write(); err != nil {
		return nil, err
	}
	return wbxml.E(p, "MoveItems", responses...), nil
}

// settings answers Settings: what describes the device is accepted and ignored.
func (s *Server) settings(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageSettings
	out := []wbxml.Node{e(p, "Status", "1")}
	if rq.doc.Find("DeviceInformation") != nil {
		out = append(out, wbxml.E(p, "DeviceInformation", e(p, "Status", "1")))
	}
	if o := rq.doc.Find("Oof"); o != nil {
		n, err := s.outOfOffice(rq.ctx, o)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	if u := rq.doc.Find("UserInformation"); u != nil && u.Find("Get") != nil {
		id, err := s.src.Identity(rq.ctx)
		if err != nil {
			return nil, err
		}
		out = append(out, wbxml.E(p, "UserInformation", e(p, "Status", "1"), wbxml.E(p, "Get", wbxml.E(p, "Accounts", wbxml.E(p, "Account",
			e(p, "UserDisplayName", id.Name), wbxml.E(p, "EmailAddresses", e(p, "PrimarySmtpAddress", id.Email)))))))
	}
	return wbxml.E(p, "Settings", out...), nil
}

// outOfOffice reads or writes the automatic reply. Zimbra has a single message for everyone: it
// answers for internal senders, and the other two targets stay disabled, as in SOGo.
func (s *Server) outOfOffice(ctx context.Context, o *wbxml.Element) (*wbxml.Element, error) {
	p := wbxml.PageSettings
	a, err := s.src.OutOfOffice(ctx)
	if err != nil {
		return nil, err
	}
	if set := o.Find("Set"); set != nil {
		state := text(set, "OofState")
		a.Active = state == "1" || state == "2"
		a.From, a.To = time.Time{}, time.Time{}
		if state == "2" {
			a.From, _ = time.Parse(dateFormat, text(set, "StartTime"))
			a.To, _ = time.Parse(dateFormat, text(set, "EndTime"))
		}
		for _, m := range set.FindAll("OofMessage") {
			if r := m.Find("ReplyMessage"); r != nil && m.Find("AppliesToInternal") != nil {
				a.Message = string(contentOf(r))
			}
		}
		if err := s.src.SetOutOfOffice(ctx, a); err != nil {
			return nil, err
		}
		return wbxml.E(p, "Oof", e(p, "Status", "1")), nil
	}
	state := "0"
	switch {
	case a.Active && (!a.From.IsZero() || !a.To.IsZero()):
		state = "2"
	case a.Active:
		state = "1"
	}
	get := []wbxml.Node{e(p, "OofState", state)}
	if !a.From.IsZero() {
		get = append(get, e(p, "StartTime", a.From.UTC().Format(dateFormat)))
	}
	if !a.To.IsZero() {
		get = append(get, e(p, "EndTime", a.To.UTC().Format(dateFormat)))
	}
	get = append(get, wbxml.E(p, "OofMessage", wbxml.E(p, "AppliesToInternal"), e(p, "Enabled", boolean(a.Active)),
		e(p, "ReplyMessage", a.Message), e(p, "BodyType", "TEXT")))
	for _, name := range []string{"AppliesToExternalKnown", "AppliesToExternalUnknown"} {
		get = append(get, wbxml.E(p, "OofMessage", wbxml.E(p, name), e(p, "Enabled", "0")))
	}
	return wbxml.E(p, "Oof", e(p, "Status", "1"), wbxml.E(p, "Get", get...)), nil
}

// send answers SendMail, SmartReply and SmartForward. Success is an empty response.
func (s *Server) send(rq *request) (*wbxml.Element, error) {
	mime, msg := rq.body, Outgoing{SaveCopy: !rq.noSentCopy}
	element := rq.element
	if rq.doc != nil {
		mime = contentOf(rq.doc.Find("Mime"))
		msg.Unique = text(rq.doc, "ClientId")
		msg.SaveCopy = rq.doc.Find("SaveInSentItems") != nil
		if v := text(rq.doc, "ItemId"); v != "" {
			element = v
		}
		if v := text(rq.doc, "LongId"); v != "" {
			element = v
		}
	}
	if len(mime) == 0 {
		return sendFailure(rq.command, "103"), nil
	}
	if rq.command != "SendMail" && element != "" {
		msg.Origin, msg.ReplyType = element, "r"
		if rq.command == "SmartForward" {
			msg.ReplyType = "w"
		}
		if rq.doc.Find("ReplaceMime") == nil {
			var err error
			mime, err = s.complete(rq.ctx, rq.lang, mime, element, rq.command == "SmartForward")
			switch {
			case errors.Is(err, mail.ErrNotFound), errors.Is(err, ErrMessage):
				return sendFailure(rq.command, "150"), nil
			case errors.Is(err, errMIME):
				return sendFailure(rq.command, "103"), nil
			case errors.Is(err, mail.ErrTooLarge):
				return sendFailure(rq.command, "122"), nil
			case err != nil:
				return nil, err
			}
		}
	}
	msg.Body = bytes.NewReader(mime)
	if err := s.src.SendMIME(rq.ctx, msg); err != nil {
		if errors.Is(err, mail.ErrSession) {
			return nil, err
		}
		s.logger.Error("eas: send", "error", logError(err))
		return sendFailure(rq.command, "120"), nil
	}
	return nil, nil
}

func sendFailure(command, status string) *wbxml.Element {
	return wbxml.E(wbxml.PageComposeMail, command, e(wbxml.PageComposeMail, "Status", status))
}

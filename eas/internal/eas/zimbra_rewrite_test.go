// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

type calFile struct {
	part, name string
	data       []byte
	ci         string // the Content-ID of an image of the HTML, without its angle brackets
}

type calInvite struct {
	id, recurID string
	comp        map[string]any
	text, html  string
	files       []calFile
	// mailHTML is HTML that only a part of the message holds, as for an invitation received by mail:
	// the component has no descHtml. charset is that of the stored part.
	mailHTML, charset string
	footer            string // a second text body, as a mailing list adds
}

// calendarZimbra holds one calendar item. As Zimbra does, it replaces the whole invitation on every
// write: an element or a file that the request does not carry is gone.
type calendarZimbra struct {
	t       *testing.T
	invites []*calInvite
	next    int
	writes  []string
	// spoil changes what GetMsg answers, to play an invitation that cannot be read back.
	spoil func(m map[string]any) (fault string)
}

func (f *calendarZimbra) invite(ref string) *calInvite {
	_, id, _ := strings.Cut(ref, "-")
	for _, i := range f.invites {
		if i.id == id {
			return i
		}
	}
	f.t.Errorf("no invite %q", ref)
	return &calInvite{comp: map[string]any{}}
}

func (f *calendarZimbra) add(i *calInvite) *calInvite {
	f.next++
	i.id = strconv.Itoa(f.next)
	f.invites = append(f.invites, i)
	return i
}

func (i *calInvite) component() map[string]any {
	c := map[string]any{}
	for k, v := range i.comp {
		c[k] = v
	}
	if i.recurID != "" {
		c["ridZ"] = ridZ(i.recurID)
	}
	if i.text != "" {
		c["desc"] = []any{map[string]any{"_content": i.text}}
	}
	if i.html != "" {
		c["descHtml"] = []any{map[string]any{"_content": cleaned(i.html)}}
	}
	return c
}

// cleaned is HTML as GetMsg gives it: filtered for display.
func cleaned(html string) string {
	return strings.ReplaceAll(strings.ReplaceAll(html, "<!--c-->", ""), " src=", " dfsrc=")
}

// export is the iCalendar export of the item: the only place where the HTML of an item without a
// file is as it was written.
func (f *calendarZimbra) export() string {
	escape := strings.NewReplacer(`\`, `\\`, `;`, `\;`, `,`, `\,`, "\n", `\n`)
	out := "BEGIN:VCALENDAR\r\n"
	for _, i := range f.invites {
		out += "BEGIN:VEVENT\r\n"
		if x, ok := i.comp["exceptId"].(map[string]any); ok {
			out += "RECURRENCE-ID;TZID=\"Europe/Paris\":" + x["d"].(string) + "\r\n"
		}
		if i.html != "" {
			line := "X-ALT-DESC;FMTTYPE=text/html:" + escape.Replace(i.html)
			for len(line) > 40 {
				cut := 40
				for !utf8.RuneStart(line[cut]) {
					cut--
				}
				out, line = out+line[:cut]+"\r\n ", line[cut:]
			}
			out += line + "\r\n"
		}
		out += "BEGIN:VALARM\r\nX-ALT-DESC:not that of the event\r\nEND:VALARM\r\nEND:VEVENT\r\n"
	}
	return out + "END:VCALENDAR\r\n"
}

// ridZ gives a recurrence id in UTC; the dates of these tests are in Paris.
func ridZ(id string) string {
	if !strings.HasPrefix(id, "TZID=") {
		return id
	}
	paris, _ := time.LoadLocation("Europe/Paris")
	t, _ := time.ParseInLocation("20060102T150405", id[strings.LastIndexByte(id, ':')+1:], paris)
	return easTime(t)
}

// stored reads what a write request carries, and nothing else.
func (f *calendarZimbra) stored(m map[string]any) *calInvite {
	i := &calInvite{comp: m["inv"].(map[string]any)["comp"].([]any)[0].(map[string]any)}
	if x, ok := i.comp["exceptId"].(map[string]any); ok {
		i.recurID, _ = x["d"].(string)
		// As Zimbra writes it for a date given in a zone.
		if zone, ok := x["tz"].(string); ok {
			i.recurID = "TZID=" + zone + ":" + i.recurID
		}
		i.comp["ex"] = true
	}
	cite := func(at map[string]any, ci string) {
		for _, x := range elementListTest(at["mp"]) {
			p := x.(map[string]any)
			from := f.invite(p["mid"].(string))
			if p["part"] == "4" && from.footer != "" {
				// A text part that is cited becomes a file.
				i.files = append(i.files, calFile{part: "5", name: "footer.txt", data: []byte(from.footer)})
				continue
			}
			n := slices.IndexFunc(from.files, func(c calFile) bool { return c.part == p["part"] })
			if n < 0 {
				f.t.Errorf("no file %v", p)
				continue
			}
			c := from.files[n]
			// The Content-ID is only kept when the request gives it.
			c.ci = ci
			i.files = append(i.files, c)
		}
	}
	var walk func(l any)
	walk = func(l any) {
		for _, x := range elementListTest(l) {
			p := x.(map[string]any)
			if at, ok := p["attach"].(map[string]any); ok {
				ci, _ := p["ci"].(string)
				cite(at, ci)
				continue
			}
			content, _ := p["content"].(map[string]any)
			s, _ := content["_content"].(string)
			switch p["ct"] {
			case "text/plain":
				i.text = s
			case "text/html":
				i.html = s
			default:
				walk(p["mp"])
			}
		}
	}
	walk(m["mp"])
	if at, ok := m["attach"].(map[string]any); ok {
		cite(at, "")
	}
	return i
}

func elementListTest(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{v}
}

// storedHTML is the HTML part of the message of an invitation that has files: its own, or the one
// Zimbra makes of the text.
func (i *calInvite) storedHTML() string {
	switch {
	case i.mailHTML != "":
		return i.mailHTML
	case i.html != "":
		return i.html
	case len(i.files) == 0:
		return ""
	}
	return "<html><body>\r\n<pre style=\"font-family: monospace; font-size: 14px\">\r\n" + html.EscapeString(i.text) + "</pre>\r\n</body></html>\r\n"
}

// parts answers as GetMsg does: only one of the text and the HTML comes with its content, the text
// unless html is asked for, and the HTML comes cleaned. Without a file there is no message to show.
func (i *calInvite) parts(html bool) []any {
	if len(i.files) == 0 {
		return nil
	}
	stored := i.storedHTML()
	// A mail of HTML alone has no text part.
	textless := i.mailHTML != "" && i.text == ""
	var parts []any
	if !textless {
		p := map[string]any{"part": "1.1", "ct": "text/plain", "s": len(i.text)}
		if !html || stored == "" {
			p["body"], p["content"] = true, i.text
		}
		parts = append(parts, p)
	}
	if stored != "" {
		p := map[string]any{"part": "1.2", "ct": "text/html", "s": len(stored)}
		if html || textless {
			p["body"], p["content"] = true, cleaned(stored)
		}
		parts = append(parts, p)
	}
	for _, c := range i.files {
		p := map[string]any{"part": c.part, "ct": "application/pdf", "cd": "attachment", "filename": c.name, "s": len(c.data)}
		if c.ci != "" {
			p["ci"], p["cd"] = "<"+c.ci+">", "inline"
			delete(p, "filename")
		}
		parts = append(parts, p)
	}
	if i.footer != "" {
		parts = append(parts, map[string]any{"part": "4", "ct": "text/plain", "body": true, "s": len(i.footer), "content": i.footer})
	}
	return parts
}

// download serves a part as it is stored.
func (f *calendarZimbra) download(w http.ResponseWriter, r *http.Request) {
	i := f.invite(r.URL.Query().Get("id"))
	if !r.URL.Query().Has("part") {
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		io.WriteString(w, f.export())
		return
	}
	// Without disp=a, Zimbra filters the part as it does for display.
	if r.URL.Query().Get("part") != "1.2" || r.URL.Query().Get("disp") != "a" || i.storedHTML() == "" || len(i.files) == 0 {
		http.NotFound(w, r)
		return
	}
	charset, stored := i.charset, i.storedHTML()
	if charset == "" {
		charset = "utf-8"
	}
	if charset == "windows-1252" {
		var b []byte
		for _, c := range stored {
			b = append(b, byte(c)) // the letters of these tests are those of Latin-1
		}
		stored = string(b)
	}
	w.Header().Set("Content-Type", "text/html; charset="+charset)
	io.WriteString(w, stored)
}

func (f *calendarZimbra) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		f.download(w, r)
		return
	}
	b, _ := io.ReadAll(r.Body)
	var q struct{ Body map[string]map[string]any }
	if err := json.Unmarshal(b, &q); err != nil {
		f.t.Error(err)
	}
	reply := func(name string, v any) {
		out, _ := json.Marshal(map[string]any{"Body": map[string]any{name + "Response": v}})
		w.Write(out)
	}
	for request, body := range q.Body {
		name := strings.TrimSuffix(request, "Request")
		ref, _ := body["id"].(string)
		switch name {
		case "GetAppointment":
			var l []any
			for _, i := range f.invites {
				n, _ := strconv.Atoi(i.id)
				l = append(l, map[string]any{"id": n, "recurId": i.recurID, "comp": []any{i.component()}})
			}
			reply(name, map[string]any{"appt": []any{map[string]any{"uid": "u-1", "d": 1, "inv": l}}})
		case "GetMsg":
			asked := body["m"].(map[string]any)
			i := f.invite(asked["id"].(string))
			m := map[string]any{"inv": []any{map[string]any{"comp": []any{i.component()}}}}
			if parts := i.parts(asked["html"] != nil); parts != nil {
				m["mp"] = []any{map[string]any{"part": "TEXT", "ct": "multipart/mixed", "mp": parts}}
			}
			if f.spoil != nil {
				if code := f.spoil(m); code != "" {
					w.WriteHeader(http.StatusInternalServerError)
					fmt.Fprintf(w, `{"Body":{"Fault":{"Reason":{"Text":"no"},"Detail":{"Error":{"Code":%q}}}}}`, code)
					return
				}
			}
			reply(name, map[string]any{"m": []any{m}})
		case "ModifyAppointment":
			f.writes = append(f.writes, name)
			old := f.invite(ref)
			// A component is named by its number too: a date imported with its series is not 0.
			if n, _ := old.comp["compNum"].(float64); body["comp"] != n {
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `{"Body":{"Fault":{"Reason":{"Text":"no"},"Detail":{"Error":{"Code":"mail.INVITE_OUT_OF_DATE"}}}}}`)
				return
			}
			i := f.stored(body["m"].(map[string]any))
			f.next++
			i.id = strconv.Itoa(f.next)
			f.invites[slices.Index(f.invites, old)] = i
			for _, k := range []string{"s", "e", "allDay", "recur"} {
				if old.recurID == "" && jsonOf(old.comp[k]) != jsonOf(i.comp[k]) {
					f.invites = []*calInvite{i}
				}
			}
			reply(name, map[string]any{})
		case "GetPrefs":
			reply(name, map[string]any{"_attrs": map[string]any{"zimbraPrefTimeZoneId": "Europe/Paris"}})
		case "CancelAppointment":
			f.writes = append(f.writes, name)
			rid := body["inst"].(map[string]any)["d"].(string)
			f.add(&calInvite{recurID: rid, comp: map[string]any{"ex": true, "status": "CANC", "s": map[string]any{"d": rid}}})
			reply(name, map[string]any{})
		case "CreateAppointmentException":
			f.writes = append(f.writes, name)
			f.add(f.stored(body["m"].(map[string]any)))
			reply(name, map[string]any{})
		default:
			f.writes = append(f.writes, name)
			f.t.Errorf("unexpected %s", name)
			reply(name, map[string]any{})
		}
	}
}

const eventID = "257"

// zimbraCalendar is the in-memory source, with one calendar item read and written on a fake Zimbra.
type zimbraCalendar struct {
	*Memory
	z *Zimbra
}

func (s zimbraCalendar) Appointment(ctx context.Context, id string) (*Appointment, error) {
	if id == eventID {
		return s.z.Appointment(ctx, id)
	}
	return s.Memory.Appointment(ctx, id)
}

func (s zimbraCalendar) ChangeAppointment(ctx context.Context, id string, a *Appointment) error {
	return s.z.ChangeAppointment(ctx, id, a)
}

var (
	seriesFile = []byte("%PDF-1.7 the file of the series\x00\x01\x02")
	dateFile   = []byte("%PDF-1.7 the file of one date\x00\x03")
)

// richEvent is an item with everything a device does not show.
func richEvent() *calInvite {
	return &calInvite{
		comp: map[string]any{"name": "Before", "loc": "Room", "fb": "B", "fba": "B", "transp": "O", "status": "TENT", "class": "PUB", "allDay": false,
			"s": map[string]any{"d": "20261116T090000", "tz": "Europe/Paris"}, "e": map[string]any{"d": "20261116T100000", "tz": "Europe/Paris"},
			"uid": "u-1", "isOrg": true, "priority": "1", "url": "https://a.invalid/x",
			"category": []any{map[string]any{"_content": "Red"}}, "comment": []any{map[string]any{"_content": "a comment"}},
			"geo":   []any{map[string]any{"lat": "48.8", "lon": "2.3"}},
			"xprop": []any{map[string]any{"name": "X-TRIAL", "value": "kept"}},
			"or":    map[string]any{"a": "camille@example.org", "d": "Camille", "sentBy": "assistant@example.org"},
			"at":    []any{map[string]any{"a": "claire@example.org", "role": "CHA", "ptst": "AC", "rsvp": true}},
			"alarm": []any{
				map[string]any{"action": "DISPLAY", "trigger": map[string]any{"rel": map[string]any{"related": "START", "neg": 1, "m": 15}}},
				map[string]any{"action": "EMAIL", "trigger": map[string]any{"rel": map[string]any{"related": "START", "neg": 1, "h": 24}}},
			},
		},
		text: "The notes\nof the event", html: "<b>The notes</b><br>of the event",
		files: []calFile{{part: "3", name: "a.pdf", data: seriesFile}},
	}
}

func weekly(i *calInvite) *calInvite {
	i.comp["recur"] = map[string]any{
		"add":     map[string]any{"rule": map[string]any{"freq": "WEE", "interval": map[string]any{"ival": 1}}},
		"exclude": map[string]any{"date": map[string]any{"s": map[string]any{"d": "20261207T090000", "tz": "Europe/Paris"}}},
	}
	return i
}

type editor struct {
	t    *testing.T
	a    *phone
	f    *calendarZimbra
	z    *Zimbra
	data *wbxml.Element // the item as the device holds it
	// options go with the change.
	options []wbxml.Node
}

// editing gives a device that holds the item, on a fake Zimbra holding these invitations.
func editing(t *testing.T, truncation int, invites ...*calInvite) *editor {
	t.Helper()
	f := &calendarZimbra{t: t, next: 300}
	for _, i := range invites {
		f.add(i)
	}
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	z := NewZimbra(zimbra.NewClient(ts.URL))
	a, src, srv := bench(t)
	srv.src = zimbraCalendar{src, z}
	src.AddAppointment(sampleAppointment("Another", t)) // the calendar folder appears with it
	a.folderSync()
	a.sync("10")
	a.sync("10")
	cur, err := z.Appointment(context.Background(), eventID)
	if err != nil {
		t.Fatal(err)
	}
	data := wbxml.E(wbxml.PageAirSync, "ApplicationData",
		appointmentData(cur, newIdentity("camille@example.org"), Options{Truncation: truncation})...)
	return &editor{t: t, a: a, f: f, z: z, data: data}
}

// set replaces a field of an element the device holds, or adds it.
func set(el *wbxml.Element, n *wbxml.Element) {
	for i, c := range el.Children {
		if x, ok := c.(*wbxml.Element); ok && x.Name == n.Name {
			el.Children[i] = n
			return
		}
	}
	el.Children = append(el.Children, n)
}

func (d *editor) send() string {
	d.t.Helper()
	p := wbxml.PageAirSync
	s := d.a.sync("10", append(d.options, writes(wbxml.E(p, "Change", e(p, "ServerId", eventID), d.data)))...)
	return text(s.Find("Responses").Find("Change"), "Status")
}

func sums(i *calInvite) string {
	var out []string
	for _, c := range i.files {
		out = append(out, fmt.Sprintf("%s %x", c.name, sha256.Sum256(c.data)))
	}
	return strings.Join(out, ", ")
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// untouched checks that the invitation still has everything a device does not show.
func untouched(t *testing.T, i, want *calInvite) {
	t.Helper()
	if sums(i) != sums(want) {
		t.Errorf("files %q, want %q", sums(i), sums(want))
	}
	for _, k := range []string{"status", "priority", "url", "category", "comment", "geo", "xprop", "or", "at", "transp"} {
		if jsonOf(i.comp[k]) != jsonOf(want.comp[k]) {
			t.Errorf("%s: %s, want %s", k, jsonOf(i.comp[k]), jsonOf(want.comp[k]))
		}
	}
}

func TestZimbraTitleChangeKeepsWhatTheDeviceDoesNotShow(t *testing.T) {
	d := editing(t, 0, richEvent())
	set(d.data, e(wbxml.PageCalendar, "Subject", "After"))
	equal(t, "status", d.send(), "1")
	i, want := d.f.invites[0], richEvent()
	equal(t, "title", i.comp["name"].(string), "After")
	untouched(t, i, want)
	equal(t, "text", i.text, want.text)
	equal(t, "html", i.html, want.html)
	for _, k := range []string{"alarm", "s", "e"} {
		equal(t, k, jsonOf(i.comp[k]), jsonOf(want.comp[k]))
	}
}

func TestZimbraNoteChangeDropsTheFormerHTML(t *testing.T) {
	first := richEvent()
	first.comp["xprop"] = []any{map[string]any{"name": "X-ALT-DESC", "value": "<b>old</b>"}, map[string]any{"name": "X-TRIAL", "value": "kept"}}
	d := editing(t, 0, first)
	b := wbxml.PageAirSyncBase
	set(d.data, wbxml.E(b, "Body", e(b, "Type", "1"), e(b, "Data", "Rewritten on the phone")))
	equal(t, "status", d.send(), "1")
	i := d.f.invites[0]
	equal(t, "text", i.text, "Rewritten on the phone")
	equal(t, "html", i.html, "")
	equal(t, "xprop", jsonOf(i.comp["xprop"]), `[{"name":"X-TRIAL","value":"kept"}]`)
	equal(t, "files", sums(i), sums(richEvent()))
	equal(t, "category", jsonOf(i.comp["category"]), jsonOf(richEvent().comp["category"]))
}

func TestZimbraReminderChangeKeepsTheOtherAlarms(t *testing.T) {
	d := editing(t, 0, richEvent())
	set(d.data, e(wbxml.PageCalendar, "Reminder", "5"))
	equal(t, "status", d.send(), "1")
	alarms := jsonOf(d.f.invites[0].comp["alarm"])
	if !strings.Contains(alarms, "EMAIL") || !strings.Contains(alarms, `"m":5`) || strings.Contains(alarms, `"m":15`) {
		t.Errorf("alarms: %s", alarms)
	}
}

// A device that received cut notes does not send their end back.
func TestZimbraCutNotesAreNotAChange(t *testing.T) {
	d := editing(t, 5, richEvent())
	d.options = []wbxml.Node{wbxml.E(wbxml.PageAirSync, "Options", wbxml.E(wbxml.PageAirSyncBase, "BodyPreference",
		e(wbxml.PageAirSyncBase, "Type", "1"), e(wbxml.PageAirSyncBase, "TruncationSize", "5")))}
	set(d.data, e(wbxml.PageCalendar, "Subject", "After"))
	equal(t, "status", d.send(), "1")
	equal(t, "text", d.f.invites[0].text, richEvent().text)
	equal(t, "html", d.f.invites[0].html, richEvent().html)
}

func TestZimbraSeriesChangeKeepsWhatTheDeviceDoesNotShow(t *testing.T) {
	d := editing(t, 0, weekly(richEvent()))
	set(d.data, e(wbxml.PageCalendar, "Location", "Elsewhere"))
	equal(t, "status", d.send(), "1")
	i, want := d.f.invites[0], weekly(richEvent())
	equal(t, "place", i.comp["loc"].(string), "Elsewhere")
	untouched(t, i, want)
	equal(t, "html", i.html, want.html)
	equal(t, "rule", jsonOf(i.comp["recur"]), jsonOf(want.comp["recur"]))
}

func TestZimbraUnchangedSeriesIsNotRewritten(t *testing.T) {
	d := editing(t, 0, weekly(richEvent()))
	equal(t, "status", d.send(), "1")
	if len(d.f.writes) != 0 {
		t.Errorf("writes: %v", d.f.writes)
	}
}

func moved(day, subject string) *wbxml.Element {
	c := wbxml.PageCalendar
	return wbxml.E(c, "Exceptions", wbxml.E(c, "Exception", e(c, "ExceptionStartTime", day+"T080000Z"), e(c, "Subject", subject),
		e(c, "StartTime", day+"T100000Z"), e(c, "EndTime", day+"T110000Z"), e(c, "BusyStatus", "2"), e(c, "Reminder", "15")))
}

func TestZimbraNewExceptionTakesTheSeriesFilesAndProperties(t *testing.T) {
	d := editing(t, 0, weekly(richEvent()))
	set(d.data, moved("20261123", "Moved"))
	equal(t, "status", d.send(), "1")
	equal(t, "writes", strings.Join(d.f.writes, ","), "CreateAppointmentException")
	i, want := d.f.invites[1], weekly(richEvent())
	equal(t, "title", i.comp["name"].(string), "Moved")
	untouched(t, i, want)
	equal(t, "html", i.html, want.html)
	equal(t, "start", jsonOf(i.comp["s"]), `{"d":"20261123T110000","tz":"Europe/Paris"}`)
	if i.comp["recur"] != nil || i.recurID == "" {
		t.Errorf("a date: recur %v, recurrence id %q", i.comp["recur"], i.recurID)
	}
}

func modifiedDate() *calInvite {
	i := richEvent()
	i.recurID = "TZID=Europe/Paris:20261123T090000"
	i.comp["ex"] = true
	i.comp["compNum"] = float64(1)
	i.comp["exceptId"] = map[string]any{"d": "20261123T090000", "tz": "Europe/Paris"}
	i.comp["name"] = "Already moved"
	i.comp["s"] = map[string]any{"d": "20261123T140000", "tz": "Europe/Paris"}
	i.comp["e"] = map[string]any{"d": "20261123T150000", "tz": "Europe/Paris"}
	i.comp["category"] = []any{map[string]any{"_content": "Blue"}}
	i.text, i.html = "Notes of that date", "<i>Notes of that date</i>"
	i.files = []calFile{{part: "3", name: "b.pdf", data: dateFile}}
	return i
}

func TestZimbraModifiedDateKeepsItsOwnFileAndNotes(t *testing.T) {
	d := editing(t, 0, weekly(richEvent()), modifiedDate())
	c := wbxml.PageCalendar
	// The device sends the date without its notes: they stay those of that date.
	set(d.data, wbxml.E(c, "Exceptions", wbxml.E(c, "Exception", e(c, "ExceptionStartTime", "20261123T080000Z"), e(c, "Subject", "Moved again"),
		e(c, "StartTime", "20261123T130000Z"), e(c, "EndTime", "20261123T140000Z"), e(c, "Reminder", "15"))))
	equal(t, "status", d.send(), "1")
	equal(t, "writes", strings.Join(d.f.writes, ","), "ModifyAppointment")
	i, want := d.f.invites[1], modifiedDate()
	equal(t, "title", i.comp["name"].(string), "Moved again")
	untouched(t, i, want)
	equal(t, "text", i.text, want.text)
	equal(t, "html", i.html, want.html)
	equal(t, "recurrence id", jsonOf(i.comp["exceptId"]), jsonOf(want.comp["exceptId"]))
	equal(t, "series", d.f.invites[0].comp["name"].(string), "Before")
}

func TestZimbraUnreadableItemIsNotWritten(t *testing.T) {
	spoils := map[string]func(map[string]any) string{
		"refused":      func(map[string]any) string { return "mail.NO_SUCH_MSG" },
		"no component": func(m map[string]any) string { m["inv"] = []any{}; return "" },
		"cut description": func(m map[string]any) string {
			m["mp"] = []any{map[string]any{"ct": "text/plain", "part": "1", "truncated": true, "content": "The"}}
			return ""
		},
		"file without a part": func(m map[string]any) string {
			m["mp"] = []any{map[string]any{"ct": "application/pdf", "cd": "attachment", "filename": "a.pdf"}}
			return ""
		},
	}
	for name, spoil := range spoils {
		for kind, change := range map[string]func(*wbxml.Element){
			"series": func(d *wbxml.Element) { set(d, e(wbxml.PageCalendar, "Subject", "After")) },
			"date":   func(d *wbxml.Element) { set(d, moved("20261130", "Moved")) },
		} {
			t.Run(name+" "+kind, func(t *testing.T) {
				d := editing(t, 0, weekly(richEvent()))
				d.f.spoil = spoil
				change(d.data)
				equal(t, "status", d.send(), "6")
				if len(d.f.writes) != 0 {
					t.Errorf("writes: %v", d.f.writes)
				}
			})
		}
	}
}

// rhythm is what the device sends of a weekly series, with an end.
func rhythm(until string) *wbxml.Element {
	c := wbxml.PageCalendar
	return wbxml.E(c, "Recurrence", e(c, "Recurrence_Type", "1"), e(c, "Recurrence_Interval", "1"), e(c, "Recurrence_DayOfWeek", "2"),
		e(c, "Recurrence_Until", until))
}

func dropChild(el *wbxml.Element, name string) {
	el.Children = slices.DeleteFunc(el.Children, func(c wbxml.Node) bool {
		x, ok := c.(*wbxml.Element)
		return ok && x.Name == name
	})
}

// The server drops the modified dates of a series whose time or rhythm changes: nothing is written.
func TestZimbraSeriesThatWouldLoseAModifiedDateIsNotWritten(t *testing.T) {
	c := wbxml.PageCalendar
	for name, change := range map[string]func(*wbxml.Element){
		"an end":     func(d *wbxml.Element) { set(d, rhythm("20270601T080000Z")) },
		"a time":     func(d *wbxml.Element) { set(d, e(c, "StartTime", "20261116T083000Z")) },
		"a duration": func(d *wbxml.Element) { set(d, e(c, "EndTime", "20261116T100000Z")) },
		"date not sent back": func(d *wbxml.Element) {
			set(d, rhythm("20270601T080000Z"))
			dropChild(d, "Exceptions")
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := editing(t, 0, weekly(richEvent()), modifiedDate())
			change(d.data)
			equal(t, "status", d.send(), "6")
			if len(d.f.writes) != 0 || len(d.f.invites) != 2 {
				t.Fatalf("writes %v, %d invitations", d.f.writes, len(d.f.invites))
			}
			equal(t, "file of the date", sums(d.f.invites[1]), sums(modifiedDate()))
		})
	}
}

func TestZimbraNewRhythmKeepsTheExcludedDates(t *testing.T) {
	d := editing(t, 0, weekly(richEvent()))
	set(d.data, rhythm("20270601T080000Z"))
	equal(t, "status", d.send(), "1")
	got := jsonOf(d.f.invites[0].comp["recur"])
	if !strings.Contains(got, `"until"`) || !strings.Contains(got, `"exclude":{"date":`) {
		t.Errorf("rule: %s", got)
	}
}

func TestZimbraNewTimeWithExcludedDatesIsNotWritten(t *testing.T) {
	d := editing(t, 0, weekly(richEvent()))
	set(d.data, e(wbxml.PageCalendar, "StartTime", "20261116T083000Z"))
	equal(t, "status", d.send(), "6")
	if len(d.f.writes) != 0 {
		t.Errorf("writes: %v", d.f.writes)
	}
}

func removedDate() *calInvite {
	return &calInvite{recurID: "20261123T080000Z", comp: map[string]any{"ex": true, "status": "CANC",
		"s": map[string]any{"d": "20261123T080000Z"}}}
}

func TestZimbraRemovedDateStaysRemoved(t *testing.T) {
	d := editing(t, 0, weekly(richEvent()), removedDate())
	set(d.data, rhythm("20270601T080000Z"))
	equal(t, "status", d.send(), "1")
	equal(t, "writes", strings.Join(d.f.writes, ","), "ModifyAppointment,CancelAppointment")

	d = editing(t, 0, weekly(richEvent()), removedDate())
	set(d.data, rhythm("20270601T080000Z"))
	dropChild(d.data, "Exceptions")
	equal(t, "status", d.send(), "6")
	if len(d.f.writes) != 0 {
		t.Errorf("writes: %v", d.f.writes)
	}
}

// Moved to another day, the series would have the removed occurrence again.
func TestZimbraSeriesMovedToAnotherDayKeepsNoRemovedDate(t *testing.T) {
	c := wbxml.PageCalendar
	s := weekly(richEvent())
	delete(s.comp["recur"].(map[string]any), "exclude")
	d := editing(t, 0, s, removedDate())
	set(d.data, e(c, "StartTime", "20261117T080000Z"))
	set(d.data, e(c, "EndTime", "20261117T090000Z"))
	equal(t, "status", d.send(), "6")
	if len(d.f.writes) != 0 {
		t.Errorf("writes: %v", d.f.writes)
	}
}

// A zone may have a name this system does not know: the date is read in UTC.
func TestZimbraRecurrenceIDInAnUnknownZone(t *testing.T) {
	i := modifiedDate()
	i.recurID = "TZID=(GMT+01:00) Brussels:20261123T090000"
	d := editing(t, 0, weekly(richEvent()), i)
	equal(t, "status", d.send(), "1")
}

// An imported event with a file and a note without HTML: GetMsg shows the HTML part that Zimbra
// made of the note without its content.
func TestZimbraPlainNoteWithAFileCanBeChanged(t *testing.T) {
	i := richEvent()
	i.html = ""
	i.text = "a <note> & more\nsecond line"
	d := editing(t, 0, i)
	set(d.data, e(wbxml.PageCalendar, "Subject", "After"))
	equal(t, "status", d.send(), "1")
	got := d.f.invites[0]
	equal(t, "title", got.comp["name"].(string), "After")
	equal(t, "text", got.text, "a <note> & more\nsecond line")
	// What Zimbra made of the note is not written back as the item's own.
	equal(t, "html", got.html, "")
	equal(t, "files", sums(got), sums(richEvent()))
}

// An invitation received by mail holds its HTML in the message only: it goes back as it is stored,
// not as GetMsg cleans it, and in any charset.
func TestZimbraHTMLOfAReceivedInvitationIsKept(t *testing.T) {
	const stored = `<html><body><!--c--><b>Réunion</b><img src="cid:logo"></body></html>`
	for name, c := range map[string]struct{ text, charset string }{
		"text and HTML": {"Réunion", ""},
		"HTML alone":    {"", ""},
		"latin charset": {"Réunion", "windows-1252"},
	} {
		t.Run(name, func(t *testing.T) {
			i := richEvent()
			i.text, i.html, i.mailHTML, i.charset = c.text, "", stored, c.charset
			d := editing(t, 0, i)
			set(d.data, e(wbxml.PageCalendar, "Subject", "After"))
			equal(t, "status", d.send(), "1")
			got := d.f.invites[0]
			equal(t, "text", got.text, c.text)
			equal(t, "html", got.html, stored)
			equal(t, "files", sums(got), sums(richEvent()))
		})
	}
}

// The HTML that GetMsg gives is cleaned: comments gone, images disarmed. What goes back is the HTML
// as written, of the series or of that date, with a file or without one.
func TestZimbraHTMLGoesBackAsWritten(t *testing.T) {
	const series = `<html><body><!--c--><img src="https://a.invalid/1.png"><p style="a:1; b:2, c">Série \ one</p>` + "\n</body></html>"
	const date = `<html><body><!--c--><img src="cid:two"></body></html>`
	for name, files := range map[string]bool{"with files": true, "without a file": false} {
		t.Run(name, func(t *testing.T) {
			s, m := weekly(richEvent()), modifiedDate()
			s.html, m.html = series, date
			if !files {
				s.files, m.files = nil, nil
			}
			d := editing(t, 0, s, m)
			c := wbxml.PageCalendar
			set(d.data, e(c, "Subject", "After"))
			set(d.data, wbxml.E(c, "Exceptions", wbxml.E(c, "Exception", e(c, "ExceptionStartTime", "20261123T080000Z"), e(c, "Subject", "Moved again"),
				e(c, "StartTime", "20261123T130000Z"), e(c, "EndTime", "20261123T140000Z"), e(c, "Reminder", "15"))))
			equal(t, "status", d.send(), "1")
			equal(t, "writes", strings.Join(d.f.writes, ","), "ModifyAppointment,ModifyAppointment")
			equal(t, "html of the series", d.f.invites[0].html, series)
			equal(t, "html of the date", d.f.invites[1].html, date)
		})
	}
}

// GetMsg shows an empty description on an alarm that has none.
func TestZimbraAlarmKeepsNoDescription(t *testing.T) {
	i := richEvent()
	i.comp["alarm"] = []any{map[string]any{"action": "DISPLAY", "desc": []any{map[string]any{}},
		"trigger": map[string]any{"rel": map[string]any{"related": "START", "neg": 1, "m": 15}}}}
	d := editing(t, 0, i)
	set(d.data, e(wbxml.PageCalendar, "Subject", "After"))
	equal(t, "status", d.send(), "1")
	if got := jsonOf(d.f.invites[0].comp["alarm"]); strings.Contains(got, "desc") {
		t.Errorf("alarm: %s", got)
	}
}

// An image of the HTML is found by its Content-ID, and a second text body is not dropped.
func TestZimbraReceivedImagesAndSecondBodiesAreKept(t *testing.T) {
	const stored = `<html><body><img src="cid:logo@x"></body></html>`
	i := richEvent()
	i.html, i.mailHTML, i.footer = "", stored, "footer of a list"
	i.files = append(i.files, calFile{part: "6", data: dateFile, ci: "logo@x"})
	d := editing(t, 0, i)
	set(d.data, e(wbxml.PageCalendar, "Subject", "After"))
	equal(t, "status", d.send(), "1")
	got := d.f.invites[0]
	equal(t, "html", got.html, stored)
	var files []string
	for _, c := range got.files {
		files = append(files, fmt.Sprintf("%s ci=%s %d", c.name, c.ci, len(c.data)))
	}
	slices.Sort(files)
	equal(t, "files", strings.Join(files, "; "), fmt.Sprintf(" ci=logo@x %d; a.pdf ci= %d; footer.txt ci= %d", len(dateFile), len(seriesFile), len(i.footer)))
}

// The recurrence id of a modified date of an all-day series is written VALUE=DATE:….
func TestZimbraAllDaySeriesWithAModifiedDate(t *testing.T) {
	s, m := weekly(richEvent()), modifiedDate()
	m.recurID = "VALUE=DATE:20261123"
	for _, i := range []*calInvite{s, m} {
		i.comp["allDay"] = true
		i.comp["s"] = map[string]any{"d": "20261116"}
		i.comp["e"] = map[string]any{"d": "20261116"}
	}
	m.comp["s"], m.comp["e"] = map[string]any{"d": "20261124"}, map[string]any{"d": "20261124"}
	m.comp["exceptId"] = map[string]any{"d": "20261123"}
	delete(s.comp["recur"].(map[string]any), "exclude")
	d := editing(t, 0, s, m)
	set(d.data, e(wbxml.PageCalendar, "Subject", "After"))
	equal(t, "status", d.send(), "1")
	equal(t, "title", d.f.invites[0].comp["name"].(string), "After")
	equal(t, "the date", sums(d.f.invites[1]), sums(modifiedDate()))
}

// HTML that the server does not give is not dropped.
func TestZimbraHTMLNotGivenIsNotWritten(t *testing.T) {
	d := editing(t, 0, richEvent())
	d.f.spoil = func(m map[string]any) string {
		c := m["inv"].([]any)[0].(map[string]any)["comp"].([]any)[0].(map[string]any)
		delete(c, "descHtml")
		m["mp"] = []any{map[string]any{"ct": "text/html", "part": "2", "s": 40}}
		return ""
	}
	set(d.data, e(wbxml.PageCalendar, "Subject", "After"))
	equal(t, "status", d.send(), "6")
}

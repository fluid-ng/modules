// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

// ModifyAppointment replaces the whole invitation: what the request does not carry is gone. A device
// shows only part of an item, so a change starts from the invitation as read, and replaces what the
// device changed and nothing else.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
	"golang.org/x/net/html/charset"
)

// maxHTML bounds the HTML of a description.
const maxHTML = 8 << 20

// inviteZ is an invitation as read, with all that has to go back.
type inviteZ struct {
	comp        map[string]any // the component as Zimbra wrote it
	zones       any            // the time zones it defines
	text, html  string         // the description, whole
	htmlPart    string         // the part of the message that holds the HTML, if one does
	textSeen    bool           // the first text part is the description, another is kept as a file
	attachments []any          // the files, cited from this invitation
	inline      []inlineZ      // those of the files that the HTML may show by their Content-ID
}

type inlineZ struct {
	ci, mid, part string
}

type mimeZ struct {
	Part      string           `json:"part"`
	CT        string           `json:"ct"`
	CD        string           `json:"cd"`
	CI        string           `json:"ci"`
	Filename  string           `json:"filename"`
	Content   string           `json:"content"`
	S         int              `json:"s"`
	Truncated truth            `json:"truncated"`
	MP        oneOrMany[mimeZ] `json:"mp"`
}

// readInvite reads an invitation to rewrite it. An item that cannot be read back completely is
// refused: the rewrite would be poorer than what it replaces.
func (z *Zimbra) readInvite(ctx context.Context, inv string) (*inviteZ, error) {
	var rep struct {
		M oneOrMany[struct {
			Inv oneOrMany[struct {
				TZ   json.RawMessage           `json:"tz"`
				Comp oneOrMany[map[string]any] `json:"comp"`
			}] `json:"inv"`
			MP oneOrMany[mimeZ] `json:"mp"`
		}] `json:"m"`
	}
	incomplete := func(why string) error {
		return fmt.Errorf("%w (%s cannot be read back: %s)", ErrMessage, inv, why)
	}
	// neuter=0: the HTML is never displayed here, it goes back to the server as it is.
	err := z.call(ctx, "GetMsg", map[string]any{"_jsns": nsMail, "m": map[string]any{"id": inv, "neuter": 0}}, &rep)
	// The item was just read: an invitation now missing is one that cannot be read back.
	var f *zimbra.Fault
	switch {
	case errors.As(err, &f):
		return nil, incomplete(f.Code)
	case errors.Is(err, mail.ErrNotFound):
		return nil, incomplete("no such message")
	}
	if err != nil {
		return nil, err
	}
	if len(rep.M) == 0 || len(rep.M[0].Inv) == 0 || len(rep.M[0].Inv[0].Comp) == 0 {
		return nil, incomplete("no component")
	}
	i := &rep.M[0].Inv[0]
	v := &inviteZ{comp: i.Comp[0]}
	if v.comp["s"] == nil {
		return nil, incomplete("no start")
	}
	if len(i.TZ) > 0 {
		v.zones = i.TZ
	}
	if err := v.parts(inv, rep.M[0].MP); err != nil {
		return nil, incomplete(err.Error())
	}
	// The component gives the description and its HTML; the message parts stand in for them.
	if s := contentText(v.comp["desc"]); s != "" {
		v.text = s
	}
	v.html, err = z.writtenHTML(ctx, inv, v)
	switch {
	case errors.Is(err, mail.ErrNotFound), errors.Is(err, mail.ErrTooLarge), errors.Is(err, errNoHTML):
		return nil, incomplete("HTML description: " + err.Error())
	case err != nil:
		return nil, err
	}
	return v, nil
}

var errNoHTML = errors.New("not in the export of the item")

// writtenHTML reads the HTML of an invitation as it was written, empty if it has none. What GetMsg
// gives is cleaned for display, neuter=0 or not: comments and attributes are gone, and images are
// disarmed (dfsrc). Writing that back would lose them. The stored HTML is in the part of the message
// that holds it, asked as it was sent; an item without a file has no message, and only its iCalendar
// export holds it. An invitation received by mail has a part and no descHtml.
func (z *Zimbra) writtenHTML(ctx context.Context, inv string, v *inviteZ) (string, error) {
	if v.htmlPart != "" {
		blob, err := z.s.AttachmentBlob(ctx, inv, v.htmlPart)
		if err != nil {
			return "", err
		}
		return readText(blob)
	}
	if contentText(v.comp["descHtml"]) == "" {
		return "", nil
	}
	// The export of the whole item, whichever invitation is named.
	blob, err := z.c.ReadFile(ctx, mail.Token(ctx), inv, 0)
	if err != nil {
		return "", err
	}
	ics, err := readText(blob)
	if err != nil {
		return "", err
	}
	date := ""
	if l := elementList(v.comp["exceptId"]); len(l) > 0 {
		m, _ := l[0].(map[string]any)
		date, _ = m["d"].(string)
	}
	if html := altDesc(ics, date); html != "" {
		return html, nil
	}
	return "", errNoHTML
}

// readText reads a download, in UTF-8.
func readText(blob *mail.AttachmentBlob) (string, error) {
	defer blob.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(blob.Body, maxHTML+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxHTML {
		return "", mail.ErrTooLarge
	}
	r, err := charset.NewReader(bytes.NewReader(raw), blob.Type)
	if err != nil {
		return "", err
	}
	b, err := io.ReadAll(r)
	return string(b), err
}

var (
	unfold     = strings.NewReplacer("\r\n ", "", "\r\n\t", "", "\n ", "", "\n\t", "", "\r\n", "\n")
	unescapeIC = strings.NewReplacer(`\\`, `\`, `\;`, `;`, `\,`, `,`, `\n`, "\n", `\N`, "\n")
)

// altDesc finds the X-ALT-DESC of one date in an iCalendar export: date is the local time or day of
// its recurrence id, empty for the series.
func altDesc(ics, date string) string {
	var html, rid string
	event, alarm := false, false
	for _, line := range strings.Split(unfold.Replace(ics), "\n") {
		switch line {
		case "BEGIN:VEVENT":
			event, html, rid = true, "", ""
		case "END:VEVENT":
			if event && rid == date {
				return html
			}
			event = false
		case "BEGIN:VALARM", "END:VALARM":
			alarm = line == "BEGIN:VALARM"
		}
		if !event || alarm {
			continue
		}
		// A quoted parameter may hold a colon.
		quoted := false
		colon := strings.IndexFunc(line, func(r rune) bool {
			quoted = quoted != (r == '"')
			return r == ':' && !quoted
		})
		if colon < 0 {
			continue
		}
		name, _, _ := strings.Cut(line[:colon], ";")
		switch strings.ToUpper(name) {
		case "X-ALT-DESC":
			html = unescapeIC.Replace(line[colon+1:])
		case "RECURRENCE-ID":
			rid = line[colon+1:]
		}
	}
	return ""
}

// parts sorts the message of an invitation into its description and its files. Any part that is not
// the description is a file, whatever its disposition.
func (v *inviteZ) parts(inv string, list []mimeZ) error {
	for _, p := range list {
		ct := strings.ToLower(p.CT)
		if strings.HasPrefix(ct, "multipart/") {
			if err := v.parts(inv, p.MP); err != nil {
				return err
			}
			continue
		}
		body := p.CD != "attachment" && p.Filename == ""
		// A second body, the footer of a mailing list say, has no place in a description: it is kept
		// as the other parts are.
		if body && p.S > 0 && (ct == "text/plain" && v.textSeen || ct == "text/html" && v.htmlPart != "") {
			body = false
		}
		switch {
		case body && ct == "text/calendar":
		case body && (ct == "text/plain" || ct == "text/html"):
			if bool(p.Truncated) {
				return errors.New("description cut short")
			}
			if ct == "text/plain" && !v.textSeen {
				v.text, v.textSeen = p.Content, p.S > 0 || p.Content != ""
			}
			if ct == "text/html" && v.htmlPart == "" && (p.S > 0 || p.Content != "") {
				if p.Part == "" {
					return errors.New("HTML description without a part number")
				}
				v.htmlPart = p.Part
			}
		case p.Part == "":
			return errors.New("file without a part number")
		default:
			if p.CI != "" {
				v.inline = append(v.inline, inlineZ{p.CI, inv, p.Part})
				continue
			}
			v.attachments = append(v.attachments, map[string]any{"mid": inv, "part": p.Part})
		}
	}
	return nil
}

// contentText reads a text element, written alone or in an array.
func contentText(v any) string {
	if l := elementList(v); len(l) > 0 {
		m, _ := l[0].(map[string]any)
		s, _ := m["_content"].(string)
		return s
	}
	return ""
}

// elementList reads a repeated element, written alone or in an array.
func elementList(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	}
	return []any{v}
}

// sameNotes compares notes as a device sends them back: line endings and trailing blank lines are
// not a change.
func sameNotes(a, b string) bool {
	plain := func(s string) string { return strings.TrimRight(crlf(clean(s)), " \r\n") }
	return plain(a) == plain(b)
}

// sameRule compares two recurrences as a device sees them: it receives and sends back the defaults
// that Zimbra's rule leaves out.
func sameRule(a, b *Appointment) bool {
	if a.Recurrence == nil || b.Recurrence == nil {
		return a.Recurrence == nil && b.Recurrence == nil
	}
	return reflect.DeepEqual(recurrenceData(a), recurrenceData(b))
}

// changed says whether the device changed anything of an item.
func changed(old, a *Appointment) bool {
	was, is := old.comp(), a.comp()
	delete(was, "recur")
	delete(is, "recur")
	return !sameNotes(old.Notes, a.Notes) || !sameRule(old, a) || !reflect.DeepEqual(was, is)
}

// keepsDates refuses a change of a series that would lose what its dates have of their own. When the
// time or the rhythm of a series changes, Zimbra drops its modified dates (unless the class of
// service says otherwise), with their files and their properties.
func (v *inviteZ) keepsDates(x *apptZ, old, a *Appointment) error {
	was, is := old.comp(), a.comp()
	moved := !reflect.DeepEqual(was["s"], is["s"]) || !reflect.DeepEqual(was["allDay"], is["allDay"])
	if !moved && reflect.DeepEqual(was["e"], is["e"]) && sameRule(old, a) {
		return nil
	}
	refused := func(why string) error {
		return fmt.Errorf("%w (the series cannot change its time or rhythm: %s)", ErrMessage, why)
	}
	// Every date is counted, whether the device sends it back or not. A removed date that it sends
	// back is removed again after the series, unless the series moved to another day: the date would
	// then name no occurrence.
	otherDay := old.Start.In(old.Zone).Format("20060102") != a.Start.In(old.Zone).Format("20060102")
	for i := range x.Inv {
		inv := &x.Inv[i]
		if len(inv.Comp) == 0 || !bool(inv.Comp[0].Ex) {
			continue
		}
		if inv.Comp[0].Status != "CANC" {
			return refused("a modified date would be lost")
		}
		if otherDay {
			return refused("a removed date would come back")
		}
		at, err := inv.original(old.Zone)
		if err != nil {
			return refused(err.Error())
		}
		day := at.In(old.Zone).Format("20060102")
		if !slices.ContainsFunc(a.Exceptions, func(w Exception) bool { return w.Deleted && w.Original.In(old.Zone).Format("20060102") == day }) {
			return refused("a removed date would come back")
		}
	}
	// A date excluded by the rule names a time: it would not exclude anything at another one.
	for _, r := range elementList(v.comp["recur"]) {
		if m, _ := r.(map[string]any); moved && m["exclude"] != nil {
			return refused("an excluded date would come back")
		}
	}
	return nil
}

// ruled writes a new rhythm with the dates that the former rule excluded or added.
func (v *inviteZ) ruled(written any) any {
	new, _ := written.(map[string]any)
	former := elementList(v.comp["recur"])
	if new == nil || len(former) == 0 {
		return written
	}
	m, _ := former[0].(map[string]any)
	if x, ok := m["exclude"]; ok {
		new["exclude"] = x
	}
	add, _ := new["add"].(map[string]any)
	for _, x := range elementList(m["add"]) {
		if was, _ := x.(map[string]any); add != nil && was["dates"] != nil {
			add["dates"] = was["dates"]
		}
	}
	return new
}

// unshown are the elements a device never shows: they go back as they were read.
var unshown = []string{"uid", "category", "comment", "contact", "geo", "url", "xprop", "priority", "draft", "neverSent", "exceptId"}

// rewrite writes the message that replaces this invitation. old is what the device had and a what it
// wants now. ownDates is false when the invitation read is that of the series and a single date is
// written from it: its dates are then not those of that date.
func (v *inviteZ) rewrite(old, a *Appointment, ownDates bool) map[string]any {
	was, c := old.comp(), a.comp()
	same := func(keys ...string) bool {
		for _, k := range keys {
			if !reflect.DeepEqual(was[k], c[k]) {
				return false
			}
		}
		return true
	}
	asRead := func(keys ...string) {
		for _, k := range keys {
			delete(c, k)
			if x, ok := v.comp[k]; ok {
				c[k] = x
			}
		}
	}
	if ownDates && same("s", "e", "allDay") {
		asRead("s", "e", "dur")
	}
	for _, k := range []string{"class", "status", "or"} {
		if same(k) {
			asRead(k)
		}
	}
	if same("fb") {
		asRead("fb", "transp")
	}
	if sameRule(old, a) {
		asRead("recur")
	} else if r := v.ruled(c["recur"]); r != nil {
		c["recur"] = r
	}
	if same("alarm") {
		asRead("alarm")
	} else if l := v.alarms(c["alarm"]); l != nil {
		c["alarm"] = l
	}
	if at := v.attendees(old, a, c["at"]); at != nil {
		c["at"] = at
	}
	for _, k := range unshown {
		if x, ok := v.comp[k]; ok {
			c[k] = x
		}
	}
	if l, ok := c["alarm"]; ok {
		c["alarm"] = withoutEmptyDesc(l)
	}

	text, shownHTML := v.text, v.html
	if !sameNotes(old.Notes, a.Notes) {
		// The former HTML would contradict the new text, and clients show it first.
		text, shownHTML = a.Notes, ""
		var x []any
		for _, p := range elementList(c["xprop"]) {
			if m, _ := p.(map[string]any); !strings.EqualFold(fmt.Sprint(m["name"]), "X-ALT-DESC") {
				x = append(x, p)
			}
		}
		delete(c, "xprop")
		if x != nil {
			c["xprop"] = x
		}
	}
	body := map[string]any{"ct": "text/plain", "content": map[string]any{"_content": text}}
	attachments := slices.Clone(v.attachments)
	var related []any // the images of the HTML keep their Content-ID only inside it
	for _, f := range v.inline {
		cited := map[string]any{"mid": f.mid, "part": f.part}
		if strings.Contains(shownHTML, "cid:"+strings.Trim(f.ci, "<>")) {
			// Zimbra puts the angle brackets itself.
			related = append(related, map[string]any{"ci": strings.Trim(f.ci, "<>"), "attach": map[string]any{"mp": []any{cited}}})
		} else {
			attachments = append(attachments, cited)
		}
	}
	if shownHTML != "" && !(v.comp["descHtml"] == nil && saysOnlyTheText(shownHTML, text)) {
		shown := map[string]any{"ct": "text/html", "content": map[string]any{"_content": shownHTML}}
		if related != nil {
			shown = map[string]any{"ct": "multipart/related", "mp": append([]any{shown}, related...)}
		}
		body = map[string]any{"ct": "multipart/alternative", "mp": []any{body, shown}}
	}
	inv := map[string]any{"comp": []any{c}}
	if v.zones != nil {
		inv["tz"] = v.zones
	}
	m := map[string]any{"su": map[string]any{"_content": a.Subject}, "inv": inv, "mp": []any{body}}
	// The message is rebuilt from the request: a file not cited in it disappears.
	if len(attachments) > 0 {
		m["attach"] = map[string]any{"mp": attachments}
	}
	return m
}

// madeHTML is the HTML that Zimbra makes of a note without HTML, when the item has a file.
var madeHTML = regexp.MustCompile(`^<html><body>\r?\n<pre style="font-family: ?monospace; ?font-size: ?14px">\r?\n([^<]*)</pre>\r?\n</body></html>\r?\n?$`)

// saysOnlyTheText recognises that HTML when it says nothing more than the note: written back, it
// would become the item's own description in HTML, which it never had.
func saysOnlyTheText(h, text string) bool {
	in := madeHTML.FindStringSubmatch(h)
	return in != nil && sameNotes(html.UnescapeString(in[1]), text)
}

// withoutEmptyDesc drops the empty description that GetMsg shows on an alarm that has none: written
// back, it would be an empty one.
func withoutEmptyDesc(alarms any) []any {
	var out []any
	for _, x := range elementList(alarms) {
		if m, ok := x.(map[string]any); ok && m["desc"] != nil && contentText(m["desc"]) == "" {
			m = maps.Clone(m)
			delete(m, "desc")
			x = m
		}
		out = append(out, x)
	}
	return out
}

// alarms replaces the reminder a device shows, and keeps the others (by mail, before the end…).
func (v *inviteZ) alarms(reminder any) []any {
	var out []any
	replaced := false
	for _, x := range elementList(v.comp["alarm"]) {
		var one compZ
		b, err := json.Marshal(map[string]any{"alarm": x})
		if err == nil {
			err = json.Unmarshal(b, &one)
		}
		if err == nil && !replaced && one.reminder() >= 0 {
			replaced = true
			continue
		}
		out = append(out, x)
	}
	if reminder != nil {
		out = append(out, reminder)
	}
	return out
}

// attendees gives each attendee already known as it was read, with what the device changed of it.
func (v *inviteZ) attendees(old, a *Appointment, written any) []any {
	read := map[string]map[string]any{}
	for _, x := range elementList(v.comp["at"]) {
		if m, ok := x.(map[string]any); ok {
			email, _ := m["a"].(string)
			read[strings.ToLower(email)] = m
		}
	}
	before := map[string]Attendee{}
	for _, p := range old.Attendees {
		before[strings.ToLower(p.Email)] = p
	}
	now := elementList(written)
	var out []any
	for i, p := range a.Attendees {
		key := strings.ToLower(p.Email)
		m, ok := read[key]
		if !ok {
			out = append(out, now[i])
			continue
		}
		m = maps.Clone(m)
		w, _ := now[i].(map[string]any)
		q := before[key]
		if p.Name != q.Name {
			m["d"] = p.Name
		}
		if p.Optional != q.Optional {
			m["role"] = w["role"]
		}
		if p.Resource != q.Resource {
			delete(m, "cutype")
			if p.Resource {
				m["cutype"] = "RES"
			}
		}
		out = append(out, m)
	}
	return out
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/eas/wbxml"
	"github.com/fluid-ng/modules/front/internal/mail"
)

const (
	maxResults     = 100
	searchBodySize = 5120 // a list of results does not need whole bodies
	maxRecipients  = 20
)

func quoted(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

// readPage reads Range, both ends included, and brings it down to what we agree to return.
func readPage(s string) (start, count int) {
	a, b, _ := strings.Cut(s, "-")
	start, _ = strconv.Atoi(a)
	end, err := strconv.Atoi(b)
	if err != nil || end < start {
		return start, maxResults
	}
	return start, min(end-start+1, maxResults)
}

func formatRange(start, n int) string {
	if n == 0 {
		return "0-0"
	}
	return fmt.Sprintf("%d-%d", start, start+n-1)
}

func storeResponse(status string, extra ...wbxml.Node) *wbxml.Element {
	p := wbxml.PageSearch
	return wbxml.E(p, "Search", e(p, "Status", "1"), wbxml.E(p, "Response",
		wbxml.E(p, "Store", append([]wbxml.Node{e(p, "Status", status)}, extra...)...)))
}

// search answers Search: the mailbox, or the directory.
func (s *Server) search(rq *request) (*wbxml.Element, error) {
	store := rq.doc.Find("Store")
	switch strings.ToLower(text(store, "Name")) {
	case "mailbox":
		return s.searchMailbox(rq, store)
	case "gal":
		return s.searchDirectory(rq, store)
	}
	return storeResponse("2"), nil // only the mailbox and the directory exist here
}

// mailboxQuery translates the EAS query. SOGo only searches the subject and the sender, as IMAP
// requires; Zimbra has a content index, and all the text goes through it.
func mailboxQuery(q *wbxml.Element) string {
	var t []string
	for _, f := range q.FindAll("FreeText") {
		for _, word := range strings.FieldsFunc(string(contentOf(f)), func(r rune) bool { return r == ' ' || r == ';' }) {
			t = append(t, quoted(word))
		}
	}
	if len(t) == 0 {
		return ""
	}
	var ids []string
	addID := func(id string) {
		if id != "" && id != "0" {
			ids = append(ids, "inid:"+quoted(id))
		}
	}
	for _, c := range q.FindAll("CollectionId") {
		addID(string(contentOf(c)))
	}
	for _, eq := range q.FindAll("EqualTo") {
		if eq.Find("CollectionId") != nil {
			addID(text(eq, "Value"))
		}
	}
	if len(ids) > 0 {
		t = append(t, "("+strings.Join(ids, " OR ")+")")
	}
	date := func(name, op string) {
		if el := q.Find(name); el != nil {
			if d, err := time.Parse(dateFormat, text(el, "Value")); err == nil {
				t = append(t, op+":"+strconv.FormatInt(d.UnixMilli(), 10))
			}
		}
	}
	date("GreaterThan", "after")
	date("LessThan", "before")
	return strings.Join(t, " ")
}

func (s *Server) searchMailbox(rq *request, store *wbxml.Element) (*wbxml.Element, error) {
	p := wbxml.PageSearch
	query := mailboxQuery(store.Find("Query"))
	if query == "" {
		return storeResponse("2"), nil
	}
	start, count := readPage(text(store, "Range"))
	// No MIME and no whole body in a list: an opened result is read again through ItemOperations.
	o := readOptions(store, Options{Body: "1"})
	if o.Body == "4" {
		o.Body = "2"
	}
	if o.Truncation == 0 || o.Truncation > searchBodySize {
		o.Truncation = searchBodySize
	}
	r, err := s.src.Search(rq.ctx, query, start, count)
	if errors.Is(err, ErrQuery) {
		return storeResponse("2"), nil
	}
	if err != nil {
		return nil, err
	}
	var nodes []wbxml.Node
	for _, t := range r.Messages {
		m, err := s.src.Message(rq.ctx, t.ID)
		if errors.Is(err, mail.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		d, err := messageData(rq.ctx, s.src, m, o)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, wbxml.E(p, "Result", e(wbxml.PageAirSync, "Class", "Email"), e(p, "LongId", t.ID),
			e(wbxml.PageAirSync, "CollectionId", t.Folder), wbxml.E(p, "Properties", d...)))
	}
	total := start + len(nodes)
	if r.More {
		total++ // Zimbra says there are others, not how many
	}
	nodes = append(nodes, e(p, "Range", formatRange(start, len(nodes))), e(p, "Total", strconv.Itoa(total)))
	return storeResponse("1", nodes...), nil
}

func (s *Server) searchDirectory(rq *request, store *wbxml.Element) (*wbxml.Element, error) {
	p, g := wbxml.PageSearch, wbxml.PageGAL
	start, count := readPage(text(store, "Range"))
	l, err := s.src.Contacts(rq.ctx, text(store, "Query"))
	if err != nil {
		return nil, err
	}
	var nodes []wbxml.Node
	for i := start; i < len(l) && len(nodes) < count; i++ {
		nodes = append(nodes, wbxml.E(p, "Result", wbxml.E(p, "Properties",
			e(g, "DisplayName", l[i].Label()), e(g, "EmailAddress", l[i].Email))))
	}
	nodes = append(nodes, e(p, "Range", formatRange(start, len(nodes))), e(p, "Total", strconv.Itoa(len(l))))
	return storeResponse("1", nodes...), nil
}

// resolveRecipients answers ResolveRecipients. SOGo only handles availability there; here the
// command resolves names, and says nothing of availability or certificates.
func (s *Server) resolveRecipients(rq *request) (*wbxml.Element, error) {
	p := wbxml.PageResolveRecipients
	out := []wbxml.Node{e(p, "Status", "1")}
	limit := maxRecipients
	if v, err := strconv.Atoi(text(rq.doc, "MaxAmbiguousRecipients")); err == nil && v > 0 {
		limit = min(v, maxRecipients)
	}
	for _, to := range rq.doc.FindAll("To") {
		target := string(contentOf(to))
		l, err := s.src.Contacts(rq.ctx, target)
		if err != nil {
			return nil, err
		}
		// An exact address settles it, even if other entries look like it.
		for _, a := range l {
			if strings.EqualFold(a.Email, target) {
				l = []mail.Address{a}
				break
			}
		}
		status := "1"
		switch {
		case len(l) == 0:
			status = "4"
		case len(l) > 1:
			status = "2"
		}
		r := []wbxml.Node{e(p, "To", target), e(p, "Status", status), e(p, "RecipientCount", strconv.Itoa(len(l)))}
		for i, a := range l {
			if i == limit {
				break
			}
			r = append(r, wbxml.E(p, "Recipient", e(p, "Type", "1"), e(p, "DisplayName", a.Label()), e(p, "EmailAddress", a.Email)))
		}
		out = append(out, wbxml.E(p, "Response", r...))
	}
	return wbxml.E(p, "ResolveRecipients", out...), nil
}

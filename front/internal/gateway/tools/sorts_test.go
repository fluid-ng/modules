// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

func TestSorts(t *testing.T) {
	one := func(v string) []string { return []string{v} }
	id := func(n int) string { return strings.Repeat("a", n-len("@x.example")) + "@x.example" }
	list := func(n int) string { return strings.Repeat("a", n-len(".example")) + ".example" }
	addr := func(n int) string { return strings.Repeat("a", n-len("@x.example")) + "@x.example" }
	var twelve []string
	for _, c := range "abcdefghijkl" {
		twelve = append(twelve, " "+string(c)+"@example.org")
	}
	for _, c := range []struct {
		name string
		in   core.SortHeaders
		want headerItem
	}{
		{"all, valid", core.SortHeaders{
			MessageID:       one(" <20261127.4f2a@lettres.example.org>"),
			InReplyTo:       one(" <a@x.example>\t<b@x.example>"),
			ListID:          one(" Annonces <Annonces.Lettres.Example.org>"),
			ListUnsubscribe: one(" <mailto:u@example.org>, <https://example.org/u>"),
			AutoSubmitted:   one(" auto-generated"),
			Precedence:      one(" bulk"),
			DeliveredTo:     []string{" compte@example.org", " <liste@example.org>"},
		}, headerItem{MessageID: "20261127.4f2a@lettres.example.org", InReplyTo: []string{"a@x.example", "b@x.example"},
			ListID: "annonces.lettres.example.org", ListUnsubscribe: true, AutoSubmitted: "auto-generated",
			Precedence: "bulk", DeliveredTo: []string{"compte@example.org", "liste@example.org"}}},
		{"unavailable: nothing else", core.SortHeaders{Unavailable: true, MessageID: one(" <a@x.example>")},
			headerItem{HeadersUnavailable: true}},
		{"nothing", core.SortHeaders{}, headerItem{}},

		// msg-id
		{"a message id without brackets", core.SortHeaders{MessageID: one(" a@x.example")}, headerItem{}},
		{"a message id without @", core.SortHeaders{MessageID: one(" <a.x.example>")}, headerItem{}},
		{"a message id with a space", core.SortHeaders{MessageID: one(" <a b@x.example>")}, headerItem{}},
		{"a message id with a byte not ASCII", core.SortHeaders{MessageID: one(" <\xc3\xa9t\xc3\xa9@x.example>")}, headerItem{}},
		{"a message id in Latin-1", core.SortHeaders{MessageID: one(" <\xe9@x.example>")}, headerItem{}},
		{"a message id of 250 characters", core.SortHeaders{MessageID: one(" <" + id(250) + ">")}, headerItem{MessageID: id(250)}},
		{"of 251, left out, not cut", core.SortHeaders{MessageID: one(" <" + id(251) + ">")}, headerItem{}},
		{"the first <…> decides", core.SortHeaders{MessageID: one(" <bad> <a@x.example>")}, headerItem{}},
		{"a comment before it", core.SortHeaders{MessageID: one(" (relay) <a@x.example>")}, headerItem{MessageID: "a@x.example"}},
		{"a control in it", core.SortHeaders{MessageID: one(" <a\x00b@x.example>")}, headerItem{}},
		{"an invisible one (Cf)", core.SortHeaders{MessageID: one(" <a\u200bb@x.example>")}, headerItem{}},
		{"a passage drawn backwards", core.SortHeaders{MessageID: one(" <\u202eelpmaxe.x@a>")}, headerItem{}},
		{"the first occurrence decides", core.SortHeaders{MessageID: []string{" bad", " <a@x.example>"}}, headerItem{}},
		{"an occurrence past 4096 bytes", core.SortHeaders{MessageID: one(" <a@x.example> " + strings.Repeat("a", 4096))}, headerItem{}},

		// In-Reply-To
		{"in reply to: duplicates and a bad one dropped", core.SortHeaders{InReplyTo: one(" <a@x.example> <a@x.example> <bad> <b@x.example>")},
			headerItem{InReplyTo: []string{"a@x.example", "b@x.example"}}},
		{"in reply to: 4 at most", core.SortHeaders{InReplyTo: one("<a@x.example><b@x.example><c@x.example><d@x.example><e@x.example>")},
			headerItem{InReplyTo: []string{"a@x.example", "b@x.example", "c@x.example", "d@x.example"}}},
		{"in reply to: none valid", core.SortHeaders{InReplyTo: one(" <a b> <c>")}, headerItem{}},
		{"in reply to: only the first occurrence", core.SortHeaders{InReplyTo: []string{" <a@x.example>", " <b@x.example>"}},
			headerItem{InReplyTo: []string{"a@x.example"}}},

		// List-Id
		{"a list id with an encoded word in its phrase", core.SortHeaders{ListID: one(" =?utf-8?q?Annonces?= <a.example.org>")},
			headerItem{ListID: "a.example.org"}},
		{"a list id without a dot", core.SortHeaders{ListID: one(" <annonces>")}, headerItem{}},
		{"a list id with a dot at its edge", core.SortHeaders{ListID: one(" <.a.example>")}, headerItem{}},
		{"a list id with two dots", core.SortHeaders{ListID: one(" <a..example>")}, headerItem{}},
		{"a list id with a space", core.SortHeaders{ListID: one(" <a b.example>")}, headerItem{}},
		{"a list id of 255 bytes", core.SortHeaders{ListID: one(" <" + list(255) + ">")}, headerItem{ListID: list(255)}},
		{"of 256, left out", core.SortHeaders{ListID: one(" <" + list(256) + ">")}, headerItem{}},
		{"a list id with a Kelvin sign", core.SortHeaders{ListID: one(" <\u212a.example>")}, headerItem{}},
		{"a list id without brackets", core.SortHeaders{ListID: one(" a.example.org")}, headerItem{}},

		// List-Unsubscribe
		{"unsubscribe in capitals", core.SortHeaders{ListUnsubscribe: one(" <MAILTO:u@example.org>")}, headerItem{ListUnsubscribe: true}},
		{"unsubscribe by HTTPS", core.SortHeaders{ListUnsubscribe: one(" <HTTPS://example.org/u>")}, headerItem{ListUnsubscribe: true}},
		{"unsubscribe by HTTP", core.SortHeaders{ListUnsubscribe: one(" <http://example.org/u>")}, headerItem{ListUnsubscribe: true}},
		{"unsubscribe by another scheme", core.SortHeaders{ListUnsubscribe: one(" <ftp://example.org/u>, <httpx://example.org>")}, headerItem{}},
		{"unsubscribe without brackets", core.SortHeaders{ListUnsubscribe: one(" mailto:u@example.org")}, headerItem{}},
		{"unsubscribe with a long s", core.SortHeaders{ListUnsubscribe: one(" <http\u017f://example.org/u>")}, headerItem{}},
		{"unsubscribe hidden by an invisible", core.SortHeaders{ListUnsubscribe: one(" <mai\u200blto:u@example.org>")}, headerItem{}},

		// Auto-Submitted and Precedence
		{"Zimbra's out-of-office reply", core.SortHeaders{AutoSubmitted: one(" auto-replied (zimbra; vacation)")}, headerItem{AutoSubmitted: "auto-replied"}},
		{"a parameter", core.SortHeaders{AutoSubmitted: one(" auto-generated; owner-email=\"a@x.example\"")}, headerItem{AutoSubmitted: "auto-generated"}},
		{"a comment before the word", core.SortHeaders{AutoSubmitted: one(" (x) auto-replied")}, headerItem{}},
		{"in capitals", core.SortHeaders{AutoSubmitted: one(" Auto-Replied")}, headerItem{AutoSubmitted: "auto-replied"}},
		{"no is kept", core.SortHeaders{AutoSubmitted: one(" no")}, headerItem{AutoSubmitted: "no"}},
		{"a hyphen first", core.SortHeaders{AutoSubmitted: one(" -auto")}, headerItem{}},
		{"an underscore in Auto-Submitted", core.SortHeaders{AutoSubmitted: one(" auto_replied")}, headerItem{}},
		{"40 characters", core.SortHeaders{AutoSubmitted: one(" " + strings.Repeat("a", 40))}, headerItem{AutoSubmitted: strings.Repeat("a", 40)}},
		{"41, left out", core.SortHeaders{AutoSubmitted: one(" " + strings.Repeat("a", 41))}, headerItem{}},
		{"an invisible in the word", core.SortHeaders{AutoSubmitted: one(" auto\u200b-replied")}, headerItem{}},
		{"a Kelvin sign in the word", core.SortHeaders{Precedence: one(" \u212aunk")}, headerItem{}},
		{"precedence with its comment", core.SortHeaders{Precedence: one(" bulk (liste)")}, headerItem{Precedence: "bulk"}},
		{"precedence with an underscore", core.SortHeaders{Precedence: one("\tJUNK_x")}, headerItem{Precedence: "junk_x"}},
		{"precedence empty", core.SortHeaders{Precedence: one("   ")}, headerItem{}},

		// Delivered-To
		{"delivered to: duplicates, whatever the case", core.SortHeaders{DeliveredTo: []string{" me@example.org", " ME@Example.org", " <other@example.org>"}},
			headerItem{DeliveredTo: []string{"me@example.org", "other@example.org"}}},
		{"delivered to: 10 at most", core.SortHeaders{DeliveredTo: twelve},
			headerItem{DeliveredTo: []string{"a@example.org", "b@example.org", "c@example.org", "d@example.org", "e@example.org",
				"f@example.org", "g@example.org", "h@example.org", "i@example.org", "j@example.org"}}},
		{"delivered to: none of these is an address", core.SortHeaders{DeliveredTo: []string{" no at", " a@b@x.example", " @x.example",
			" x@", " Moi <me@example.org>", " =?utf-8?q?Moi?= <me@example.org>", " <me@example.org", " me @example.org"}}, headerItem{}},
		{"delivered to: 254 characters", core.SortHeaders{DeliveredTo: one(" " + addr(254))}, headerItem{DeliveredTo: []string{addr(254)}}},
		{"delivered to: 255, left out", core.SortHeaders{DeliveredTo: one(" " + addr(255))}, headerItem{}},
		{"delivered to: a local part not in ASCII", core.SortHeaders{DeliveredTo: one(" j\u00e9r\u00f4me@example.org")},
			headerItem{DeliveredTo: []string{"j\u00e9r\u00f4me@example.org"}}},
		{"delivered to: a domain in Unicode", core.SortHeaders{DeliveredTo: one(" me@exemple.caf\u00e9")},
			headerItem{DeliveredTo: []string{"me@exemple.caf\u00e9"}}},
		{"delivered to: a confusable, as it is", core.SortHeaders{DeliveredTo: one(" me@p\u0430ypal.example")},
			headerItem{DeliveredTo: []string{"me@p\u0430ypal.example"}}},
		{"delivered to: an invisible", core.SortHeaders{DeliveredTo: one(" pay\u200bpal@example.org")}, headerItem{}},
		{"delivered to: a byte not UTF-8", core.SortHeaders{DeliveredTo: one(" m\xffe@example.org")}, headerItem{}},
		{"delivered to: an occurrence past 4096 bytes, the next kept", core.SortHeaders{DeliveredTo: []string{" " + strings.Repeat("a", 4097) + "@x.example",
			" me@example.org"}}, headerItem{DeliveredTo: []string{"me@example.org"}}},
	} {
		var got headerItem
		got.setSorts(c.in)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got  %#v\n want %#v", c.name, got, c.want)
		}
	}
}

// Through the tools: the fields come in each hit and in mail_read, after has_attachment and before
// link, each omitted when it has none.
func TestSortsThroughTools(t *testing.T) {
	f := newFixture(t, perimeter.Perimeter{})
	items := f.search(t, `{"limit":50}`).Items
	byCore := map[string]headerItem{}
	for i, id := range f.coreIDs(t, items) {
		byCore[id] = items[i]
	}
	l := byCore[f.seed.List]
	if l.MessageID != "20261127090000.4f2a@lettres.example" || l.ListID != "annonces.lettres.example" || !l.ListUnsubscribe ||
		l.Precedence != "bulk" || !reflect.DeepEqual(l.DeliveredTo, []string{"essai-a@example.test"}) || l.HeadersUnavailable {
		t.Errorf("the list's letter: %#v", l)
	}
	if v := byCore[f.seed.Vacation]; v.AutoSubmitted != "auto-replied" ||
		!reflect.DeepEqual(v.InReplyTo, []string{"reunion.1@example.test"}) || v.MessageID != "" {
		t.Errorf("the out-of-office reply: %#v", v)
	}
	if s := byCore[f.seed.Sent]; s.MessageID != "rdv.2@example.test" || !reflect.DeepEqual(s.InReplyTo, []string{"rdv.1@fibre.example"}) {
		t.Errorf("the answer in the thread: %#v", s)
	}
	if o := byCore[f.seed.Old]; !o.HeadersUnavailable || o.MessageID != "" {
		t.Errorf("the old one: %#v", o)
	}

	b, p := call(t, f.env, NameSearch, `{"limit":50}`)
	if p != nil {
		t.Fatal(p.Code)
	}
	var raw struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(b.([]byte), &raw); err != nil {
		t.Fatal(err)
	}
	for i, id := range f.coreIDs(t, items) {
		s := string(raw.Items[i])
		switch id {
		case f.seed.List:
			at, mid, link := strings.Index(s, `"has_attachment"`), strings.Index(s, `"message_id"`), strings.Index(s, `"link"`)
			if at < 0 || mid < at || link < mid || strings.Contains(s, `"headers_unavailable"`) || strings.Contains(s, `"in_reply_to"`) {
				t.Errorf("the list's letter: %s", s)
			}
		case f.seed.Old:
			if !strings.Contains(s, `"headers_unavailable":true`) {
				t.Errorf("the old one: %s", s)
			}
		case f.seed.Tagged:
			for _, k := range []string{"message_id", "in_reply_to", "list_id", "list_unsubscribe", "auto_submitted", "precedence",
				"delivered_to", "headers_unavailable"} {
				if strings.Contains(s, `"`+k+`"`) {
					t.Errorf("a message without them carries %s: %s", k, s)
				}
			}
		}
	}

	m := f.read(t, `{"id":"`+f.seal(opaque.Message, f.seed.Vacation)+`"}`)
	if m.AutoSubmitted != "auto-replied" || !reflect.DeepEqual(m.InReplyTo, []string{"reunion.1@example.test"}) {
		t.Errorf("mail_read: %#v", m.headerItem)
	}
}

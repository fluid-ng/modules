// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"reflect"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

func TestSortHeaders(t *testing.T) {
	// raw is a field whose line, CRLF included, is n bytes long.
	raw := func(name string, n int) string {
		head := name + ":"
		return head + strings.Repeat("a", n-len(head)-2) + "\r\n"
	}
	many := strings.Repeat("Delivered-To: <x@example.org>\r\n", 51)
	fifty := make([]string, 50)
	for i := range fifty {
		fifty[i] = " <x@example.org>"
	}
	for _, c := range []struct {
		name, block string
		want        core.SortHeaders
	}{
		{"all seven, in CRLF", "Received: from a\r\nMessage-ID: <1@example.org>\r\nIn-Reply-To: <0@example.org>\r\n" +
			"List-Id: Annonces <a.example.org>\r\nList-Unsubscribe: <mailto:u@example.org>\r\n" +
			"Auto-Submitted: auto-replied (zimbra; vacation)\r\nPrecedence: bulk\r\n" +
			"Delivered-To: me@example.org\r\nDelivered-To: list@example.org\r\nSubject: s\r\n\r\nbody\r\n",
			core.SortHeaders{MessageID: []string{" <1@example.org>"}, InReplyTo: []string{" <0@example.org>"},
				ListID: []string{" Annonces <a.example.org>"}, ListUnsubscribe: []string{" <mailto:u@example.org>"},
				AutoSubmitted: []string{" auto-replied (zimbra; vacation)"}, Precedence: []string{" bulk"},
				DeliveredTo: []string{" me@example.org", " list@example.org"}}},
		{"in LF", "List-Id: <a.example.org>\nPrecedence: list\n\nbody\n",
			core.SortHeaders{ListID: []string{" <a.example.org>"}, Precedence: []string{" list"}}},
		{"folded by CRLF and a space, by LF and a tab, on three lines",
			"List-Id: Annonces\r\n <a.example.org>\r\nIn-Reply-To: <0@example.org>\n\t<1@example.org>\r\n  <2@example.org>\r\n\r\n",
			core.SortHeaders{ListID: []string{" Annonces <a.example.org>"},
				InReplyTo: []string{" <0@example.org>\t<1@example.org>  <2@example.org>"}}},
		{"names without case, blanks before the colon", "LIST-ID: <a.example.org>\r\nprecedence : bulk\r\n\r\n",
			core.SortHeaders{ListID: []string{" <a.example.org>"}, Precedence: []string{" bulk"}}},
		{"the first occurrence decides", "Message-ID: <1@example.org>\r\nMessage-ID: <2@example.org>\r\n\r\n",
			core.SortHeaders{MessageID: []string{" <1@example.org>"}}},
		{"50 Delivered-To at most", many + "\r\n", core.SortHeaders{DeliveredTo: fifty}},
		{"an occurrence of 4096 bytes is kept", raw("Precedence", 4096) + "\r\n",
			core.SortHeaders{Precedence: []string{strings.Repeat("a", 4096-len("Precedence:")-2)}}},
		{"one of 4097 is left out, and the next one does not stand in for it",
			raw("Precedence", 4097) + "Precedence: bulk\r\n\r\n", core.SortHeaders{}},
		{"folded past 4096 bytes, left out", "List-Id: <a.example.org>\r\n " + strings.Repeat("a", 4100) + "\r\n\r\n",
			core.SortHeaders{}},
		{"a Delivered-To too long is left out, the others stay",
			raw("Delivered-To", 5000) + "Delivered-To: me@example.org\r\n\r\n",
			core.SortHeaders{DeliveredTo: []string{" me@example.org"}}},
		{"a continuation before any field", " List-Id: <a.example.org>\r\nPrecedence: bulk\r\n\r\n",
			core.SortHeaders{Precedence: []string{" bulk"}}},
		{"a line without a colon ends the field above and takes no continuation",
			"List-Id: <a.example.org>\r\nno colon here\r\n <b.example.org>\r\n\r\n",
			core.SortHeaders{ListID: []string{" <a.example.org>"}}},
		{"names that are none", "List Id: <a.example.org>\r\nList-Id\x00: <b.example.org>\r\n: <c.example.org>\r\n" +
			strings.Repeat("x", 77) + ": y\r\n\r\n", core.SortHeaders{}},
		{"a NUL and 8-bit bytes in a value stay as they are", "Precedence: bu\x00lk\r\nDelivered-To: m\xe9@example.org\r\n\r\n",
			core.SortHeaders{Precedence: []string{" bu\x00lk"}, DeliveredTo: []string{" m\xe9@example.org"}}},
		{"an encoded word is not decoded", "List-Id: =?utf-8?q?Annonces?= <a.example.org>\r\n\r\n",
			core.SortHeaders{ListID: []string{" =?utf-8?q?Annonces?= <a.example.org>"}}},
		{"the body is not read", "Precedence: bulk\r\n\r\nList-Id: <body.example.org>\r\n",
			core.SortHeaders{Precedence: []string{" bulk"}}},
		{"nor after LF CRLF", "Precedence: bulk\n\r\nList-Id: <body.example.org>\r\n",
			core.SortHeaders{Precedence: []string{" bulk"}}},
		{"LF and CRLF mixed", "Precedence: bulk\nList-Id: <a.example.org>\r\nAuto-Submitted: no\n\n",
			core.SortHeaders{Precedence: []string{" bulk"}, ListID: []string{" <a.example.org>"}, AutoSubmitted: []string{" no"}}},
		{"a CR alone does not end a line", "List-Id: <a.example.org>\rPrecedence: bulk\r\n\r\n",
			core.SortHeaders{ListID: []string{" <a.example.org>\rPrecedence: bulk"}}},
		{"the end of the message without an empty line", "Precedence: bulk\r\nList-Id: <a.example.org>",
			core.SortHeaders{Precedence: []string{" bulk"}, ListID: []string{" <a.example.org>"}}},
		{"nothing", "", core.SortHeaders{}},
	} {
		if got := sortHeaders([]byte(c.block)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got  %#v\n want %#v", c.name, got, c.want)
		}
	}
}

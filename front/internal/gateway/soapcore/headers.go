// SPDX-License-Identifier: AGPL-3.0-or-later

package soapcore

import (
	"bytes"
	"strings"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// The bounds of the decoding, before the tools see anything. An occurrence longer than
// maxOccurrence is left out, never cut: a cut identifier would be another one. maxFieldName is
// RFC 5322's line limit for a name alone.
const (
	maxOccurrence  = 4096
	maxDeliveredTo = 50
	maxFieldName   = 76
)

// sortField is one header that sorts mail: where its values go, and how many occurrences count.
type sortField struct {
	values func(*core.SortHeaders) *[]string
	most   int
}

// sortFields are the headers read, by their names in lower case. A single-valued header counts by
// its first occurrence: the top one, added last, by the list or by our MTA. When it fails, the
// header is left out, and no occurrence below stands in for it.
var sortFields = map[string]sortField{
	"message-id":       {func(s *core.SortHeaders) *[]string { return &s.MessageID }, 1},
	"in-reply-to":      {func(s *core.SortHeaders) *[]string { return &s.InReplyTo }, 1},
	"list-id":          {func(s *core.SortHeaders) *[]string { return &s.ListID }, 1},
	"list-unsubscribe": {func(s *core.SortHeaders) *[]string { return &s.ListUnsubscribe }, 1},
	"auto-submitted":   {func(s *core.SortHeaders) *[]string { return &s.AutoSubmitted }, 1},
	"precedence":       {func(s *core.SortHeaders) *[]string { return &s.Precedence }, 1},
	"delivered-to":     {func(s *core.SortHeaders) *[]string { return &s.DeliveredTo }, maxDeliveredTo},
}

// sortHeaders decodes a header block into the raw values of the headers that sort mail. A line
// ends at LF, a CR just before it removed; the first empty line ends the block. A line that
// starts with a space or a tab continues the field above: unfolding takes the line break out and
// keeps the blank. Any other line without a valid name and its colon is left out, and so is a
// continuation that follows no field. Nothing is decoded (RFC 2047): the bytes stay as they are,
// and the tools' clean deals with them.
func sortHeaders(block []byte) core.SortHeaders {
	var out core.SortHeaders
	seen := map[string]int{}
	var field *sortField // the field the current line belongs to, nil when not one of ours
	var name string
	var value []byte
	raw := 0 // bytes of the current field as it came: its name, its lines and their breaks
	flush := func() {
		if field == nil {
			return
		}
		f := field
		field = nil
		seen[name]++
		if seen[name] > f.most || raw > maxOccurrence {
			return
		}
		v := f.values(&out)
		*v = append(*v, string(value))
	}
	for len(block) > 0 {
		line, size := block, len(block)
		if i := bytes.IndexByte(block, '\n'); i >= 0 {
			line, block, size = block[:i], block[i+1:], i+1
		} else {
			block = nil
		}
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 {
			break
		}
		if line[0] == ' ' || line[0] == '\t' {
			raw += size
			if field != nil && raw <= maxOccurrence {
				value = append(value, line...)
			}
			continue
		}
		flush()
		raw = size
		colon := bytes.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		nb := bytes.TrimRight(line[:colon], " \t")
		if !fieldName(nb) {
			continue
		}
		lower := strings.ToLower(string(nb))
		f, ok := sortFields[lower]
		if !ok {
			continue
		}
		field, name = &f, lower
		value = append(value[:0], line[colon+1:]...)
	}
	flush()
	return out
}

// fieldName says whether n is a header's name: 1 to maxFieldName printable ASCII characters,
// without a colon or a space (RFC 5322, ftext).
func fieldName(n []byte) bool {
	if len(n) == 0 || len(n) > maxFieldName {
		return false
	}
	for _, c := range n {
		if c < 33 || c > 126 || c == ':' {
			return false
		}
	}
	return true
}

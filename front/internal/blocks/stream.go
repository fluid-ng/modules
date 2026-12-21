// SPDX-License-Identifier: AGPL-3.0-or-later

package blocks

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

// Stream judges an answer that comes in events (the plugin API 1.0, § 5.2): a block as it arrives, and the deltas that go on with a text or a chat
// already sent. It holds what the whole answer is allowed: 256 KiB of data and 200 blocks, every id once, and a text of at most 4,000 characters
// whose Markdown is judged on the text so far, at each delta: a construction that is not taken, cut in two deltas, is caught at the delta that
// completes it, and that delta does not go through. After a refusal the stream is closed: nothing that follows is taken.
type Stream struct {
	p      parser
	bytes  int
	texts  map[string]*streamText
	closed bool
}

type streamText struct {
	kind string // text or chat
	text string
}

// NewStream makes the judge of one answer.
func NewStream() *Stream { return &Stream{texts: map[string]*streamText{}} }

// fail closes the stream on a refusal.
func (s *Stream) fail(err error) error {
	s.closed = true
	return err
}

// Data counts the bytes of an event against the answer's bound, whatever the event: a comment too. It refuses past 256 KiB, and a stream that was
// refused.
func (s *Stream) Data(n int) error {
	if s.closed {
		return refused("stream", "closed")
	}
	if s.bytes += n; s.bytes > MaxInput {
		return s.fail(refused("stream", "past %d bytes", MaxInput))
	}
	return nil
}

// Block reads the data of a block event: one block, as Parse reads one, among the 200 of the answer.
func (s *Stream) Block(raw []byte) (Block, error) {
	if err := s.Data(len(raw)); err != nil {
		return Block{}, err
	}
	if !utf8.Valid(raw) {
		return Block{}, s.fail(refused("block", "not UTF-8"))
	}
	b, err := s.p.block("block", json.RawMessage(bytes.TrimSpace(raw)), 1, nil)
	if err != nil {
		return Block{}, s.fail(err)
	}
	s.keep(&b)
	return b, nil
}

// keep notes the texts a block holds, by id, for the deltas to go on with.
func (s *Stream) keep(b *Block) {
	if b.ID != "" && (b.Type == Text || b.Type == Chat) {
		s.texts[b.ID] = &streamText{kind: b.Type, text: b.Text}
	}
	for i := range b.Items {
		s.keep(&b.Items[i])
	}
}

// Delta reads the data of a text.delta event, {"id","text"}: the text goes on with the block of that id, and what it gives is the whole text so far.
// A delta of a block that was not sent, or of another type than text or chat, is refused.
func (s *Stream) Delta(raw []byte) (id, whole string, err error) {
	if err := s.Data(len(raw)); err != nil {
		return "", "", err
	}
	if !utf8.Valid(raw) {
		return "", "", s.fail(refused("delta", "not UTF-8"))
	}
	o, err := object("delta", json.RawMessage(bytes.TrimSpace(raw)))
	if err != nil {
		return "", "", s.fail(err)
	}
	if err := names("delta", o, shape{required: []string{"id", "text"}}); err != nil {
		return "", "", s.fail(err)
	}
	if id, err = str("delta.id", o["id"]); err != nil {
		return "", "", s.fail(err)
	}
	more, err := str("delta.text", o["text"])
	if err != nil {
		return "", "", s.fail(err)
	}
	t, ok := s.texts[id]
	if !ok {
		return "", "", s.fail(refused("delta.id", "no text of that id was sent"))
	}
	if more == "" {
		return "", "", s.fail(refused("delta.text", "not empty"))
	}
	whole = t.text + more
	if _, err := markdownText("delta", whole); err != nil {
		return "", "", s.fail(err)
	}
	t.text = whole
	return id, whole, nil
}

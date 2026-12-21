// SPDX-License-Identifier: AGPL-3.0-or-later

package blocks

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustBlock(t *testing.T, s *Stream, raw string) Block {
	t.Helper()
	b, err := s.Block([]byte(raw))
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return b
}

// delta is the data of a text.delta event.
func delta(id, text string) []byte {
	b, _ := json.Marshal(map[string]string{"id": id, "text": text})
	return b
}

// A text goes on with its deltas: what a delta gives is the whole text so far.
func TestStreamGoesOn(t *testing.T) {
	s := NewStream()
	mustBlock(t, s, `{"type":"chat","role":"assistant","id":"a1","text":"Sure,"}`)
	mustBlock(t, s, `{"type":"list","items":[{"type":"text","id":"n_2","text":"un"}]}`)
	id, whole, err := s.Delta(delta("a1", " here **is**"))
	if err != nil || id != "a1" || whole != "Sure, here **is**" {
		t.Fatalf("%q %q %v", id, whole, err)
	}
	if _, whole, err = s.Delta(delta("a1", " it.")); err != nil || whole != "Sure, here **is** it." {
		t.Fatalf("%q %v", whole, err)
	}
	// A text inside a list goes on too.
	if _, whole, err = s.Delta(delta("n_2", " deux")); err != nil || whole != "un deux" {
		t.Errorf("nested: %q %v", whole, err)
	}
}

// What the validator refuses in a whole text it refuses in the text so far, at the delta that completes it, and that delta does not go through.
func TestStreamJudgesTheTextSoFar(t *testing.T) {
	for name, parts := range map[string][2]string{
		"raw HTML in two deltas":                {"a <", "b>x"},
		"an outside link":                       {"[x](https://e", "vil.example/)"},
		"an image":                              {"!", "[x](msg_AAAA)"},
		"a script link":                         {"[x](java", "script:alert(1))"},
		"a bell":                                {"a", "\x07"},
		"past the bound":                        {strings.Repeat("a", MaxMarkdown-5), "bbbbbbbbbb"},
		"an address made a link in a reference": {"[x][r]\n\n[r", "]: https://evil.example/"},
	} {
		s := NewStream()
		mustBlock(t, s, `{"type":"text","id":"t","text":"ok "}`)
		if _, _, err := s.Delta(delta("t", parts[0])); err != nil {
			t.Errorf("%s: the first delta is a text: %v", name, err)
			continue
		}
		if _, _, err := s.Delta(delta("t", parts[1])); err == nil {
			t.Errorf("%s: the delta that completes it goes through", name)
		}
		// The stream is closed: nothing that follows is taken.
		if _, _, err := s.Delta(delta("t", " more")); err == nil {
			t.Errorf("%s: a delta after the refusal", name)
		}
		if _, err := s.Block([]byte(`{"type":"badge","text":"a"}`)); err == nil {
			t.Errorf("%s: a block after the refusal", name)
		}
	}
}

func TestStreamRefusals(t *testing.T) {
	for name, c := range map[string]func(s *Stream) error{
		"a delta of a block not sent": func(s *Stream) error { _, _, err := s.Delta(delta("zz", "a")); return err },
		"a delta of a heading": func(s *Stream) error {
			_ = s.firstOK(`{"type":"heading","text":"a"}`)
			_, _, err := s.Delta(delta("h", "a"))
			return err
		},
		"an id twice": func(s *Stream) error {
			_, err := s.Block([]byte(`{"type":"text","id":"t","text":"b"}`))
			return err
		},
		"an id in a list twice": func(s *Stream) error {
			_, err := s.Block([]byte(`{"type":"list","items":[{"type":"text","id":"t","text":"b"}]}`))
			return err
		},
		"a bad id": func(s *Stream) error { _, err := s.Block([]byte(`{"type":"text","id":"a b","text":"b"}`)); return err },
		"a long id": func(s *Stream) error {
			_, err := s.Block([]byte(`{"type":"text","id":"` + strings.Repeat("a", 65) + `","text":"b"}`))
			return err
		},
		"an id on a badge": func(s *Stream) error { _, err := s.Block([]byte(`{"type":"badge","id":"x","text":"b"}`)); return err },
		"a name in a delta": func(s *Stream) error {
			_, _, err := s.Delta([]byte(`{"id":"t","text":"a","html":"x"}`))
			return err
		},
		"a delta without a text": func(s *Stream) error { _, _, err := s.Delta([]byte(`{"id":"t"}`)); return err },
		"an empty delta":         func(s *Stream) error { _, _, err := s.Delta([]byte(`{"id":"t","text":""}`)); return err },
		"a number as a text":     func(s *Stream) error { _, _, err := s.Delta([]byte(`{"id":"t","text":1}`)); return err },
		"not UTF-8":              func(s *Stream) error { _, _, err := s.Delta([]byte("{\"id\":\"t\",\"text\":\"a\xff\"}")); return err },
		"not an object":          func(s *Stream) error { _, _, err := s.Delta([]byte(`["t","a"]`)); return err },
		"a block that is not":    func(s *Stream) error { _, err := s.Block([]byte(`{"type":"html","text":"<b>"}`)); return err },
		"a block twice in a row": func(s *Stream) error { _, err := s.Block([]byte(`[{"type":"badge","text":"a"}]`)); return err },
	} {
		s := NewStream()
		mustBlock(t, s, `{"type":"text","id":"t","text":"a"}`)
		if err := c(s); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

func (s *Stream) firstOK(raw string) error { _, err := s.Block([]byte(raw)); return err }

// The whole answer has 200 blocks and 256 KiB of data, deltas and keep-alive comments included.
func TestStreamBounds(t *testing.T) {
	s := NewStream()
	for i := range MaxBlocks {
		if _, err := s.Block([]byte(`{"type":"badge","text":"a"}`)); err != nil {
			t.Fatalf("block %d: %v", i+1, err)
		}
	}
	if _, err := s.Block([]byte(`{"type":"badge","text":"a"}`)); err == nil {
		t.Errorf("201 blocks")
	}
	s = NewStream()
	mustBlock(t, s, `{"type":"text","id":"t","text":"a"}`)
	n := 0
	for ; n < MaxInput/1000+1; n++ {
		if err := s.Data(1000); err != nil {
			break
		}
	}
	if n != MaxInput/1000 {
		t.Errorf("the bound is %d bytes: refused at %d thousand", MaxInput, n)
	}
}

// An id comes once in an answer read whole as well.
func TestParseIDs(t *testing.T) {
	if _, err := Parse([]byte(`[{"type":"text","id":"a","text":"x"},{"type":"chat","role":"user","id":"b","text":"y"}]`)); err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]string{
		"twice":        `[{"type":"text","id":"a","text":"x"},{"type":"text","id":"a","text":"y"}]`,
		"in a list":    `[{"type":"text","id":"a","text":"x"},{"type":"list","items":[{"type":"text","id":"a","text":"y"}]}]`,
		"a number":     `[{"type":"text","id":1,"text":"x"}]`,
		"empty":        `[{"type":"text","id":"","text":"x"}]`,
		"a bad letter": `[{"type":"text","id":"é","text":"x"}]`,
		"on a heading": `[{"type":"heading","id":"a","text":"x"}]`,
	} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

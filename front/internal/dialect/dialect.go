// SPDX-License-Identifier: AGPL-3.0-or-later

// Package dialect reads and writes the JSON of the agent's wires and of its saved state under two sets of
// names: the present ones, and the former ones (French) that earlier versions wrote. A struct field says
// its former name with a tag next to its json one:
//
//	Gesture string `json:"gesture" former:"geste"`
//
// and the values of a string field that were renamed with `values:"present=former,…"`.
//
// Reading takes either name of a field (Both), only the former names (Former: a state written by a former
// version, where a present name is a mistake), or only the present ones (Present). A key given under both
// of its names is refused, never merged. Writing gives the present names, or the former ones when a peer that
// speaks them is answered (Marshal with former set).
//
// Only struct fields, and the slices, arrays, maps and pointers that lead to structs, are renamed; a field
// whose type reads or writes its own JSON, and anything held in an interface, is left as it is.
package dialect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"strings"
	"sync"
)

var (
	vocabMu sync.RWMutex
	vocabs  = map[string]map[string]string{} // name -> present -> former
)

// Vocabulary registers the values of a vocabulary that went from the former words to the present ones,
// as present -> former pairs; a field says it carries them with the tag vocab:"name". It is for the values
// that are many and shared by several fields, where `values` would repeat them. A name is registered once:
// a program that links two packages must not get the table of the last one.
func Vocabulary(name string, presentToFormer map[string]string) {
	vocabMu.Lock()
	defer vocabMu.Unlock()
	if _, ok := vocabs[name]; ok {
		panic("dialect: the vocabulary " + name + " is registered twice")
	}
	vocabs[name] = presentToFormer
}

// VocabularyOf gives a copy of the vocabulary registered under name, present -> former, nil if there is none.
func VocabularyOf(name string) map[string]string {
	vocabMu.RLock()
	defer vocabMu.RUnlock()
	if v, ok := vocabs[name]; ok {
		return maps.Clone(v)
	}
	return nil
}

// PresentWord gives the present word of a former one in a vocabulary; any other word is given back as it is.
func PresentWord(name, word string) string {
	vocabMu.RLock()
	defer vocabMu.RUnlock()
	for p, f := range vocabs[name] {
		if f == word {
			return p
		}
	}
	return word
}

// FormerWord gives the former word of a present one in a vocabulary; any other word is given back as it is.
func FormerWord(name, word string) string {
	vocabMu.RLock()
	defer vocabMu.RUnlock()
	if f, ok := vocabs[name][word]; ok {
		return f
	}
	return word
}

// Mode says which names a reading takes.
type Mode int

const (
	// Both takes the present name or the former one of each field.
	Both Mode = iota
	// Former takes only the former names, and refuses a present name that differs from it.
	Former
	// Present takes only the present names: a former name is an unknown field.
	Present
)

// Unmarshal reads data into v, a pointer to a struct, under the names mode takes. With strict, a field that
// v does not have is an error, as with json.Decoder.DisallowUnknownFields.
func Unmarshal(data []byte, v any, mode Mode, strict bool) error {
	t := reflect.TypeOf(v)
	if t == nil || t.Kind() != reflect.Pointer {
		return errors.New("dialect: Unmarshal wants a pointer")
	}
	out, err := convert(json.RawMessage(data), t.Elem(), mode, false)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("dialect: data after the JSON value")
	}
	return nil
}

// Marshal writes v under the present names, or under the former ones when former is true.
func Marshal(v any, former bool) ([]byte, error) {
	b, err := marshal(v)
	if err != nil || !former {
		return b, err
	}
	t := reflect.TypeOf(v)
	if t == nil {
		return b, nil
	}
	return convert(b, t, Present, true)
}

// Speaks says whether data, a JSON value of v's type, uses a former name that is not the present one: the
// language an answer must be given in.
func Speaks(data []byte, v any) bool {
	t := reflect.TypeOf(v)
	if t == nil {
		return false
	}
	found := false
	_, _ = walk(json.RawMessage(data), t, func(f *field, key string) {
		if key == f.former && f.former != f.present {
			found = true
		}
	})
	return found
}

// marshal is json.Marshal that does not escape <, > and &, as the writers of these wires never did.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

type field struct {
	present, former string
	index           []int
	typ             reflect.Type
	toFormer        map[string]string // values: present -> former
	toPresent       map[string]string // values: former -> present
	vocab           string            // a vocabulary registered by Vocabulary
}

var (
	cacheMu sync.Mutex
	cache   = map[reflect.Type][]field{}
	readers = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()
	writers = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
)

// fieldsOf lists the fields a struct type reads and writes, those of an embedded struct without a json name
// among them.
func fieldsOf(t reflect.Type) []field {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	if fs, ok := cache[t]; ok {
		return fs
	}
	var fs []field
	var collect func(t reflect.Type, prefix []int)
	collect = func(t reflect.Type, prefix []int) {
		for i := 0; i < t.NumField(); i++ {
			sf := t.Field(i)
			tag := sf.Tag.Get("json")
			if tag == "-" || (!sf.IsExported() && !sf.Anonymous) {
				continue
			}
			name, _, _ := strings.Cut(tag, ",")
			if sf.Anonymous && name == "" && deref(sf.Type).Kind() == reflect.Struct {
				collect(deref(sf.Type), append(append([]int{}, prefix...), i))
				continue
			}
			if name == "" {
				name = sf.Name
			}
			f := field{present: name, former: name, index: append(append([]int{}, prefix...), i), typ: sf.Type}
			if fm := sf.Tag.Get("former"); fm != "" {
				f.former = fm
			}
			f.vocab = sf.Tag.Get("vocab")
			if vs := sf.Tag.Get("values"); vs != "" {
				f.toFormer, f.toPresent = map[string]string{}, map[string]string{}
				for _, pair := range strings.Split(vs, ",") {
					p, o, _ := strings.Cut(pair, "=")
					f.toFormer[p], f.toPresent[o] = o, p
				}
			}
			fs = append(fs, f)
		}
	}
	collect(t, nil)
	cache[t] = fs
	return fs
}

func deref(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

// leaf says whether a type reads or writes its own JSON: its fields are not ours to rename.
func leaf(t reflect.Type) bool {
	return t.Implements(readers) || reflect.PointerTo(t).Implements(readers) || t.Implements(writers) || reflect.PointerTo(t).Implements(writers)
}

// walk goes through a JSON value of type t, and calls seen for each key of an object with the field it names.
// It gives the value back unchanged.
func walk(raw json.RawMessage, t reflect.Type, seen func(f *field, key string)) (json.RawMessage, error) {
	return rewrite(raw, t, func(f *field, key string, v json.RawMessage) (string, json.RawMessage, error) {
		seen(f, key)
		return key, v, nil
	})
}

type rename func(f *field, key string, v json.RawMessage) (string, json.RawMessage, error)

// rewrite goes through a JSON value of type t and lets rename give each key of an object its name and its
// value, going down first into the value.
func rewrite(raw json.RawMessage, t reflect.Type, rn rename) (json.RawMessage, error) {
	t = deref(t)
	if string(bytes.TrimSpace(raw)) == "null" || leaf(t) {
		return raw, nil
	}
	switch t.Kind() {
	case reflect.Struct:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, err
		}
		fs := fieldsOf(t)
		out := make(map[string]json.RawMessage, len(obj))
		var keys []string
		for k := range obj {
			keys = append(keys, k)
		}
		for _, k := range keys {
			v := obj[k]
			var f *field
			for i := range fs {
				if fs[i].present == k || fs[i].former == k {
					f = &fs[i]
					break
				}
			}
			name := k
			if f != nil {
				var err error
				if v, err = rewrite(v, f.typ, rn); err != nil {
					return nil, err
				}
				if name, v, err = rn(f, k, v); err != nil {
					return nil, err
				}
			}
			if _, dup := out[name]; dup {
				return nil, fmt.Errorf("dialect: %q given under both of its names", name)
			}
			out[name] = v
		}
		return marshal(out)
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return raw, nil
		}
		var els []json.RawMessage
		if err := json.Unmarshal(raw, &els); err != nil {
			return nil, err
		}
		for i := range els {
			var err error
			if els[i], err = rewrite(els[i], t.Elem(), rn); err != nil {
				return nil, err
			}
		}
		return marshal(els)
	case reflect.Map:
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return raw, nil // keys that are not strings: not ours
		}
		for k := range m {
			var err error
			if m[k], err = rewrite(m[k], t.Elem(), rn); err != nil {
				return nil, err
			}
		}
		return marshal(m)
	}
	return raw, nil
}

// convert gives the JSON in the present names (toFormer false) or in the former ones (toFormer true).
func convert(raw json.RawMessage, t reflect.Type, mode Mode, toFormer bool) (json.RawMessage, error) {
	return rewrite(raw, t, func(f *field, key string, v json.RawMessage) (string, json.RawMessage, error) {
		if toFormer {
			return f.former, mapValue(v, f.formerValues(true)), nil
		}
		switch {
		case mode == Present:
			return key, v, nil // a former name stays: it is unknown to the struct
		case mode == Former && key == f.present && f.present != f.former:
			return "", nil, fmt.Errorf("dialect: %q is a present name where only former ones are read (%q)", key, f.former)
		}
		if key == f.former {
			return f.present, mapValue(v, f.formerValues(false)), nil
		}
		return f.present, v, nil
	})
}

// formerValues is the table of the values of a field: present -> former (toFormer) or former -> present.
func (f *field) formerValues(toFormer bool) map[string]string {
	if f.vocab == "" {
		if toFormer {
			return f.toFormer
		}
		return f.toPresent
	}
	vocabMu.RLock()
	defer vocabMu.RUnlock()
	out := make(map[string]string, len(vocabs[f.vocab])+len(f.toFormer))
	for p, o := range vocabs[f.vocab] {
		if toFormer {
			out[p] = o
		} else {
			out[o] = p
		}
	}
	src := f.toPresent
	if toFormer {
		src = f.toFormer
	}
	for k, v := range src {
		out[k] = v
	}
	return out
}

// mapValue renames a string value; anything else, or a string it does not know, is left as it is.
func mapValue(v json.RawMessage, m map[string]string) json.RawMessage {
	if len(m) == 0 {
		return v
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return v
	}
	if n, ok := m[s]; ok {
		b, _ := json.Marshal(n)
		return b
	}
	return v
}

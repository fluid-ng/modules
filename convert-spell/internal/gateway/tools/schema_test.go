// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/gateway/fakecore"
	"github.com/fluid-ng/modules/front/internal/gateway/opaque"
	"github.com/fluid-ng/modules/front/internal/gateway/perimeter"
)

// schema is the part of JSON Schema the output schemas use. It is read with unknown fields
// refused: a $ref, a format, an enum or an additionalProperties fails the test.
type schema struct {
	Type        string             `json:"type"`
	Description string             `json:"description"`
	Properties  map[string]*schema `json:"properties"`
	Required    []string           `json:"required"`
	Items       *schema            `json:"items"`
	AnyOf       []*schema          `json:"anyOf"`
}

func outputOf(t *testing.T, name string) *schema {
	t.Helper()
	tool, ok := LookupModule(name)
	if !ok {
		t.Fatalf("no %s", name)
	}
	d := json.NewDecoder(bytes.NewReader(tool.OutputSchema))
	d.DisallowUnknownFields()
	var s schema
	if err := d.Decode(&s); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if s.Type != "object" || len(s.AnyOf) != 2 || s.Properties != nil || s.Required != nil {
		t.Fatalf("%s: the root is not an object of a success or a problem", name)
	}
	return &s
}

// jsonField is a struct field as encoding/json gives it, embedded structs flattened.
type jsonField struct {
	name      string
	omitempty bool
	typ       reflect.Type
}

func fieldsOf(typ reflect.Type) []jsonField {
	var out []jsonField
	for i := range typ.NumField() {
		f := typ.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		if f.Anonymous && tag == "" {
			out = append(out, fieldsOf(f.Type)...)
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		out = append(out, jsonField{name: name, omitempty: slices.Contains(strings.Split(opts, ","), "omitempty"), typ: f.Type})
	}
	return out
}

// matches checks a schema against a Go type: the names of properties are the JSON names, required
// is the set of the fields without omitempty, and each type is the field's.
func matches(t *testing.T, path string, s *schema, typ reflect.Type) {
	t.Helper()
	if s == nil {
		t.Errorf("%s: no schema", path)
		return
	}
	switch typ.Kind() {
	case reflect.String:
		if s.Type != "string" {
			t.Errorf("%s: %q, a string", path, s.Type)
		}
	case reflect.Bool:
		if s.Type != "boolean" {
			t.Errorf("%s: %q, a boolean", path, s.Type)
		}
	case reflect.Int:
		if s.Type != "integer" {
			t.Errorf("%s: %q, an integer", path, s.Type)
		}
	case reflect.Slice:
		if s.Type != "array" {
			t.Errorf("%s: %q, an array", path, s.Type)
		}
		matches(t, path+"[]", s.Items, typ.Elem())
	case reflect.Struct:
		if s.Type != "object" {
			t.Errorf("%s: %q, an object", path, s.Type)
		}
		var names, required []string
		for _, f := range fieldsOf(typ) {
			names = append(names, f.name)
			if !f.omitempty {
				required = append(required, f.name)
			}
			matches(t, path+"."+f.name, s.Properties[f.name], f.typ)
		}
		var props []string
		for k := range s.Properties {
			props = append(props, k)
		}
		sort.Strings(names)
		sort.Strings(props)
		if !slices.Equal(props, names) {
			t.Errorf("%s: properties %v, fields %v", path, props, names)
		}
		got := slices.Clone(s.Required)
		sort.Strings(got)
		sort.Strings(required)
		if !slices.Equal(got, required) {
			t.Errorf("%s: required %v, fields without omitempty %v", path, got, required)
		}
	default:
		t.Errorf("%s: a %s in a shape", path, typ)
	}
}

// The schemas cannot drift from the shapes without this test failing.
func TestOutputSchemas(t *testing.T) {
	folders, search, read := outputOf(t, NameFolders), outputOf(t, NameSearch), outputOf(t, NameRead)
	for name, s := range map[string]*schema{NameFolders: folders, NameSearch: search, NameRead: read} {
		matches(t, name+" problem", s.AnyOf[1], reflect.TypeFor[Problem]())
	}
	f := folders.AnyOf[0]
	if f.Type != "object" || len(f.Properties) != 1 || !slices.Equal(f.Required, []string{"items"}) {
		t.Errorf("mail_folders: %+v", f)
	}
	matches(t, "mail_folders.items", f.Properties["items"], reflect.TypeFor[[]folderItem]())
	s := search.AnyOf[0]
	if s.Type != "object" || len(s.Properties) != 2 || !slices.Equal(s.Required, []string{"items"}) ||
		s.Properties["next"] == nil || s.Properties["next"].Type != "string" {
		t.Errorf("mail_search: %+v", s)
	}
	matches(t, "mail_search.items", s.Properties["items"], reflect.TypeFor[[]headerItem]())
	matches(t, "mail_read", read.AnyOf[0], reflect.TypeFor[messageItem]())

	// The modules' tools.
	thread, contacts, contact, directory := outputOf(t, NameThread), outputOf(t, NameContactsSearch),
		outputOf(t, NameContactsRead), outputOf(t, NameDirectorySearch)
	for name, s := range map[string]*schema{NameThread: thread, NameContactsSearch: contacts, NameContactsRead: contact,
		NameDirectorySearch: directory} {
		matches(t, name+" problem", s.AnyOf[1], reflect.TypeFor[Problem]())
	}
	matches(t, "mail_thread", thread.AnyOf[0], reflect.TypeFor[threadItem]())
	matches(t, "contacts_read", contact.AnyOf[0], reflect.TypeFor[contactItem]())
	for name, s := range map[string]*schema{NameContactsSearch: contacts, NameDirectorySearch: directory} {
		l := s.AnyOf[0]
		if l.Type != "object" || len(l.Properties) != 2 || !slices.Equal(l.Required, []string{"items"}) ||
			l.Properties["next"] == nil || l.Properties["next"].Type != "string" {
			t.Errorf("%s: %+v", name, l)
		}
	}
	matches(t, "contacts_search.items", contacts.AnyOf[0].Properties["items"], reflect.TypeFor[[]contactItem]())
	matches(t, "directory_search.items", directory.AnyOf[0].Properties["items"], reflect.TypeFor[[]entryItem]())
	for _, tool := range slices.Concat(catalogue, moduleCatalogue) {
		for _, word := range []string{`"$ref"`, `"format"`, `"enum"`, `"additionalProperties"`, `"const"`} {
			if bytes.Contains(tool.OutputSchema, []byte(word)) {
				t.Errorf("%s: %s", tool.Name, word)
			}
		}
	}
}

// conforms checks a value against a schema, as a validator would for these keywords: a null
// never stands where the schema says array or object.
func conforms(v any, s *schema, path string) error {
	if len(s.AnyOf) > 0 {
		var errs []string
		for _, b := range s.AnyOf {
			err := conforms(v, b, path)
			if err == nil {
				return nil
			}
			errs = append(errs, err.Error())
		}
		return fmt.Errorf("%s: no branch: %s", path, strings.Join(errs, "; "))
	}
	switch s.Type {
	case "object":
		o, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: %v is not an object", path, v)
		}
		for _, r := range s.Required {
			if _, ok := o[r]; !ok {
				return fmt.Errorf("%s: no %s", path, r)
			}
		}
		for k, x := range o {
			if p := s.Properties[k]; p != nil {
				if err := conforms(x, p, path+"."+k); err != nil {
					return err
				}
			}
		}
	case "array":
		a, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: %v is not an array", path, v)
		}
		for i, x := range a {
			if err := conforms(x, s.Items, fmt.Sprint(path, "[", i, "]")); err != nil {
				return err
			}
		}
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("%s: %v is not a string", path, v)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s: %v is not a boolean", path, v)
		}
	case "integer":
		if n, ok := v.(float64); !ok || n != float64(int64(n)) {
			return fmt.Errorf("%s: %v is not an integer", path, v)
		}
	default:
		return fmt.Errorf("%s: type %q", path, s.Type)
	}
	return nil
}

func conformsTo(t *testing.T, what string, value any, s *schema) {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if err := conforms(v, s, what); err != nil {
		t.Errorf("%v\n%s", err, b)
	}
}

// What the tools return conforms to their schemas, built by the code that returns it: a header
// from the least core header, every folder, hit and message of the synthetic mailbox, and the
// problems. A headerItem at zero would give "to":null: it is no model.
func TestOutputsConform(t *testing.T) {
	folders, search, read := outputOf(t, NameFolders), outputOf(t, NameSearch), outputOf(t, NameRead)
	f := newFixture(t, perimeter.Perimeter{})
	view, p := f.env.view(context.Background())
	if p != nil {
		t.Fatal(p.Code)
	}
	// The least header the tools take: an identifier and a folder, which they check first.
	least := core.Header{ID: "1", Folder: fakecore.InboxID}
	conformsTo(t, "the least header", f.env.header(least, view), search.AnyOf[0].Properties["items"].Items)
	least.Sort.Unavailable = true
	conformsTo(t, "the least header, unavailable", f.env.header(least, view), search.AnyOf[0].Properties["items"].Items)

	out, p := Call(context.Background(), f.env, NameFolders, json.RawMessage(`{}`))
	if p != nil {
		t.Fatal(p.Code)
	}
	conformsTo(t, "mail_folders", out.Value, folders)
	for _, args := range []string{`{"limit":50}`, `{"limit":2}`, `{"text":"nothing matches this"}`} {
		out, p := Call(context.Background(), f.env, NameSearch, json.RawMessage(args))
		if p != nil {
			t.Fatal(p.Code)
		}
		conformsTo(t, "mail_search "+args, out.Value, search)
	}
	for _, id := range f.inside() {
		out, p := Call(context.Background(), f.env, NameRead, json.RawMessage(`{"id":"`+f.seal(opaque.Message, id)+`"}`))
		if p != nil {
			t.Fatalf("%s: %s", id, p.Code)
		}
		conformsTo(t, "mail_read "+id, out.Value, read)
	}
	for name, args := range map[string]string{NameSearch: `{"limit":0}`, NameRead: `{"id":"msg_nothing"}`, NameFolders: `{"x":1}`} {
		_, p := Call(context.Background(), f.env, name, json.RawMessage(args))
		if p == nil {
			t.Fatalf("%s %s: no problem", name, args)
		}
		conformsTo(t, name+" problem", p, map[string]*schema{NameFolders: folders, NameSearch: search, NameRead: read}[name])
		conformsTo(t, name+" problem", p, map[string]*schema{NameFolders: folders, NameSearch: search, NameRead: read}[name].AnyOf[1])
	}
}

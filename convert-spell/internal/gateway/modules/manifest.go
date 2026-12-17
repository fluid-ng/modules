// SPDX-License-Identifier: AGPL-3.0-or-later

// Package modules is what the gateway knows of a module before it serves one: its manifest, the
// signature that vouches for it, and the binary the manifest names. A module is served only
// while all three hold; they are checked at activation, at start, and every hour.
package modules

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxManifest is the most of module.json that is read.
const MaxManifest = 64 << 10

// APIVersion is the version of the modules' API this gateway serves, major.minor. A manifest's
// core range must hold it.
const APIVersion = "1.0"

// ErrManifest is any manifest that does not decode, or names what this gateway does not know.
var ErrManifest = errors.New("modules: the manifest is refused")

// Scope is what a module may be granted.
type Scope string

// The scopes a manifest may ask for. calendar.read and calendar.freebusy are consented, then
// answer capability_missing; llm.use is served with the models' door.
const (
	ScopeMailSearch       Scope = "mail.search"
	ScopeMailRead         Scope = "mail.read"
	ScopeContactsRead     Scope = "contacts.read"
	ScopeDirectorySearch  Scope = "directory.search"
	ScopeUserConfirm      Scope = "user.confirm"
	ScopeLLMUse           Scope = "llm.use"
	ScopeCalendarRead     Scope = "calendar.read"
	ScopeCalendarFreeBusy Scope = "calendar.freebusy"
)

var knownScopes = []Scope{ScopeMailSearch, ScopeMailRead, ScopeContactsRead, ScopeDirectorySearch,
	ScopeUserConfirm, ScopeLLMUse, ScopeCalendarRead, ScopeCalendarFreeBusy}

// ParseScopes reads scopes as the administrator names them: each one known, each once.
func ParseScopes(names []string) ([]Scope, error) {
	out := make([]Scope, 0, len(names))
	for _, n := range names {
		s := Scope(n)
		switch {
		case !slices.Contains(knownScopes, s):
			return nil, fmt.Errorf("%w: %q is not a scope", ErrStateValue, printable(n))
		case slices.Contains(out, s):
			return nil, fmt.Errorf("%w: %s is named twice", ErrStateValue, n)
		}
		out = append(out, s)
	}
	return out, nil
}

// The insertion points of the webmail a module may declare. embed and link.preview wait for the
// frame on a separate origin.
var knownSlots = []string{"message.panel", "message.action", "palette.command", "list.badge",
	"compose.action", "settings.section", "chat", "assistant.panel"}

var (
	knownKinds  = []string{"service", "ui"}
	knownModels = []string{"local", "external"}
)

// Manifest is module.json, as the module's publisher signed it.
type Manifest struct {
	ID        string
	Name      string
	Version   string
	Publisher string
	Core      Range
	Kind      []string
	User      string
	Socket    string
	Binary    string
	BinarySHA [32]byte
	Required  []Scope
	Optional  []Scope
	Models    []string
	UI        []Slot
	Data      Data
}

// Slot is one insertion point the module fills.
type Slot struct {
	Slot  string `json:"slot"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

// Data is what the module says it keeps of the mail: shown to the user, not checked.
type Data struct {
	StoresContent bool   `json:"stores_content"`
	Retention     string `json:"retention"`
}

// Scopes are the required scopes, then the optional ones.
func (m Manifest) Scopes() []Scope { return slices.Concat(m.Required, m.Optional) }

// The names of module.json: those that must be there, and those that may be left out. Left out,
// events, ui and routes are empty and origin is null.
var (
	manifestRequired = []string{"id", "name", "version", "publisher", "core", "kind", "user", "socket",
		"binary", "binary_sha256", "scopes", "models", "data"}
	manifestOptional = []string{"events", "ui", "origin", "routes"}
)

var (
	idPattern      = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	userPattern    = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
	versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})` +
		`(-[0-9A-Za-z]+(\.[0-9A-Za-z]+)*)?$`)
)

// The bounds of the manifest's values.
const (
	maxID     = 64
	maxUser   = 32
	maxText   = 100 // a name, a publisher, a slot's title
	maxPath   = 255 // a socket, a binary, a slot's path
	maxSlots  = 16
	maxRetain = 40
)

// Decode reads module.json strictly: one JSON object of MaxManifest bytes at most, whose names are
// those of the manifest, exactly and once each at every level, with nothing after it. A name, a
// scope, a kind, a model or a slot this gateway does not know is refused, never ignored.
func Decode(b []byte) (Manifest, error) {
	if len(b) > MaxManifest {
		return Manifest{}, refused("larger than %d bytes", MaxManifest)
	}
	if !utf8.Valid(b) {
		return Manifest{}, refused("not UTF-8")
	}
	top, err := object(b, manifestRequired, manifestOptional)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	var sum string
	for _, f := range []struct {
		name string
		into *string
	}{{"id", &m.ID}, {"name", &m.Name}, {"version", &m.Version}, {"publisher", &m.Publisher},
		{"user", &m.User}, {"socket", &m.Socket}, {"binary", &m.Binary}, {"binary_sha256", &sum}} {
		if err := value(top[f.name], f.into); err != nil {
			return Manifest{}, refused("%s: %v", f.name, err)
		}
	}
	var core string
	if err := value(top["core"], &core); err != nil {
		return Manifest{}, refused("core: %v", err)
	}
	if m.Core, err = ParseRange(core); err != nil {
		return Manifest{}, err
	}
	if err := value(top["kind"], &m.Kind); err != nil {
		return Manifest{}, refused("kind: %v", err)
	}
	if err := value(top["models"], &m.Models); err != nil {
		return Manifest{}, refused("models: %v", err)
	}
	scopes, err := object(top["scopes"], []string{"required", "optional"}, nil)
	if err != nil {
		return Manifest{}, refused("scopes: %v", err)
	}
	if err := value(scopes["required"], &m.Required); err != nil {
		return Manifest{}, refused("scopes.required: %v", err)
	}
	if err := value(scopes["optional"], &m.Optional); err != nil {
		return Manifest{}, refused("scopes.optional: %v", err)
	}
	data, err := object(top["data"], []string{"stores_content", "retention"}, nil)
	if err != nil {
		return Manifest{}, refused("data: %v", err)
	}
	if err := value(data["stores_content"], &m.Data.StoresContent); err != nil {
		return Manifest{}, refused("data.stores_content: %v", err)
	}
	if err := value(data["retention"], &m.Data.Retention); err != nil {
		return Manifest{}, refused("data.retention: %v", err)
	}
	if raw, ok := top["ui"]; ok {
		var slots []json.RawMessage
		if err := value(raw, &slots); err != nil {
			return Manifest{}, refused("ui: %v", err)
		}
		for i, s := range slots {
			o, err := object(s, []string{"slot", "title", "path"}, nil)
			if err != nil {
				return Manifest{}, refused("ui[%d]: %v", i, err)
			}
			var slot Slot
			for _, f := range []struct {
				name string
				into *string
			}{{"slot", &slot.Slot}, {"title", &slot.Title}, {"path", &slot.Path}} {
				if err := value(o[f.name], f.into); err != nil {
					return Manifest{}, refused("ui[%d].%s: %v", i, f.name, err)
				}
			}
			m.UI = append(m.UI, slot)
		}
	}
	// Events, a frame's origin and public routes come with later lots: a manifest that asks for
	// them is refused rather than served without them.
	if raw, ok := top["events"]; ok && !emptyArray(raw) {
		return Manifest{}, refused("events are not served")
	}
	if raw, ok := top["routes"]; ok && !emptyArray(raw) {
		return Manifest{}, refused("routes are not served")
	}
	if raw, ok := top["origin"]; ok && string(bytes.TrimSpace(raw)) != "null" {
		return Manifest{}, refused("a frame's origin is not served")
	}
	if err := m.check(sum); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// check judges the decoded values.
func (m *Manifest) check(sum string) error {
	switch {
	case len(m.ID) > maxID || !idPattern.MatchString(m.ID):
		return refused("id: lowercase letters, digits and inner dashes, %d at most", maxID)
	case !text(m.Name, maxText):
		return refused("name: printable text, %d characters at most", maxText)
	case !versionPattern.MatchString(m.Version):
		return refused("version: major.minor.patch")
	case !text(m.Publisher, maxText):
		return refused("publisher: printable text, %d characters at most", maxText)
	case len(m.User) > maxUser || !userPattern.MatchString(m.User):
		return refused("user: a system user's name")
	case !absolute(m.Socket) || !strings.HasPrefix(m.Socket, "/run/"):
		return refused("socket: a clean absolute path under /run")
	case !absolute(m.Binary):
		return refused("binary: a clean absolute path")
	case len(sum) != 64 || strings.ToLower(sum) != sum:
		return refused("binary_sha256: 64 lowercase hexadecimal digits")
	case !text(m.Data.Retention, maxRetain):
		return refused("data.retention: printable text, %d characters at most", maxRetain)
	case len(m.UI) > maxSlots:
		return refused("ui: %d slots at most", maxSlots)
	}
	if _, err := hex.Decode(m.BinarySHA[:], []byte(sum)); err != nil {
		return refused("binary_sha256: 64 lowercase hexadecimal digits")
	}
	if err := setOf("kind", m.Kind, knownKinds, true); err != nil {
		return err
	}
	if err := setOf("models", m.Models, knownModels, false); err != nil {
		return err
	}
	all := m.Scopes()
	if len(all) == 0 {
		return refused("scopes: none asked")
	}
	if err := setOf("scopes", all, knownScopes, true); err != nil {
		return err
	}
	if uses := slices.Contains(all, ScopeLLMUse); uses != (len(m.Models) > 0) {
		return refused("models: named when llm.use is asked, and only then")
	}
	if ui := slices.Contains(m.Kind, "ui"); ui != (len(m.UI) > 0) {
		return refused("ui: slots declared when the kind is ui, and only then")
	}
	seen := map[string]bool{}
	for i, s := range m.UI {
		switch {
		case !slices.Contains(knownSlots, s.Slot):
			return refused("ui[%d].slot: unknown", i)
		case !text(s.Title, maxText):
			return refused("ui[%d].title: printable text, %d characters at most", i, maxText)
		case !absolute(s.Path) || strings.ContainsAny(s.Path, "?#%"):
			return refused("ui[%d].path: a clean absolute path, without query or escape", i)
		case seen[s.Slot+" "+s.Path]:
			return refused("ui[%d]: declared twice", i)
		}
		seen[s.Slot+" "+s.Path] = true
	}
	return nil
}

// setOf checks that every value is known and named once; some, when at least one is required.
func setOf[T ~string](name string, values, known []T, some bool) error {
	if some && len(values) == 0 {
		return refused("%s: none named", name)
	}
	for i, v := range values {
		if !slices.Contains(known, v) {
			return refused("%s: %q is unknown", name, printable(string(v)))
		}
		if slices.Contains(values[:i], v) {
			return refused("%s: %q is named twice", name, printable(string(v)))
		}
	}
	return nil
}

// Range is the versions of the API a module works with: from Min, included, to Max, excluded.
type Range struct{ Min, Max [2]int }

// ParseRange reads a core range as the manifest writes it: ">=MAJOR[.MINOR] <MAJOR[.MINOR]",
// with the lower bound below the upper.
func ParseRange(s string) (Range, error) {
	lo, hi, ok := strings.Cut(s, " ")
	if !ok || !strings.HasPrefix(lo, ">=") || !strings.HasPrefix(hi, "<") || strings.HasPrefix(hi, "<=") {
		return Range{}, refused("core: \">=MAJOR.MINOR <MAJOR.MINOR\"")
	}
	var r Range
	var err1, err2 error
	r.Min, err1 = apiVersion(lo[2:])
	r.Max, err2 = apiVersion(hi[1:])
	if err1 != nil || err2 != nil || !less(r.Min, r.Max) {
		return Range{}, refused("core: \">=MAJOR.MINOR <MAJOR.MINOR\", the lower bound first")
	}
	return r, nil
}

// Holds says whether the range holds a version, major.minor.
func (r Range) Holds(version string) bool {
	v, err := apiVersion(version)
	return err == nil && !less(v, r.Min) && less(v, r.Max)
}

func apiVersion(s string) ([2]int, error) {
	major, minor, dotted := strings.Cut(s, ".")
	var v [2]int
	for i, part := range []string{major, minor} {
		if i == 1 && !dotted {
			break
		}
		if part == "" || len(part) > 4 || part[0] == '0' && part != "0" || strings.Trim(part, "0123456789") != "" {
			return v, errors.New("not a version")
		}
		v[i], _ = strconv.Atoi(part)
	}
	return v, nil
}

func less(a, b [2]int) bool { return a[0] < b[0] || a[0] == b[0] && a[1] < b[1] }

// object reads one JSON object whose names are among required and optional, each at most once,
// every required one present, in exact case, with nothing after it. It gives each name's value.
func object(b []byte, required, optional []string) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, refused("not one JSON object")
	}
	out := map[string]json.RawMessage{}
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return nil, refused("not one JSON object")
		}
		k, ok := tok.(string)
		if !ok {
			return nil, refused("not one JSON object")
		}
		if !slices.Contains(required, k) && !slices.Contains(optional, k) {
			return nil, refused("%q is not a name of the manifest", printable(k))
		}
		if _, twice := out[k]; twice {
			return nil, refused("%q is named twice", printable(k))
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, refused("not one JSON object")
		}
		out[k] = v
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return nil, refused("not one JSON object")
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, refused("something after the object")
	}
	for _, k := range required {
		if _, ok := out[k]; !ok {
			return nil, refused("%q is missing", k)
		}
	}
	return out, nil
}

// value decodes one value of a known type: a string, a boolean or an array, never null.
func value(raw json.RawMessage, into any) error {
	if string(bytes.TrimSpace(raw)) == "null" {
		return errors.New("null")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return errors.New("not of its type")
	}
	return nil
}

func emptyArray(raw json.RawMessage) bool {
	var a []json.RawMessage
	return json.Unmarshal(raw, &a) == nil && a != nil && len(a) == 0
}

// text is a non-empty value of at most n characters, none of them a control or a format one.
func text(s string, n int) bool {
	if s == "" || utf8.RuneCountInString(s) > n || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

// absolute is a clean absolute path of printable ASCII, maxPath bytes at most.
func absolute(p string) bool {
	if p == "" || len(p) > maxPath || p[0] != '/' || path.Clean(p) != p || p == "/" {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] <= ' ' || p[i] >= 0x7f {
			return false
		}
	}
	return true
}

// printable keeps a refusal's text short and readable: a value from the manifest is cut and its
// controls dropped.
func printable(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 40 {
			b.WriteString("…")
			break
		}
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func refused(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrManifest, fmt.Sprintf(format, args...))
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package wire

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// seen is a mailboxd that answers every SOAP request, and keeps each one: its path and its body.
type seen struct {
	mu    sync.Mutex
	paths []string
	jsns  []string
}

func serve(t *testing.T) (*seen, *Client) {
	t.Helper()
	s := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var env struct {
			Body map[string]map[string]any
		}
		_ = json.Unmarshal(raw, &env)
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/service/soap/"), "Request")
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		ns, _ := env.Body[name+"Request"]["_jsns"].(string)
		s.jsns = append(s.jsns, ns)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"Body":{"`+name+`Response":{}}}`)
	}))
	t.Cleanup(srv.Close)
	return s, New(zimbra.NewClient(srv.URL))
}

// A client of the lists over no client of mailboxd is none, for soapcore to refuse.
func TestNewOverNothing(t *testing.T) {
	if New(nil) != nil {
		t.Error("a client of the lists over nothing")
	}
}

func (s *seen) sent() ([]string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.paths), slices.Clone(s.jsns)
}

// The lists are these requests, and no other: six of reading, two of retiring. A write added to
// either fails here. Each variable of the package is on its own list, and not on the other.
func TestTheListsAreClosed(t *testing.T) {
	names := func(rs []Request) []string {
		var out []string
		for _, r := range rs {
			out = append(out, r.String())
		}
		return out
	}
	if got, want := names(reading[:]), []string{"{urn:zimbraAccount}GetInfoRequest", "{urn:zimbraAccount}EndSessionRequest",
		"{urn:zimbraMail}GetFolderRequest", "{urn:zimbraMail}GetTagRequest", "{urn:zimbraMail}SearchRequest",
		"{urn:zimbraMail}GetMsgRequest"}; !slices.Equal(got, want) {
		t.Errorf("reading %v", got)
	}
	if got, want := names(retiring[:]), []string{"{urn:zimbraAccount}GetAppSpecificPasswordsRequest",
		"{urn:zimbraAccount}RevokeAppSpecificPasswordRequest"}; !slices.Equal(got, want) {
		t.Errorf("retiring %v", got)
	}
	for _, r := range []Request{GetInfo, EndSession, GetFolder, GetTag, Search, GetMsg} {
		if !slices.Contains(reading[:], r) || slices.Contains(retiring[:], r) {
			t.Errorf("%s", r)
		}
	}
	for _, r := range []Request{GetAppPasswords, RevokeAppPassword} {
		if !slices.Contains(retiring[:], r) || slices.Contains(reading[:], r) {
			t.Errorf("%s", r)
		}
	}
}

// The client of the lists has nothing else of zimbra.Client: three methods, and the client of
// mailboxd kept in an unexported field. A method that would call it otherwise fails here.
func TestTheClientHasNothingElse(t *testing.T) {
	var methods []string
	for m := range reflect.TypeFor[*Client]().Methods() {
		methods = append(methods, m.Name)
	}
	if !slices.Equal(methods, []string{"Download", "RawSourceHead", "Read", "SendRetiring"}) {
		t.Errorf("methods %v", methods)
	}
	c := reflect.TypeFor[Client]()
	if c.NumField() != 1 || c.Field(0).IsExported() || c.Field(0).Type != reflect.TypeFor[*zimbra.Client]() {
		t.Errorf("fields of Client: %v", c)
	}
}

// excluded are requests off the lists: writes and settings, the requests on application passwords
// outside retiring, a batch, AuthRequest, and the lists' requests in another namespace or under
// another spelling.
var excluded = []Request{
	{nsAccount, "CreateAppSpecificPassword"},
	{nsAccount, "Auth"},
	{nsAccount, "ChangePassword"},
	{nsAccount, "ModifyPrefs"},
	{nsAccount, "ModifyProperties"},
	{nsAccount, "EnableTwoFactorAuth"},
	{nsAccount, "DisableTwoFactorAuth"},
	{nsAccount, "GenerateScratchCodes"},
	{nsAccount, "GrantRights"},
	{nsAccount, "CreateIdentity"},
	{nsAccount, "CreateSignature"},
	{nsMail, "SendMsg"},
	{nsMail, "SaveDraft"},
	{nsMail, "MsgAction"},
	{nsMail, "ItemAction"},
	{nsMail, "ConvAction"},
	{nsMail, "FolderAction"},
	{nsMail, "CreateFolder"},
	{nsMail, "CreateMountpoint"},
	{nsMail, "ModifyFilterRules"},
	{nsMail, "ModifyOutgoingFilterRules"},
	{nsMail, "SetMailboxMetadata"},
	{"urn:zimbra", "Batch"},
	{"urn:zimbraAdmin", "Search"},
	{nsAccount, "Search"},
	{nsMail, "GetInfo"},
	{nsMail, "GetAppSpecificPasswords"},
	{nsMail, "search"},
	{nsMail, "Search "},
	{nsMail, "SearchRequest"},
	{nsMail, ""},
	{"", "Search"},
	{nsMail + " ", "Search"},
	{},
}

// Each request off a list is refused by its method before anything reaches mailboxd, though it
// would answer: the requests excluded by both, the retiring ones by Read, the reading ones by
// SendRetiring.
func TestOffTheListIsNotSent(t *testing.T) {
	type send = func(context.Context, string, Request, map[string]any, any) error
	ctx := context.Background()
	for name, c := range map[string]struct {
		send func(*Client) send
		off  []Request
	}{
		"Read":         {func(c *Client) send { return c.Read }, append(slices.Clone(excluded), retiring[:]...)},
		"SendRetiring": {func(c *Client) send { return c.SendRetiring }, append(slices.Clone(excluded), reading[:]...)},
	} {
		for _, r := range c.off {
			s, w := serve(t)
			if err := c.send(w)(ctx, "tok", r, map[string]any{"appName": "MCP — outil"}, nil); !errors.Is(err, ErrNotAllowed) {
				t.Errorf("%s %s: %v", name, r, err)
			}
			if paths, _ := s.sent(); len(paths) != 0 {
				t.Errorf("%s %s: sent %v", name, r, paths)
			}
		}
	}
}

// Each request of a list is sent by its method, at its path, in its own namespace whatever the
// body says.
func TestTheListsAreSent(t *testing.T) {
	ctx := context.Background()
	s, w := serve(t)
	var want, wantNS []string
	for _, r := range reading {
		if err := w.Read(ctx, "tok", r, map[string]any{"_jsns": "urn:zimbraAdmin"}, nil); err != nil {
			t.Fatalf("%s: %v", r, err)
		}
		want, wantNS = append(want, "/service/soap/"+r.name+"Request"), append(wantNS, r.ns)
	}
	for _, r := range retiring {
		if err := w.SendRetiring(ctx, "tok", r, map[string]any{"_jsns": "urn:zimbraAdmin"}, nil); err != nil {
			t.Fatalf("%s: %v", r, err)
		}
		want, wantNS = append(want, "/service/soap/"+r.name+"Request"), append(wantNS, r.ns)
	}
	if paths, ns := s.sent(); !slices.Equal(paths, want) || !slices.Equal(ns, wantNS) {
		t.Fatalf("sent %v %v", paths, ns)
	}
}

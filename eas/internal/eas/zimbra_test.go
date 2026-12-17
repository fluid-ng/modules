// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

// fakeZimbra answers SyncRequest with what it is given, and notes the requests. The responses
// follow a reading of Sync.java: they prove nothing about the real format.
func fakeZimbra(t *testing.T, responses ...string) (*Zimbra, *[]map[string]any) {
	t.Helper()
	received := &[]map[string]any{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var q struct {
			Body map[string]map[string]any
		}
		_ = json.Unmarshal(b, &q)
		*received = append(*received, q.Body["SyncRequest"])
		i := min(len(*received), len(responses)) - 1
		fmt.Fprintf(w, `{"Body":{"SyncResponse":%s}}`, responses[i])
	}))
	t.Cleanup(ts.Close)
	return NewZimbra(zimbra.NewClient(ts.URL)), received
}

func TestChangesInitial(t *testing.T) {
	z, received := fakeZimbra(t, `{"token":1234,"folder":[{"id":"1","folder":[{"id":"2","m":[{"ids":"10,11"}],"folder":[{"id":"300","m":[{"ids":"99"}]}]}]}]}`)
	since := time.Unix(1700000000, 0)
	delta, err := z.Changes(mail.WithToken(context.Background(), "j"), "2", "", since)
	if err != nil {
		t.Fatal(err)
	}
	if delta.Token != "1234" || !reflect.DeepEqual(delta.Present, []string{"10", "11"}) {
		t.Fatalf("delta: %+v", delta)
	}
	q := (*received)[0]
	if q["l"] != "2" || q["msgCutoff"] != float64(1700000000) || q["token"] != nil {
		t.Fatalf("request: %+v", q)
	}
}

func TestChangesDelta(t *testing.T) {
	z, received := fakeZimbra(t,
		`{"token":"1240-55","more":true,"m":[{"id":"12","l":"2"},{"id":"13","l":"300"},{"id":"14"}],"deleted":[{"ids":"10,11"}]}`,
		`{"token":"1250","deleted":{"ids":"15"}}`)
	delta, err := z.Changes(mail.WithToken(context.Background(), "j"), "2", "1234", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if delta.Token != "1250" {
		t.Fatalf("token: %s", delta.Token)
	}
	if !reflect.DeepEqual(delta.Present, []string{"12", "14"}) {
		t.Fatalf("present: %v", delta.Present)
	}
	if !reflect.DeepEqual(delta.Deleted, []string{"10", "11", "13", "15"}) {
		t.Fatalf("deleted: %v", delta.Deleted)
	}
	if (*received)[1]["token"] != "1240-55" {
		t.Fatalf("next page: %+v", (*received)[1])
	}
}

func TestMissingTokenIsAnError(t *testing.T) {
	z, _ := fakeZimbra(t, `{}`)
	if _, err := z.Changes(context.Background(), "2", "", time.Time{}); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("error expected: %v", err)
	}
}

func TestFoldersEAS(t *testing.T) {
	got := foldersEAS([]mail.Folder{{ID: "2", Name: "Boîte", Icon: "inbox"}, {ID: "flag", Icon: "flag"}, {ID: "archive", Icon: "archive"},
		{ID: "300", Name: "Clients", Short: "Clients", Icon: "folder"}, {ID: "301", Name: "Acme", Short: "Acme", Icon: "folder", Depth: 1},
		{ID: "t-1", IsTag: true}, {ID: "400", Share: true}, {ID: "401", View: "contact"}})
	want := []Folder{{"2", "0", "Boîte", 2}, {"300", "0", "Clients", 12}, {"301", "300", "Acme", 12}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

// A device cannot type a code: an account with a second factor gets a refusal, which a device shows,
// and not a failure, which it would retry.
func TestLoginSecondFactor(t *testing.T) {
	cases := map[string]struct {
		answer string
		token  string
		err    error
	}{
		"password alone": {answer: `{"Body":{"AuthResponse":{"authToken":[{"_content":"t"}]}}}`, token: "t"},
		"asks for a code": {answer: `{"Body":{"AuthResponse":{"authToken":[{"_content":"partial"}],"twoFactorAuthRequired":{"_content":"true"}}}}`,
			err: mail.ErrCredentials},
		"must set one up": {answer: `{"Body":{"Fault":{"Code":{"Value":"soap:Sender"},"Reason":{"Text":"setup"},"Detail":{"Error":{"Code":"account.TWO_FACTOR_SETUP_REQUIRED"}}}}}`,
			err: mail.ErrCredentials},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				io.WriteString(w, c.answer)
			}))
			t.Cleanup(ts.Close)
			token, err := NewZimbra(zimbra.NewClient(ts.URL)).Login(context.Background(), "camille@example.org", "secret")
			if token != c.token || !errors.Is(err, c.err) {
				t.Fatalf("token %q, error %v", token, err)
			}
		})
	}
}

// TestAccess reads the account's name, its aliases and its ActiveSync switch from one GetInfo. The
// name is the account's own, as Zimbra gives it, even when the session was opened by an alias.
func TestAccess(t *testing.T) {
	cases := map[string]struct {
		name, attrs string
		want        bool
		aliases     string
	}{
		"enabled":  {`"camille@example.org"`, `{"zimbraFeatureMobileSyncEnabled":"TRUE"}`, true, ""},
		"disabled": {`"camille@example.org"`, `{"zimbraFeatureMobileSyncEnabled":"FALSE"}`, false, ""},
		"missing":  {`"camille@example.org"`, `{"displayName":"Camille"}`, false, ""},
		"no name":  {`""`, `{"zimbraFeatureMobileSyncEnabled":"TRUE"}`, true, ""},
		"an alias": {`"camille@example.org"`, `{"zimbraFeatureMobileSyncEnabled":"TRUE","zimbraMailAlias":"c.martin@example.org"}`, true,
			"c.martin@example.org"},
		"aliases": {`"camille@example.org"`, `{"zimbraFeatureMobileSyncEnabled":"TRUE","zimbraMailAlias":["c.martin@example.org","cb@example.org"]}`,
			true, "c.martin@example.org,cb@example.org"},
	}
	for label, c := range cases {
		t.Run(label, func(t *testing.T) {
			var sections any
			calls := 0
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Body map[string]map[string]any
				}
				_ = json.NewDecoder(r.Body).Decode(&q)
				calls++
				sections = q.Body["GetInfoRequest"]["sections"]
				fmt.Fprintf(w, `{"Body":{"GetInfoResponse":{"name":%s,"attrs":{"_attrs":%s}}}}`, c.name, c.attrs)
			}))
			t.Cleanup(ts.Close)
			acct, err := NewZimbra(zimbra.NewClient(ts.URL)).Access(mail.WithToken(context.Background(), "t"))
			if err != nil {
				t.Fatal(err)
			}
			if acct.MobileSync != c.want || sections != "attrs,prefs" || calls != 1 {
				t.Errorf("%v, sections %v, %d calls", acct.MobileSync, sections, calls)
			}
			if want := strings.Trim(c.name, `"`); acct.Name != want {
				t.Errorf("name %q, want %q", acct.Name, want)
			}
			if got := strings.Join(acct.Aliases, ","); got != c.aliases {
				t.Errorf("aliases %q, want %q", got, c.aliases)
			}
		})
	}
}

// TestAccessReadsTheLocale: the same GetInfo gives the account's language, in its prefs; none is "".
func TestAccessReadsTheLocale(t *testing.T) {
	for prefs, want := range map[string]string{`,"prefs":{"_attrs":{"zimbraPrefLocale":"fr"}}`: "fr", `,"prefs":{"_attrs":{}}`: "", "": ""} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"Body":{"GetInfoResponse":{"name":"camille@example.org","attrs":{"_attrs":{"zimbraFeatureMobileSyncEnabled":"TRUE"}}%s}}}`, prefs)
		}))
		acct, err := NewZimbra(zimbra.NewClient(ts.URL)).Access(mail.WithToken(context.Background(), "t"))
		ts.Close()
		if err != nil || acct.Locale != want || !acct.MobileSync {
			t.Errorf("%q: locale %q, want %q (%v)", prefs, acct.Locale, want, err)
		}
	}
}

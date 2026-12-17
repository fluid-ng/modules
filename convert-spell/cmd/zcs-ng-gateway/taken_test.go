// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"maps"
	"os/user"
	"testing"

	"github.com/fluid-ng/modules/front/internal/gateway/frontapi"
)

// The uids no module may have are found by the users' names, whoever runs the command: under root,
// the gateway's user is taken all the same, and a user missing from the system is not.
func TestTakenUIDs(t *testing.T) {
	users := func(known map[string]string, fail error) func(string) (*user.User, error) {
		return func(name string) (*user.User, error) {
			if uid, ok := known[name]; ok {
				return &user.User{Username: name, Uid: uid}, nil
			}
			if fail != nil {
				return nil, fail
			}
			return nil, user.UnknownUserError(name)
		}
	}
	both := map[string]string{gatewayUser: "120", frontapi.FrontUser: "121"}
	for _, c := range []struct {
		name  string
		users map[string]string
		self  int
		want  map[int]string
	}{
		{"under root, both users", both, 0, map[int]string{0: "this process", 120: "the gateway", 121: "the webmail"}},
		{"as the gateway", both, 120, map[int]string{120: "the gateway", 121: "the webmail"}},
		{"no webmail", map[string]string{gatewayUser: "120"}, 0, map[int]string{0: "this process", 120: "the gateway"}},
		{"neither user", nil, 0, map[int]string{0: "this process"}},
	} {
		got, err := takenOf(users(c.users, nil), c.self)
		if err != nil || !maps.Equal(got, c.want) {
			t.Errorf("%s: %v, %v", c.name, got, err)
		}
	}
	failed := errors.New("the user base is unreadable")
	if got, err := takenOf(users(nil, failed), 0); !errors.Is(err, failed) || got != nil {
		t.Errorf("a lookup that fails: %v, %v", got, err)
	}
	if got, err := takenOf(users(map[string]string{gatewayUser: "x"}, nil), 0); err == nil || got != nil {
		t.Errorf("a uid that is no number: %v, %v", got, err)
	}
}

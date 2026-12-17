// SPDX-License-Identifier: AGPL-3.0-or-later

package gocore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
)

// The capabilities a request names: the socket shows these and no other.
const (
	capCore       = "urn:ietf:params:jmap:core"
	capMail       = "urn:ietf:params:jmap:mail"
	capContacts   = "urn:ietf:params:jmap:contacts"
	capPrincipals = "urn:ietf:params:jmap:principals"
)

// using names core and the capability of each method the request calls, once each (RFC 8620,
// 3.3): a method whose capability the request does not name is unknownMethod, and one the core
// does not have refuses the whole request. A request of the mail never names the contacts.
func using(calls []invocation) []string {
	out := []string{capCore}
	for _, c := range calls {
		capability := capMail
		switch {
		case strings.HasPrefix(c.name, "AddressBook/"), strings.HasPrefix(c.name, "ContactCard/"):
			capability = capContacts
		case strings.HasPrefix(c.name, "Principal/"):
			capability = capPrincipals
		}
		if !slices.Contains(out, capability) {
			out = append(out, capability)
		}
	}
	return out
}

// invocation is one method call, or its answer: [name, arguments, call id] (RFC 8620, 3.2).
type invocation struct {
	name string
	args json.RawMessage
	id   string
}

func (i invocation) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{i.name, i.args, i.id})
}

func (i *invocation) UnmarshalJSON(b []byte) error {
	var a []json.RawMessage
	if err := json.Unmarshal(b, &a); err != nil {
		return err
	}
	if len(a) != 3 {
		return errors.New("gocore: an invocation has three parts")
	}
	if err := json.Unmarshal(a[0], &i.name); err != nil {
		return err
	}
	i.args = a[1]
	return json.Unmarshal(a[2], &i.id)
}

// method is a call to send: its arguments are marshalled with it.
func method(name, id string, args any) (invocation, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return invocation{}, err
	}
	return invocation{name: name, args: raw, id: id}, nil
}

// methodError is a method's refusal (RFC 8620, 3.6.2), by its type. Its description is the
// core's text, about what the call asked: it is not kept.
type methodError struct {
	method string
	kind   string
}

func (e *methodError) Error() string { return fmt.Sprintf("gocore: %s: %s", e.method, e.kind) }

// call sends the calls in one request and returns each answer's arguments by its call id. A token
// the core refuses is ErrSession, and the mailbox is lost: the door logs in again. A method's
// refusal is a *methodError; a call left without an answer is ErrUnavailable, and so is an answer
// of more than maxAnswer bytes, a message's bodies included.
func (m *Mailbox) call(ctx context.Context, calls ...invocation) (map[string]json.RawMessage, error) {
	body, err := json.Marshal(struct {
		Using       []string     `json:"using"`
		MethodCalls []invocation `json:"methodCalls"`
	}{using(calls), calls})
	if err != nil {
		return nil, err
	}
	raw, err := m.core.do(ctx, http.MethodPost, "/jmap/api", m.token, body, maxAnswer)
	var r *refusal
	if errors.As(err, &r) && r.status == http.StatusUnauthorized {
		m.lost.Store(true)
		return nil, core.ErrSession
	}
	if err != nil {
		return nil, err
	}
	var rep struct {
		MethodResponses []invocation `json:"methodResponses"`
	}
	if err := json.Unmarshal(raw, &rep); err != nil {
		return nil, fmt.Errorf("%w: /jmap/api: unreadable answer", core.ErrUnavailable)
	}
	out := make(map[string]json.RawMessage, len(calls))
	for _, a := range rep.MethodResponses {
		if a.name == "error" {
			var e struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(a.args, &e)
			name := a.id
			for _, c := range calls {
				if c.id == a.id {
					name = c.name
				}
			}
			kind := e.Type
			if len(kind) > 64 || !printable(kind) {
				kind = "unreadable"
			}
			return nil, &methodError{method: name, kind: kind}
		}
		out[a.id] = a.args
	}
	for _, c := range calls {
		if _, ok := out[c.id]; !ok {
			return nil, fmt.Errorf("%w: %s: no answer", core.ErrUnavailable, c.name)
		}
	}
	return out, nil
}

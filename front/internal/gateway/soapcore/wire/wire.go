// SPDX-License-Identifier: AGPL-3.0-or-later

// Package wire is the gateway's only way to mailboxd with the token an application password opened:
// the SOAP requests of two closed lists, and the download of a message's part. A request off the
// lists cannot be named outside this package: Request has no exported field, and its only values
// are the variables below, whose names and namespaces are written here and nowhere else. Nothing
// else of zimbra.Client is in reach of its users: no other request, no upload, no other servlet.
// The commands make the client of the lists over their client of mailboxd, and give it to
// soapcore, which never holds the latter.
//
// The reading of a mailbox (Read) serves the calls. The retirement of an application password
// (SendRetiring) serves the door alone, for a grant it kills. AuthRequest is on neither list:
// soapcore writes it itself, on the authentication port.
package wire

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

const (
	nsMail    = "urn:zimbraMail"
	nsAccount = "urn:zimbraAccount"
)

// A Request is a SOAP request of the lists: its namespace, and its element without "Request". Its
// zero value is on no list.
type Request struct{ ns, name string }

func (r Request) String() string { return "{" + r.ns + "}" + r.name + "Request" }

// The reading of a mailbox: the account's information, its folders and its labels, a search, a
// message, the end of the session.
var (
	GetInfo    = Request{nsAccount, "GetInfo"}
	EndSession = Request{nsAccount, "EndSession"}
	GetFolder  = Request{nsMail, "GetFolder"}
	GetTag     = Request{nsMail, "GetTag"}
	Search     = Request{nsMail, "Search"}
	GetMsg     = Request{nsMail, "GetMsg"}
)

// The retirement of an application password: the account's list of them, and the revocation of
// one by its name.
var (
	GetAppPasswords   = Request{nsAccount, "GetAppSpecificPasswords"}
	RevokeAppPassword = Request{nsAccount, "RevokeAppSpecificPassword"}
)

// The lists, by value: what Read and SendRetiring accept. A variable above that a user of the
// package would reassign changes nothing here.
var (
	reading = [...]Request{{nsAccount, "GetInfo"}, {nsAccount, "EndSession"}, {nsMail, "GetFolder"},
		{nsMail, "GetTag"}, {nsMail, "Search"}, {nsMail, "GetMsg"}}
	retiring = [...]Request{{nsAccount, "GetAppSpecificPasswords"}, {nsAccount, "RevokeAppSpecificPassword"}}
)

// ErrNotAllowed says a request off the list was asked: nothing was sent.
var ErrNotAllowed = errors.New("soapcore: request not allowed")

// Client sends the requests of the lists with a token, through a client of mailboxd it keeps to
// itself.
type Client struct{ c *zimbra.Client }

// New makes a client of the lists over a client of mailboxd. Nil gives nil.
func New(c *zimbra.Client) *Client {
	if c == nil {
		return nil
	}
	return &Client{c: c}
}

// Read sends a request of the reading of a mailbox, and reads its answer into out. Any other
// request, a retiring one included, is refused before anything is written. The namespace written
// is the request's own, whatever body says: body carries the request's attributes and elements
// only.
func (w *Client) Read(ctx context.Context, token string, r Request, body map[string]any, out any) error {
	if !slices.Contains(reading[:], r) {
		return fmt.Errorf("%w: %s", ErrNotAllowed, r)
	}
	return w.post(ctx, token, r, body, out)
}

// SendRetiring sends a request of the retirement of an application password, and no other.
// soapcore's Core.Retire alone calls it.
func (w *Client) SendRetiring(ctx context.Context, token string, r Request, body map[string]any, out any) error {
	if !slices.Contains(retiring[:], r) {
		return fmt.Errorf("%w: %s", ErrNotAllowed, r)
	}
	return w.post(ctx, token, r, body, out)
}

// post writes a request its caller checked against its list.
func (w *Client) post(ctx context.Context, token string, r Request, body map[string]any, out any) error {
	b := make(map[string]any, len(body)+1)
	maps.Copy(b, body)
	b["_jsns"] = r.ns
	return w.c.Call(ctx, token, r.name, b, out)
}

// Download reads a part of a message from the content servlet, a GET whose path and parameters the
// client of mailboxd writes itself.
func (w *Client) Download(ctx context.Context, token, msg, part string) (*mail.AttachmentBlob, error) {
	return w.c.Download(ctx, token, msg, part)
}

// RawSourceHead reads the start of a message's source from the content servlet, uncompressed: a
// reader that stops after the header block. The client of mailboxd writes the path and the
// parameters itself.
func (w *Client) RawSourceHead(ctx context.Context, token, msg string) (*mail.AttachmentBlob, error) {
	return w.c.RawSourceHead(ctx, token, msg)
}

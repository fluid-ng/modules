// SPDX-License-Identifier: AGPL-3.0-or-later

// Package coreweb is the mail source that reads the core of Fluid-NG by the socket it keeps for the webmail:
// the exchange that gives a token, the account's API, and JMAP by that token. It satisfies mail.Store and
// mail.Auth; what the core does not offer yet answers mail.ErrNotOffered (unoffered.go).
package coreweb

//go:generate sh -c "cd ../.. && go run ./internal/coreweb/internal/genstub > internal/coreweb/unoffered.go"

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/httpsec"
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// maxAnswer bounds what is read of an answer of the exchange or the account's API: they are small.
const maxAnswer = 1 << 20

// maxJMAPAnswer bounds an answer of the JMAP API: it carries message bodies, and the core writes « < », « > » and « & »
// in six bytes. A body is asked for at most maxBody, a few messages at a time (see message.go): this holds them all.
const maxJMAPAnswer = 64 << 20

// ErrNoClientIP: a call came without the browser's address. The core asks for it on every path of the socket (it
// counts the attempts and the locks by it), and the front does not make one up.
var ErrNoClientIP = i18n.New("the browser's address is missing")

// Client talks to the socket of the core: the exchange and the account's API (JSON), and JMAP.
type Client struct {
	socket string
	http   *http.Client
}

// New is a client of the socket at path. No connection is made before the first call.
func New(socket string) *Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return &Client{socket: socket, http: &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return d.DialContext(ctx, "unix", socket)
			},
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
		},
		// An answer of the core is never a redirect: following one would carry the token elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Refusal is an answer of the core that says no, by the type it gives (refusalOf, in the core).
type Refusal struct {
	Kind       string // invalid, disabled, blocked, unavailable, code, step, enrol, token, reauth, weak, ...
	Status     int
	Rule       string // weak: the rule the new password breaks
	N          int    // weak: the number the rule asks for
	RetryAfter time.Duration
}

func (r *Refusal) Error() string { return fmt.Sprintf("core: refused (%s, %d)", r.Kind, r.Status) }

// call sends one request to the socket. in is the JSON body, nil for none; token is the raw token of the
// webmail, "" for none; out receives the answer when it is not nil. A status outside 2xx is a *Refusal when the
// core gave a type, otherwise an error that says the core failed.
func (c *Client) call(ctx context.Context, method, path, token string, in, out any) error {
	ip := mail.ClientIP(ctx)
	if ip == "" {
		return ErrNoClientIP
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://core"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-Real-IP", ip)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return i18n.Errorf("%w (%s)", mail.ErrUnreached, err.Error())
	}
	defer resp.Body.Close()
	limit := int64(maxAnswer)
	if strings.HasPrefix(path, "/jmap/") {
		limit = maxJMAPAnswer
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return i18n.Errorf("%w (%s)", mail.ErrUnreached, err.Error())
	}
	if int64(len(data)) > limit {
		// Cut, it would not read: that is said, not left to the decoder.
		return ErrAnswerTooLarge
	}
	if resp.StatusCode/100 != 2 {
		return refusalOf(resp, data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("core: answer of %s unreadable: %w", path, err)
	}
	return nil
}

// refusalOf reads a refusal: {"error": type, "rule": ..., "n": ...}. An answer without a type is the core's
// own failure: 400 request, 500 server, or a proxy's.
func refusalOf(resp *http.Response, data []byte) error {
	var a struct {
		Error string `json:"error"`
		Rule  string `json:"rule"`
		N     int    `json:"n"`
	}
	r := &Refusal{Status: resp.StatusCode}
	if json.Unmarshal(data, &a) == nil && a.Error != "" {
		r.Kind, r.Rule, r.N = a.Error, a.Rule, a.N
	} else {
		r.Kind = "server"
		if resp.StatusCode == http.StatusBadRequest {
			r.Kind = "request"
		}
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		r.RetryAfter = time.Duration(s) * time.Second
	}
	return r
}

// open sends a GET to the socket and gives its body to read, to be closed by the caller: a download is streamed, not read
// whole. A status outside 2xx is a refusal (see call), and 404 says the blob is not there.
func (c *Client) open(ctx context.Context, path, token string, headers map[string]string) (*http.Response, error) {
	ip := mail.ClientIP(ctx)
	if ip == "" {
		return nil, ErrNoClientIP
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://core"+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Real-IP", ip)
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, i18n.Errorf("%w (%s)", mail.ErrUnreached, err.Error())
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		if resp.StatusCode == http.StatusNotFound {
			return nil, mail.ErrNotFound
		}
		return nil, refusalOf(resp, data)
	}
	return resp, nil
}

// upload sends the body to the upload address of the session as it is, without reading it whole, and gives the core's answer:
// 201 and the blob (RFC 8620, 6.1), or a problem (RFC 7807) the caller reads by its status and its type.
func (c *Client) upload(ctx context.Context, path, token, contentType string, body io.Reader) (blobID string, size int64, err error) {
	ip := mail.ClientIP(ctx)
	if ip == "" {
		return "", 0, ErrNoClientIP
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://core"+path, body)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("X-Real-IP", ip)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	resp, err := httpsec.Do(c.http, req)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		return "", 0, i18n.Errorf("%w (%s)", mail.ErrUnreached, err.Error())
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return "", 0, i18n.Errorf("%w (%s)", mail.ErrUnreached, err.Error())
	}
	if resp.StatusCode != http.StatusCreated {
		var p struct {
			Type  string `json:"type"`
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &p)
		return "", 0, &UploadRefusal{Status: resp.StatusCode, Type: p.Type, Kind: p.Error}
	}
	var out struct {
		BlobID string `json:"blobId"`
		Size   int64  `json:"size"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.BlobID == "" {
		return "", 0, ErrBadAnswer
	}
	return out.BlobID, out.Size, nil
}

// UploadRefusal is an upload the core did not take: its status, the type of its problem (RFC 7807), or its error kind when it is
// the core's own refusal of a token.
type UploadRefusal struct {
	Status     int
	Type, Kind string
}

func (e *UploadRefusal) Error() string {
	return fmt.Sprintf("core: upload refused (%d %s%s)", e.Status, e.Type, e.Kind)
}

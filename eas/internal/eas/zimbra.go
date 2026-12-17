// SPDX-License-Identifier: AGPL-3.0-or-later

package eas

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

const nsMail = "urn:zimbraMail"

// Zimbra is a Zimbra account seen from EAS: mail.Store for what the front already does, and
// SyncRequest for the delta.
type Zimbra struct {
	c *zimbra.Client
	s *zimbra.Store
}

// NewZimbra returns the source that queries this server.
func NewZimbra(c *zimbra.Client) *Zimbra { return &Zimbra{c: c, s: zimbra.New(c)} }

func (z *Zimbra) call(ctx context.Context, name string, body, out any) error {
	return z.c.Call(ctx, mail.Token(ctx), name, body, out)
}

func (z *Zimbra) Login(ctx context.Context, account, password string) (string, error) {
	token, err := z.s.Login(ctx, account, password, mail.Device{})
	var code *mail.SecondFactor
	if errors.As(err, &code) || errors.Is(err, mail.ErrTwoFactorSetup) {
		return "", mail.ErrCredentials
	}
	return token, err
}

func (z *Zimbra) Logout(ctx context.Context, token string) error { return z.s.Logout(ctx, token) }

// Access reads, in one GetInfo, the account's name, its aliases and zimbraFeatureMobileSyncEnabled.
// The name is the account's own, whatever name or alias the session was opened with.
// zimbraFeatureMobileSyncEnabled is what Zimbra's autodiscover refuses a device on, and it counts as
// false when it is missing.
func (z *Zimbra) Access(ctx context.Context) (Account, error) {
	var rep struct {
		Name  string `json:"name"`
		Attrs struct {
			Values map[string]any `json:"_attrs"`
		} `json:"attrs"`
		Prefs struct {
			Values map[string]any `json:"_attrs"`
		} `json:"prefs"`
	}
	if err := z.call(ctx, "GetInfo", map[string]any{"_jsns": "urn:zimbraAccount", "sections": "attrs,prefs"}, &rep); err != nil {
		return Account{}, err
	}
	v := rep.Attrs.Values
	locale, _ := rep.Prefs.Values["zimbraPrefLocale"].(string)
	return Account{Name: rep.Name, Aliases: attrList(v["zimbraMailAlias"]),
		MobileSync: v["zimbraFeatureMobileSyncEnabled"] == "TRUE", Locale: locale}, nil
}

// attrList reads an attribute that has one value or several: Zimbra's JSON gives a string for one, a
// list for more.
func attrList(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, s := range x {
			if s, ok := s.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func (z *Zimbra) Folders(ctx context.Context) ([]Folder, error) {
	fs, err := z.s.Folders(ctx)
	if err != nil {
		return nil, err
	}
	calendars, err := z.s.Calendars(ctx)
	if err != nil {
		return nil, err
	}
	return append(foldersEAS(fs), calendarsEAS(calendars)...), nil
}

// Message tells a server refusal, specific to this message, from a failure, which can be retried.
func (z *Zimbra) Message(ctx context.Context, id string) (*mail.Message, error) {
	m, err := z.s.Message(ctx, id)
	var f *zimbra.Fault
	if errors.As(err, &f) {
		return nil, fmt.Errorf("%w (%s)", ErrMessage, f.Code)
	}
	return m, err
}

func (z *Zimbra) Original(ctx context.Context, id string) (*mail.AttachmentBlob, error) {
	return z.s.Original(ctx, id)
}

func (z *Zimbra) Attachment(ctx context.Context, msg, part string) (*mail.AttachmentBlob, error) {
	return z.s.AttachmentBlob(ctx, msg, part)
}

func (z *Zimbra) Identity(ctx context.Context) (mail.Identity, error) { return z.s.Identity(ctx) }

func (z *Zimbra) WaitForChange(ctx context.Context, state *mail.WaitState) (bool, error) {
	return z.s.WaitForChange(ctx, state)
}

func (z *Zimbra) Trash(ctx context.Context, id string) error { return z.s.TrashMessage(ctx, id) }

// Mark acts on the message alone: mail.Store.Act acts on the whole conversation.
func (z *Zimbra) Mark(ctx context.Context, id string, read, flagged *bool) error {
	op := func(on bool, name string) error {
		if !on {
			name = "!" + name
		}
		return z.call(ctx, "MsgAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": name}}, nil)
	}
	if read != nil {
		if err := op(*read, "read"); err != nil {
			return err
		}
	}
	if flagged != nil {
		return op(*flagged, "flag")
	}
	return nil
}

func (z *Zimbra) Move(ctx context.Context, id, folder string) error {
	return z.call(ctx, "MsgAction", map[string]any{"_jsns": nsMail, "action": map[string]any{"id": id, "op": "move", "l": folder}}, nil)
}

// SendMIME uploads the message, then sends it through SendMsg with <m aid=…/>. origid and rt mark
// the original as replied to or forwarded.
func (z *Zimbra) SendMIME(ctx context.Context, e Outgoing) error {
	aid, err := z.s.Upload(ctx, "message.eml", "message/rfc822", e.Body)
	if err != nil {
		return err
	}
	m := map[string]any{"aid": aid}
	if e.Origin != "" {
		m["origid"], m["rt"] = e.Origin, e.ReplyType
	}
	req := map[string]any{"_jsns": nsMail, "m": m}
	if !e.SaveCopy {
		req["noSave"] = 1
	}
	if e.Unique != "" {
		req["suid"] = e.Unique
	}
	return z.call(ctx, "SendMsg", req, nil)
}

func (z *Zimbra) Contacts(ctx context.Context, prefix string) ([]mail.Address, error) {
	return z.s.Contacts(ctx, prefix)
}

func (z *Zimbra) OutOfOffice(ctx context.Context) (mail.Absence, error) { return z.s.Absence(ctx) }

func (z *Zimbra) SetOutOfOffice(ctx context.Context, a mail.Absence) error {
	return z.s.WriteAbsence(ctx, a)
}

// Search calls SearchRequest at message level.
func (z *Zimbra) Search(ctx context.Context, query string, offset, limit int) (*Results, error) {
	var rep struct {
		More bool               `json:"more"`
		M    oneOrMany[syncMsg] `json:"m"`
	}
	err := z.call(ctx, "Search", map[string]any{"_jsns": nsMail, "query": query, "types": "message",
		"sortBy": "dateDesc", "offset": offset, "limit": limit}, &rep)
	var f *zimbra.Fault
	if errors.As(err, &f) && strings.Contains(f.Code, "QUERY_PARSE") {
		return nil, fmt.Errorf("%w (%s)", ErrQuery, f.Code)
	}
	if err != nil {
		return nil, err
	}
	out := &Results{More: rep.More}
	for _, m := range rep.M {
		out.Messages = append(out.Messages, Hit{ID: m.ID, Folder: m.L})
	}
	return out, nil
}

func zimbraRoot(parent string) string {
	if parent == "0" {
		return "1"
	}
	return parent
}

func (z *Zimbra) CreateFolder(ctx context.Context, name, parent string) (string, error) {
	var rep struct {
		Folder oneOrMany[struct {
			ID string `json:"id"`
		}] `json:"folder"`
	}
	err := z.call(ctx, "CreateFolder", map[string]any{"_jsns": nsMail,
		"folder": map[string]any{"name": name, "l": zimbraRoot(parent), "view": "message"}}, &rep)
	if err := folderError(err); err != nil {
		return "", err
	}
	if len(rep.Folder) == 0 {
		return "", errors.New("zimbra: CreateFolderResponse without a folder")
	}
	return rep.Folder[0].ID, nil
}

func (z *Zimbra) UpdateFolder(ctx context.Context, id, name, parent string) error {
	return folderError(z.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail,
		"action": map[string]any{"id": id, "op": "update", "name": name, "l": zimbraRoot(parent)}}, nil))
}

func (z *Zimbra) TrashFolder(ctx context.Context, id string) error {
	return folderError(z.call(ctx, "FolderAction", map[string]any{"_jsns": nsMail,
		"action": map[string]any{"id": id, "op": "trash"}}, nil))
}

func folderError(err error) error {
	var f *zimbra.Fault
	if errors.As(err, &f) {
		switch f.Code {
		case "mail.ALREADY_EXISTS":
			return mail.ErrExistsAlready
		case "service.INVALID_REQUEST", "mail.INVALID_NAME":
			return mail.ErrNameRefused
		}
	}
	return err
}

// Changes calls SyncRequest on the subtree of the folder. Zimbra's token covers the whole mailbox;
// the l attribute limits the response to the folder and its subfolders. A message that left this
// subtree comes back as deleted.
func (z *Zimbra) Changes(ctx context.Context, folder, token string, since time.Time) (*Delta, error) {
	delta := &Delta{Token: token}
	for {
		req := map[string]any{"_jsns": nsMail, "l": folder}
		if delta.Token != "" {
			req["token"] = delta.Token
		}
		if !since.IsZero() {
			req["msgCutoff"] = since.Unix()
			req["calCutoff"] = since.UnixMilli()
		}
		var rep syncResponse
		err := z.call(ctx, "Sync", req, &rep)
		var f *zimbra.Fault
		if errors.As(err, &f) && f.Code == "mail.MUST_RESYNC" {
			return nil, fmt.Errorf("%w (%s)", ErrResync, f.Code)
		}
		if err != nil {
			return nil, err
		}
		more, err := rep.mergeInto(delta, folder)
		if err != nil {
			return nil, err
		}
		if !more {
			return delta, nil
		}
	}
}

// syncResponse is a SyncResponse. An initial sync gives the folder tree and, in each folder, the
// list of identifiers; a delta gives m and deleted elements at the root.
type syncResponse struct {
	Token   looseString           `json:"token"`
	More    json.RawMessage       `json:"more"`
	Folder  oneOrMany[syncFolder] `json:"folder"`
	Deleted oneOrMany[syncIDs]    `json:"deleted"`
	M       oneOrMany[syncMsg]    `json:"m"`
	Appt    oneOrMany[syncMsg]    `json:"appt"`
}

type syncFolder struct {
	ID     string                `json:"id"`
	M      oneOrMany[syncIDs]    `json:"m"`
	Appt   oneOrMany[syncIDs]    `json:"appt"`
	Folder oneOrMany[syncFolder] `json:"folder"`
}

type syncIDs struct {
	IDs string `json:"ids"`
}

type syncMsg struct {
	ID string `json:"id"`
	L  string `json:"l"`
}

// mergeInto adds the response to the delta, and says if another page follows.
func (r *syncResponse) mergeInto(delta *Delta, folder string) (bool, error) {
	if r.Token == "" {
		return false, errors.New("zimbra: SyncResponse without a token")
	}
	initial := delta.Token == ""
	delta.Token = string(r.Token)
	if initial {
		// Zimbra does not complain about a folder that is gone: it returns the whole tree, without
		// it.
		d := findFolder(r.Folder, folder)
		if d == nil {
			return false, mail.ErrNotFound
		}
		for _, m := range append(d.M, d.Appt...) {
			delta.Present = append(delta.Present, splitIDs(m.IDs)...)
		}
		return false, nil
	}
	for _, s := range r.Deleted {
		delta.Deleted = append(delta.Deleted, splitIDs(s.IDs)...)
	}
	for _, m := range append(r.M, r.Appt...) {
		// The delta also covers subfolders; a message moved into one of them has left this one.
		if m.L != "" && m.L != folder {
			delta.Deleted = append(delta.Deleted, m.ID)
			continue
		}
		delta.Present = append(delta.Present, m.ID)
	}
	return isTrue(r.More), nil
}

func findFolder(ds []syncFolder, id string) *syncFolder {
	for i := range ds {
		if ds[i].ID == id {
			return &ds[i]
		}
		if d := findFolder(ds[i].Folder, id); d != nil {
			return d
		}
	}
	return nil
}

func splitIDs(ids string) []string {
	if ids == "" {
		return nil
	}
	return strings.Split(ids, ",")
}

func isTrue(b json.RawMessage) bool {
	v, _ := strconv.ParseBool(strings.Trim(string(b), `"`))
	return v
}

// looseString reads a value Zimbra writes sometimes as a number, sometimes as text: the token of an
// initial sync is an integer, that of a delta a string.
type looseString string

func (c *looseString) UnmarshalJSON(b []byte) error {
	*c = looseString(strings.Trim(string(b), `"`))
	return nil
}

// oneOrMany reads a repeated element, which Zimbra may write alone, without an array.
type oneOrMany[T any] []T

func (l *oneOrMany[T]) UnmarshalJSON(b []byte) error {
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '[' {
		return json.Unmarshal(b, (*[]T)(l))
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*l = []T{v}
	return nil
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// Distribution lists, as Classic's « Listes de distribution » reads and changes them
// (ZmAddrBookTreeController.dlFolderClicked, ZmContact.loadDlInfo, getDLMembers,
// toggleSubscription, _getAddOrRemoveReq): all in urn:zimbraAccount, the list named by its address.

// attrsList are the list's attributes the front reads.
const attrsList = "zimbraDistributionListUnsubscriptionPolicy,zimbraDistributionListSubscriptionPolicy,zimbraHideInGal,description,displayName"

// listZ is a list as GetAccountDistributionLists and GetDistributionList give it.
type listZ struct {
	Name     string `json:"name"`
	D        string `json:"d"`
	IsOwner  flag   `json:"isOwner"`
	IsMember flag   `json:"isMember"`
	Attrs    struct {
		Subscribe   string `json:"zimbraDistributionListSubscriptionPolicy"`
		Unsubscribe string `json:"zimbraDistributionListUnsubscriptionPolicy"`
		Hide        string `json:"zimbraHideInGal"`
		Description string `json:"description"`
		DisplayName string `json:"displayName"`
	} `json:"_attrs"`
}

func (l listZ) list() mail.DistributionList {
	name := l.D
	if name == "" {
		name = l.Attrs.DisplayName
	}
	if name == "" {
		name = l.Name
	}
	return mail.DistributionList{Address: l.Name, Name: name, Description: l.Attrs.Description, Owner: bool(l.IsOwner), Member: bool(l.IsMember),
		Subscribe: strings.ToUpper(l.Attrs.Subscribe), Unsubscribe: strings.ToUpper(l.Attrs.Unsubscribe), HiddenInGal: strings.EqualFold(l.Attrs.Hide, "TRUE")}
}

func byName(address string) map[string]any { return map[string]any{"by": "name", "_content": address} }

// DistributionLists asks for those the account owns and those it belongs to directly, as Classic.
func (s *Store) DistributionLists(ctx context.Context) ([]mail.DistributionList, error) {
	var rep struct {
		DL []listZ `json:"dl"`
	}
	if err := s.call(ctx, "GetAccountDistributionLists", map[string]any{"_jsns": nsAccount, "ownerOf": 1, "memberOf": "directOnly", "attrs": attrsList}, &rep); err != nil {
		return nil, err
	}
	out := make([]mail.DistributionList, 0, len(rep.DL))
	for _, l := range rep.DL {
		out = append(out, l.list())
	}
	return out, nil
}

// DistributionList reads one list, with the account's place in it.
func (s *Store) DistributionList(ctx context.Context, address string) (*mail.DistributionList, error) {
	var rep struct {
		DL []listZ `json:"dl"`
	}
	if err := s.call(ctx, "GetDistributionList", map[string]any{"_jsns": nsAccount, "dl": byName(address), "needOwners": 1}, &rep); err != nil {
		return nil, errorList(err)
	}
	if len(rep.DL) == 0 {
		return nil, mail.ErrNotFound
	}
	l := rep.DL[0].list()
	return &l, nil
}

// ListMembers reads a page of members (GetDistributionListMembers).
func (s *Store) ListMembers(ctx context.Context, address string, offset, limit int) ([]string, bool, error) {
	var rep struct {
		DLM []struct {
			Content string `json:"_content"`
		} `json:"dlm"`
		More flag `json:"more"`
	}
	if err := s.call(ctx, "GetDistributionListMembers", map[string]any{"_jsns": nsAccount, "dl": map[string]any{"_content": address}, "offset": offset, "limit": limit}, &rep); err != nil {
		return nil, false, errorList(err)
	}
	out := make([]string, 0, len(rep.DLM))
	for _, m := range rep.DLM {
		out = append(out, m.Content)
	}
	return out, bool(rep.More), nil
}

// Subscribe joins or leaves a list (SubscribeDistributionList); the server applies its policy.
func (s *Store) Subscribe(ctx context.Context, address string, join bool) (string, error) {
	op := "unsubscribe"
	if join {
		op = "subscribe"
	}
	var rep struct {
		Status string `json:"status"`
	}
	if err := s.call(ctx, "SubscribeDistributionList", map[string]any{"_jsns": nsAccount, "op": op, "dl": byName(address)}, &rep); err != nil {
		return "", errorList(err)
	}
	return rep.Status, nil
}

// ChangeMembers adds, then removes, members (DistributionListAction addMembers, removeMembers).
func (s *Store) ChangeMembers(ctx context.Context, address string, add, remove []string) error {
	for _, c := range []struct {
		op string
		l  []string
	}{{"addMembers", add}, {"removeMembers", remove}} {
		if len(c.l) == 0 {
			continue
		}
		dlm := make([]any, len(c.l))
		for i, a := range c.l {
			dlm[i] = map[string]any{"_content": a}
		}
		if err := s.call(ctx, "DistributionListAction", map[string]any{"_jsns": nsAccount, "dl": byName(address), "action": map[string]any{"op": c.op, "dlm": dlm}}, nil); err != nil {
			return errorList(err)
		}
	}
	return nil
}

// errorList translates the server's refusals about a list.
func errorList(err error) error {
	var f *Fault
	if errors.As(err, &f) {
		switch f.Code {
		case "account.NO_SUCH_DISTRIBUTION_LIST":
			return mail.ErrNotFound
		case "account.NO_SUCH_ACCOUNT":
			return mail.ErrUnknown
		}
	}
	return err
}

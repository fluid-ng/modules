// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/mail"
)

// The links of the tools. Each message the tools of fluid-ng-gateway name comes with a link,
// <prefix>/l/<identifier>, whose identifier the gateway sealed for the account that read it. The
// webmail asks the gateway to open it for the account of the user's session, reads that message
// with the same session, then sends the browser to it. The address it sends to is built from the
// message the session read, never from the request: a link names a message, not a page.

var (
	// linkShaped is what an identifier of a message may be: its prefix, then base64url. Its length
	// is bounded apart (gatewayMaxLink).
	linkShaped = regexp.MustCompile(`^msg_[A-Za-z0-9_-]+$`)
	// localItem is an item of the account itself, as mailboxd numbers it.
	localItem = regexp.MustCompile(`^[0-9]{1,10}$`)
	// localConversation is a conversation of the account: negative for a message alone.
	localConversation = regexp.MustCompile(`^-?[0-9]{1,10}$`)
)

var (
	linkNotFound    = i18n.Mark("This link opens no message of this mailbox: it may have been given for another account, or the message was deleted.")
	linkUnavailable = i18n.Mark("This link cannot be opened for now: the connected applications service is not answering. Try again later.")
)

// openLink sends the browser to the message a link of the tools names, in the account of the
// session. A link of another account, of another installation, forged or cut, or of a message
// since deleted, is not found, in the same words. A link is a page to open: fetched as an image or
// by a script, it does not exist, and the gateway is not asked.
func (s *Server) openLink(w http.ResponseWriter, r *http.Request) {
	if s.gateway == nil || s.auth == nil || !askedAs(r, "document") {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	if len(id) > gatewayMaxLink || !linkShaped.MatchString(id) {
		s.refuseWith(w, r, http.StatusNotFound, linkNotFound)
		return
	}
	linked, err := s.gatewayLink(r, id)
	switch {
	case errors.Is(err, mail.ErrSession):
		s.failure(w, r, err)
		return
	case refusalCode(err) == refusedLinkNotFound:
		s.refuseWith(w, r, http.StatusNotFound, linkNotFound)
		return
	case err == nil && !localItem.MatchString(linked.Message):
		err = fmt.Errorf("%w: %s: malformed message identifier", errGateway, gatewayPathLink)
	}
	if err != nil {
		s.log.Warn("tool link: gateway", "err", err)
		s.refuseWith(w, r, http.StatusServiceUnavailable, linkUnavailable)
		return
	}
	ctx := r.Context()
	m, err := s.store.Message(ctx, linked.Message)
	if errors.Is(err, mail.ErrNotFound) {
		s.refuseWith(w, r, http.StatusNotFound, linkNotFound)
		return
	}
	if err != nil {
		s.failure(w, r, err)
		return
	}
	if m.ID != linked.Message || !localItem.MatchString(m.FolderID) || !localConversation.MatchString(m.ConvID) {
		s.log.Warn("tool link: malformed message")
		s.refuseWith(w, r, http.StatusNotFound, linkNotFound)
		return
	}
	// The list the browser keeps: by message, the message alone; by conversation, its conversation
	// with the message unfolded. Unknown, the account's, as the box will read it.
	byMessage, known := viewKept(r)
	if !known {
		info, err := s.store.Info(ctx)
		if err != nil {
			s.failure(w, r, err)
			return
		}
		byMessage = info.ByMessage
	}
	target := s.prefix + "/d/" + m.FolderID + "/m/" + m.ConvID + "/msg/" + m.ID
	if byMessage {
		target = s.prefix + "/d/" + m.FolderID + "/m/" + m.ID
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import (
	"context"
	"fmt"
	"time"
)

// The plugin hooks of the API 1.0 (§ 5): a plugin the administrator registered adds a point to the client, and the client calls it through the
// core, which hands the plugin a token of invocation and gives back the blocks the plugin answered. The webmail draws the blocks; it never
// calls the plugin, and never gives it the session.

// The two points of the API 1.0.
const (
	HookMessageAction = "message.action" // an entry of the menu of a message
	HookPanel         = "panel"          // a side panel, open on a message or alone
)

// BlocksVersion is the version of the blocks the webmail draws.
const BlocksVersion = "1.0"

// Hook is a point a plugin offers: its plugin and its name (the two parts of the address of the call), the point it adds, and the title the plugin
// registered for it.
type Hook struct {
	Plugin, Hook, Point, Title string
}

// HookCall is a call of a hook: the object the user acts on, if there is one (its JMAP type, Email in 1.0, and its Id in the account), the account
// that holds it (the source says it when the client does not: an object of a shared mailbox is that account's, not the user's; a source that cannot
// says ErrNotOffered), and what the user did in the blocks of the last answer: the fields of a form, and the action of the button or form used.
// Type and ID come together, and are both empty for a panel opened alone.
type HookCall struct {
	Plugin, Hook string
	AccountID    string
	Type, ID     string
	Form         map[string]string
	Action       string
}

// HookTypeEmail is the one type of object a point is offered on in the API 1.0.
const HookTypeEmail = "Email"

// HookFailure is what the relay of the core answers when it does not give blocks (RFC 9457: a status, and a code that does not change). The
// client says it in its own words by the code, never by the plugin's or the core's.
type HookFailure struct {
	Status     int
	Code       string
	RetryAfter time.Duration // with a 429
}

func (e *HookFailure) Error() string { return fmt.Sprintf("hook: %d %s", e.Status, e.Code) }

// The codes of a failure the client knows.
const (
	HookUnknown     = "unknown_hook"       // 404: no such plugin or point, or it is not offered to this account
	HookBadRequest  = "bad_request"        // 400: what the client sent is not taken (the body, the object, the action)
	HookUnavailable = "plugin_unavailable" // 502: the plugin did not answer well
	HookTimeout     = "plugin_timeout"     // 504: ten seconds to the first octet, 120 for the whole answer
	HookBusy        = "rate_limited"       // 429
	HookNoAccount   = "account_not_listed" // 403: the account the call names is not one the session lists
	HookBadBlocks   = "invalid_blocks"     // 502: the answer is not blocks the relay takes
)

// HookEvent is one event of the answer of a plugin, as the core's relay passes it on (the plugin API 1.0, § 5.2): a block, the delta that goes on
// with a text already sent, or a sign that the stream is alive (a comment line: it counts as a first byte, and is nothing else).
type HookEvent struct {
	Block     any // a *blocks.Block (internal/blocks), which this package does not import: the console links it, and must not link the checker
	DeltaID   string
	DeltaText string
	Alive     bool
}

// HookStream is the answer of a plugin. Next gives the events in order, and io.EOF after the last: an answer in JSON is read as its blocks, and an
// end. A stream the relay closes on a problem ends in a *HookFailure, by its code. Close lets go of the connection to the core: it is called when the
// user goes away.
type HookStream interface {
	Next(ctx context.Context) (HookEvent, error)
	Close() error
}

// Hooks is a source that has plugin hooks.
type Hooks interface {
	// Hooks lists the points offered to the account: on an object (objType and id), its message.action and its panel ones; without (both empty),
	// the panel ones only; with a type and no id, those offered on that type of object, whichever it is (the list does not depend on the object: the
	// pages ask it once, to know whether to draw their entries at all). ErrNotFound: that object is not in the account. ErrNotOffered: the source
	// serves no plugin points (the core that does not answer the route yet): the pages draw none.
	Hooks(ctx context.Context, objType, id string) ([]Hook, error)
	// InvokeHook calls a point and gives the stream of its answer. An error is a *HookFailure, or the source's own.
	InvokeHook(ctx context.Context, call HookCall) (HookStream, error)
	// ResolveMessages says where the messages that blocks link to are in the account, by their JMAP identifier: those that are there, and
	// only those. A link to a message that is not there is drawn as text.
	ResolveMessages(ctx context.Context, ids []string) (map[string]MessageRef, error)
}

type hookObjectKey struct{}

// WithHookObject carries, in the context of a call, the object it is about (its identifier in the account, as the front names it): the messages
// that the blocks of the answer link to are looked for in the account that holds it, which the shared mailbox of that object may not be the user's.
func WithHookObject(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, hookObjectKey{}, id)
}

// HookObject is the object a call is about ("" for a panel opened alone): see WithHookObject.
func HookObject(ctx context.Context) string {
	id, _ := ctx.Value(hookObjectKey{}).(string)
	return id
}

// MessageRef is where a message is, for the link that opens it.
type MessageRef struct {
	FolderID, ConvID, ID string
}

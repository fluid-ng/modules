// SPDX-License-Identifier: AGPL-3.0-or-later

// Package textproto is the wire between the callers of the text extraction service (the core, the front) and the service
// (cmd/fluid-ng-text): two JSON types, a path, the bounds. It holds no logic. Both sides pin it in a test, so that a member
// added on one side fails the other's test: a new member goes through /v2, or through a GA that carries both sides.
//
// The service reads one mail as two texts and flags, and answers with the text a reader sees and what was found on the way
// (internal/modeltext). It never reads a raw message: the caller chooses the parts, decodes the transfer and the character set,
// and cuts each part before sending it.
package textproto

// The paths, on the service's Unix socket.
const (
	// ExtractPath takes a POST with an ExtractRequest and answers with an ExtractResponse.
	ExtractPath = "/v1/extract"
	// HealthPath takes a GET and answers 200 {"status":"ok"} while the service serves.
	HealthPath = "/v1/health"
)

// The bounds.
const (
	// MaxPart is what the service reads of one part, in bytes: the bound modeltext.MaxInput, which a test of the service
	// keeps equal. A caller cuts a part to it, on the encoded weight, and says so with HTMLCut or TextCut.
	MaxPart = 8 << 20
	// MaxBody is the largest request the service reads: two parts, and 4 KiB for the rest of the JSON. Beyond it, 413.
	MaxBody = 2*MaxPart + 4<<10
	// MaxBudget is the largest budget the service accepts, in characters: what it can read of a request.
	MaxBudget = 2 * MaxPart
)

// ExtractRequest is a mail to read: its HTML part and its text part, either may be empty.
type ExtractRequest struct {
	HTML string `json:"html"`
	Text string `json:"text"`
	// Filtered: the HTML is not the one sent, but a version filtered on the way. A core that has the HTML as sent says false.
	Filtered bool `json:"filtered"`
	// HTMLCut and TextCut: that part was cut by the caller, at a bound, and its end is missing.
	HTMLCut bool `json:"htmlCut"`
	TextCut bool `json:"textCut"`
	// Budget is the most characters of text to return, from 1 to MaxBudget.
	Budget int `json:"budget"`
}

// ExtractResponse is the text and what was found on the way.
type ExtractResponse struct {
	Text string `json:"text"`
	// Truncated: cut at the budget, or at the bound on what is read, or a part came cut.
	Truncated bool `json:"truncated"`
	// Hidden counts the passages taken out that a reader could not see, or may not.
	Hidden int `json:"hidden"`
	// Invisible counts the invisible characters taken out.
	Invisible int `json:"invisible"`
	// Misleading counts the links whose text names another site than the one they lead to.
	Misleading int `json:"misleading"`
	// Deceptive counts the other links that lead to a name whose characters can deceive.
	Deceptive int `json:"deceptive"`
	// StylesUnevaluated: a stylesheet or a rule could not be decided; hidden text may remain, or visible text may be missing.
	StylesUnevaluated bool `json:"stylesUnevaluated"`
	// PlainDiffers: the text part says something the HTML part does not show.
	PlainDiffers bool `json:"plainDiffers"`
	// Folded counts the lines of quoted reply folded.
	Folded int `json:"folded"`
}

// Problem is the body of every error, RFC 9457 (application/problem+json). Code is the member that tells the cases apart.
type Problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail,omitempty"`
	Code   string `json:"code"`
}

// The codes of Problem.
const (
	CodeBadRequest       = "bad_request"        // 400: invalid JSON, an unknown member, data after the object, invalid text, a budget out of bounds
	CodeMethodNotAllowed = "method_not_allowed" // 405
	CodeTooLarge         = "too_large"          // 413
	CodeUnsupportedMedia = "unsupported_media"  // 415
	CodeBusy             = "busy"               // 503: every place is taken, try again (Retry-After)
	CodeTimeout          = "timeout"            // 422: this mail took too long to read; the same mail would take as long again, so no Retry-After
	CodeUnavailable      = "unavailable"        // 503: the service is stopping
)

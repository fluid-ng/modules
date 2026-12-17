// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import "net/http"

// Problem is an error as a client sees it, in the shape of RFC 9457. The type is about:blank and the
// title the HTTP status text, as the RFC asks then; the code member is the stable identifier a
// client tests. The detail never carries mail content, a value the client searched for, or the
// core's own error.
type Problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
	// RetryAfter, in seconds, goes into the Retry-After header of a rate_limited answer.
	RetryAfter int `json:"-"`
}

func (p *Problem) Error() string { return p.Code }

// The codes of this lot. A missing item and an item outside the perimeter are the same not_found.
const (
	CodeInvalidRequest  = "invalid_request"
	CodeNotFound        = "not_found"
	CodeScopeNotGranted = "scope_not_granted"
	CodeRateLimited     = "rate_limited"
	CodeQuotaExceeded   = "quota_exceeded"
	CodePayloadTooLarge = "payload_too_large"
	CodeUnauthenticated = "unauthenticated"
	CodeUnavailable     = "unavailable"
	// The modules' socket's: a ticket past its end, and a module the account has not consented to.
	CodeTicketExpired   = "ticket_expired"
	CodeConsentRequired = "consent_required"
	// The webmail's, on the Go core: a consent asks a proof of less than five minutes, and the
	// second factor where the account's domain asks it.
	CodeProofRequired        = "proof_required"
	CodeSecondFactorRequired = "second_factor_required"
	// CodeLabelNotSearchable: the connection is limited to a label whose current name the search
	// cannot carry. The user renames the label; reading a message by its id still works.
	CodeLabelNotSearchable = "label_not_searchable"
	// CodeCapabilityMissing: the core this gateway serves does not have what the call asks, the
	// agenda of the modules' socket among them.
	CodeCapabilityMissing = "capability_missing"
)

var statuses = map[string]int{
	CodeInvalidRequest:  http.StatusBadRequest,
	CodeNotFound:        http.StatusNotFound,
	CodeScopeNotGranted: http.StatusForbidden,
	CodeRateLimited:     http.StatusTooManyRequests,
	CodeQuotaExceeded:   http.StatusTooManyRequests,
	CodePayloadTooLarge: http.StatusRequestEntityTooLarge,
	CodeUnauthenticated: http.StatusUnauthorized,
	CodeUnavailable:     http.StatusServiceUnavailable,
	CodeTicketExpired:   http.StatusUnauthorized,
	CodeConsentRequired: http.StatusForbidden,

	CodeProofRequired:        http.StatusForbidden,
	CodeSecondFactorRequired: http.StatusForbidden,

	CodeLabelNotSearchable: http.StatusConflict,
	CodeCapabilityMissing:  http.StatusNotImplemented,
}

// NewProblem builds the problem of a code, with an optional detail written by the gateway.
func NewProblem(code, detail string) *Problem {
	status, ok := statuses[code]
	if !ok {
		panic("tools: unknown problem code " + code)
	}
	return &Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code, Detail: detail}
}

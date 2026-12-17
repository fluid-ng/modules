// SPDX-License-Identifier: AGPL-3.0-or-later

// Package acme is the console's Let's Encrypt agent, fluid-ng-admin-acme (docs/admin/certificats.md,
// § 3.2): the ACME account, the orders and their HTTP-01 challenges, the choice of the names, the
// state, and the journal. It holds no key of a certificate, no secret of Zimbra, and no token beyond
// the request that brings it; what needs zimbra goes through the gestures (internal/acmegestes).
//
// Its network is bounded by its own code (sortie.go): each of its HTTP clients reaches only the
// destinations of its purpose, and is never redirected elsewhere.
package acme

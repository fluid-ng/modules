// SPDX-License-Identifier: AGPL-3.0-or-later

package issue

import (
	"fmt"
	"strings"
	"time"

	"github.com/fluid-ng/modules/front/internal/gateway/grant"
	"github.com/fluid-ng/modules/front/internal/gateway/tools"
	"github.com/fluid-ng/modules/front/internal/i18n"
)

// How a grant is written for the administrator and in the audit log, whoever asked for it: the
// command and the webmail write the same lines. The audit log's are in English (Asked, Granted);
// what mcp list shows is in the command's language (FromText, PerimeterText).

// DateFormat is how a date is written.
const DateFormat = "2006-01-02 15:04:05 UTC"

const day = 24 * time.Hour

// MaxWindowDays bounds a sliding window, in days.
const MaxWindowDays = 36500

// Asked is the grant as asked, for the intention line: the folders and the label counted, never
// named. The result line gives them as the store keeps them, by identifier (Granted).
func (r *Request) Asked() string {
	parts := []string{"scopes " + ScopesText(r.Terms.Scopes), fmt.Sprintf("%d folder(s), %d excluded", len(r.Folders), len(r.Exclude))}
	if r.Label != "" {
		parts = append(parts, "a label")
	}
	if per := r.Terms.Perimeter; !per.Since.IsZero() || per.Window > 0 {
		parts = append(parts, PerimeterText(i18n.English, r.Terms))
	}
	parts = append(parts, fmt.Sprintf("%d day(s)", int(r.Lifetime/day)), "accepted "+FromText(i18n.English, r.Terms.AllowedFrom))
	return strings.Join(parts, "; ")
}

// Granted is a grant as its result line gives it: what mcp list shows of it, in English.
func Granted(g *grant.Grant) string {
	return fmt.Sprintf("scopes %s; perimeter: %s; end %s; accepted %s", ScopesText(g.Scopes), PerimeterText(i18n.English, g.Terms),
		g.Expires.UTC().Format(DateFormat), FromText(i18n.English, g.AllowedFrom))
}

// FromText says where a token is accepted from.
func FromText(l *i18n.Lang, allowed string) string {
	if allowed == "" {
		return l.T("from everywhere")
	}
	return l.Tf("from %s", allowed)
}

// ScopesText lists the scopes.
func ScopesText(scopes []tools.Scope) string {
	var s []string
	for _, x := range scopes {
		s = append(s, string(x))
	}
	return strings.Join(s, ", ")
}

// PerimeterText names the folders by identifier: the store keeps nothing else, and a folder renamed
// since stays itself.
func PerimeterText(l *i18n.Lang, t grant.Terms) string {
	p := t.Perimeter
	var parts []string
	if len(p.Folders) > 0 {
		parts = append(parts, l.Tf("folders %s", strings.Join(p.Folders, ", ")))
	}
	if len(p.Exclude) > 0 {
		parts = append(parts, l.Tf("except %s", strings.Join(p.Exclude, ", ")))
	}
	if p.TagID != "" {
		parts = append(parts, l.Tf("label %s", p.TagID))
	}
	if !p.Since.IsZero() {
		parts = append(parts, l.Tf("since %s", p.Since.UTC().Format("2006-01-02")))
	}
	if p.Window > 0 {
		parts = append(parts, l.Nf(int(p.Window/(24*time.Hour)), "last %d day", "last %d days"))
	}
	if len(parts) == 0 {
		return l.T("all the mail")
	}
	return strings.Join(parts, ", ")
}

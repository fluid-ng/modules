// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"github.com/fluid-ng/modules/front/internal/i18n"
	"github.com/fluid-ng/modules/front/internal/lecture"
)

// markedLinks marks the misleading links of sanitized HTML that sits in the page: it renders it
// again only if it marked one, or had to read it flattened.
func markedLinks(l *i18n.Lang, propre string) string {
	body, flat := lecture.BodyOf(propre)
	if body == nil {
		return ""
	}
	if !lecture.MarkMisleading(l, body) && !flat {
		return propre
	}
	out, err := lecture.RenderChildren(body)
	if err != nil {
		return ""
	}
	return out
}

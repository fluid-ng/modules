// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"context"

	"github.com/fluid-ng/modules/front/internal/gateway/core"
	"github.com/fluid-ng/modules/front/internal/modeltext"
)

// ModelText is the extractor of mail_read: the text the reader sees in the reading pane, nothing
// more (internal/modeltext). Invisible characters taken out are not a mark: zero width spaces pad
// many ordinary mails. Tag characters, which write text no one sees, count as hidden text.
func ModelText(ctx context.Context, m core.Message, budget int) Body {
	r := modeltext.Extract(ctx, modeltext.Mail{HTML: m.HTML, Text: m.Text, Filtered: m.Filtered,
		HTMLCut: m.HTMLCut, TextCut: m.TextCut}, budget)
	return Body{
		Text:              r.Text,
		Truncated:         r.Truncated,
		HiddenText:        r.Hidden > 0,
		LinkMismatch:      r.Misleading > 0,
		LinkDeceptive:     r.Deceptive > 0,
		StylesUnevaluated: r.StylesUnevaluated,
		PlainDiffers:      r.PlainDiffers,
	}
}

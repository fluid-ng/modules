// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// sectionClient is the mailbox metadata section where the account's choice of webmail is kept:
// beside Classic's own (zwc:…), it follows the account on every device, and touches neither
// zimbraPrefClientType nor the directory.
// The name keeps what it was before the renaming to Fluid-NG, on purpose: the section is written in the
// mailbox of every user, and only the webmail reads it. Another name would lose the choice of an account
// that stayed idle, unless the old one were read for ever.
const sectionClient = "zwc:zcsng"

// ClientChoice reads the account's choice (GetMailboxMetadata); a section never written is no
// choice.
func (s *Store) ClientChoice(ctx context.Context) (string, error) {
	var rep struct {
		Meta []struct {
			Section string            `json:"section"`
			Attrs   map[string]string `json:"_attrs"`
		} `json:"meta"`
	}
	err := s.call(ctx, "GetMailboxMetadata", map[string]any{"_jsns": nsMail, "meta": map[string]any{"section": sectionClient}}, &rep)
	if f := (*Fault)(nil); errors.As(err, &f) && strings.Contains(f.Code, "NO_SUCH") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, m := range rep.Meta {
		if m.Section == sectionClient {
			return mail.ClientOf(m.Attrs["client"]), nil
		}
	}
	return "", nil
}

// WriteClientChoice keeps it (SetMailboxMetadata).
func (s *Store) WriteClientChoice(ctx context.Context, choice string) error {
	if mail.ClientOf(choice) == "" {
		return fmt.Errorf("unknown webmail choice: %q", choice)
	}
	return s.call(ctx, "SetMailboxMetadata", map[string]any{"_jsns": nsMail, "meta": map[string]any{"section": sectionClient,
		"_attrs": map[string]string{"client": choice}}}, nil)
}

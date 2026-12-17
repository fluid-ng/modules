// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fluid-ng/modules/front/internal/mail"
)

// A pasted image is an upload carried inline under its Content-ID (ParseMimeMessage: an <mp ci>
// holding <attach aid>), next to the images of a forwarded message.
func TestPastedImagesInTheRelatedPart(t *testing.T) {
	r := &mail.Compose{HTML: `<img src="cid:a@zcs-ng"><img src="cid:logo@exemple">`, Text: "x",
		Images: []mail.InlineUpload{{Upload: "u1:u2", CID: "a@zcs-ng"}},
		Inline: []mail.InlineReuse{{Reuse: mail.Reuse{Msg: "7", Part: "3"}, CID: "logo@exemple"}}}
	b, _ := json.Marshal(messageZ(r)["mp"])
	got := string(b)
	for _, want := range []string{`"ct":"multipart/related"`, `{"attach":{"aid":"u1:u2"},"ci":"a@zcs-ng"}`, `"ci":"logo@exemple"`} {
		if !strings.Contains(got, want) {
			t.Errorf("manque %s : %s", want, got)
		}
	}
	r.Inline = nil
	if b, _ = json.Marshal(messageZ(r)["mp"]); !strings.Contains(string(b), `{"attach":{"aid":"u1:u2"},"ci":"a@zcs-ng"}`) {
		t.Errorf("seule : %s", b)
	}
	r.Images = nil
	if b, _ = json.Marshal(messageZ(r)["mp"]); strings.Contains(string(b), "related") {
		t.Errorf("sans image : %s", b)
	}
}

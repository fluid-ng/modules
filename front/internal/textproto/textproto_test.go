// SPDX-License-Identifier: AGPL-3.0-or-later

package textproto

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The wire is pinned: its members, their JSON names and types, its paths and its bounds. The core pins the same text on its side
// (TestOpenAPIContract's way): a member that one side adds fails the test of the other. Rewrite this list only with the core's,
// in the same GA (a new member goes through /v2).
func TestWireIsPinned(t *testing.T) {
	shape := func(v any) string {
		var out []string
		rt := reflect.TypeOf(v)
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			out = append(out, fmt.Sprintf("%s %s `json:%q`", f.Name, f.Type, f.Tag.Get("json")))
		}
		return strings.Join(out, "\n")
	}
	for _, c := range []struct{ name, got, want string }{
		{"ExtractRequest", shape(ExtractRequest{}), "" +
			"HTML string `json:\"html\"`\n" +
			"Text string `json:\"text\"`\n" +
			"Filtered bool `json:\"filtered\"`\n" +
			"HTMLCut bool `json:\"htmlCut\"`\n" +
			"TextCut bool `json:\"textCut\"`\n" +
			"Budget int `json:\"budget\"`"},
		{"ExtractResponse", shape(ExtractResponse{}), "" +
			"Text string `json:\"text\"`\n" +
			"Truncated bool `json:\"truncated\"`\n" +
			"Hidden int `json:\"hidden\"`\n" +
			"Invisible int `json:\"invisible\"`\n" +
			"Misleading int `json:\"misleading\"`\n" +
			"Deceptive int `json:\"deceptive\"`\n" +
			"StylesUnevaluated bool `json:\"stylesUnevaluated\"`\n" +
			"PlainDiffers bool `json:\"plainDiffers\"`\n" +
			"Folded int `json:\"folded\"`"},
		{"Problem", shape(Problem{}), "" +
			"Type string `json:\"type\"`\n" +
			"Title string `json:\"title\"`\n" +
			"Status int `json:\"status\"`\n" +
			"Detail string `json:\"detail,omitempty\"`\n" +
			"Code string `json:\"code\"`"},
		{"paths", ExtractPath + " " + HealthPath, "/v1/extract /v1/health"},
		{"bounds", fmt.Sprint(MaxPart, " ", MaxBody, " ", MaxBudget), "8388608 16781312 16777216"},
		{"codes", strings.Join([]string{CodeBadRequest, CodeMethodNotAllowed, CodeTooLarge, CodeUnsupportedMedia, CodeBusy, CodeTimeout, CodeUnavailable}, " "),
			"bad_request method_not_allowed too_large unsupported_media busy timeout unavailable"},
	} {
		if c.got != c.want {
			t.Errorf("%s changed:\n got: %s\nwant: %s", c.name, c.got, c.want)
		}
	}
}

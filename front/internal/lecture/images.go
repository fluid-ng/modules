// SPDX-License-Identifier: AGPL-3.0-or-later

package lecture

import (
	"regexp"
)

// CSSURL is a url() of CSS. ruleSafe and the style policy refuse the backslash: no escape to read.
var CSSURL = regexp.MustCompile(`(?i)url\(\s*['"]?\s*([^'"()\s]+)\s*['"]?\s*\)`)

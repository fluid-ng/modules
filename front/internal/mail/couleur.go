// SPDX-License-Identifier: AGPL-3.0-or-later

package mail

import "strconv"

// NearestColor gives the palette color (ColorsClassic) closest to an rgb one written #rrggbb, by its hue; a grey without hue is
// « gris ». For what can only show a palette color.
func NearestColor(rgb string) string {
	v, _ := strconv.ParseUint(rgb[1:], 16, 32)
	r, g, b := float64(v>>16&0xff)/255, float64(v>>8&0xff)/255, float64(v&0xff)/255
	mx, mn := max(r, g, b), min(r, g, b)
	if mx-mn < 0.12 {
		return "gris"
	}
	var h float64
	switch mx {
	case r:
		h = 60 * (g - b) / (mx - mn)
	case g:
		h = 60*(b-r)/(mx-mn) + 120
	default:
		h = 60*(r-g)/(mx-mn) + 240
	}
	if h < 0 {
		h += 360
	}
	switch {
	case h < 15 || h >= 345:
		return "rouge"
	case h < 40:
		return "orange"
	case h < 70:
		return "jaune"
	case h < 165:
		return "vert"
	case h < 200:
		return "cyan"
	case h < 255:
		return "bleu"
	case h < 290:
		return "violet"
	}
	return "rose"
}

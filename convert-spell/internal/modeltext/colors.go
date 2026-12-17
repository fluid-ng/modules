// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"math"
	"strings"
)

// colorKind is what a color value says.
type colorKind int

const (
	colorConcrete  colorKind = iota // a color, computed
	colorKeep                       // inherit, unset, revert: what the element would have anyway
	colorInitial                    // initial: the property's own default
	colorCurrent                    // currentcolor: the element's text color
	colorUndecided                  // anything else: a syntax this package does not compute, a variable
)

// readColor reads a CSS color value. What it cannot compute it says so, and the caller treats the
// element as hidden: a color it cannot read may be the background's.
func readColor(v string) (color, colorKind) {
	v = strings.TrimSpace(strings.ToLower(v))
	switch {
	case wide(v):
		if v == "initial" {
			return color{}, colorInitial
		}
		return color{}, colorKeep
	case v == "currentcolor":
		return color{}, colorCurrent
	case v == "transparent":
		return color{}, colorConcrete
	case substitution(v):
		return color{}, colorUndecided
	}
	if hex, ok := named[v]; ok {
		return fromHex(hex), colorConcrete
	}
	if h, ok := strings.CutPrefix(v, "#"); ok {
		if c, ok := parseHex(h); ok {
			return c, colorConcrete
		}
		return color{}, colorUndecided
	}
	if c, ok := colorFunction(v); ok {
		return c, colorConcrete
	}
	return color{}, colorUndecided
}

// parseColor reads a concrete color, nothing else.
func parseColor(v string) (color, bool) {
	c, k := readColor(v)
	return c, k == colorConcrete
}

// wide says whether a value is one of the keywords every property takes.
func wide(v string) bool {
	switch v {
	case "inherit", "initial", "unset", "revert", "revert-layer":
		return true
	}
	return false
}

// substitution says whether a value is filled in elsewhere: a custom property, an environment
// value, an attribute. This package does not follow them.
func substitution(v string) bool {
	return strings.Contains(v, "var(") || strings.Contains(v, "env(") || strings.Contains(v, "attr(")
}

// colorFunction computes rgb(), hsl(), hwb(), lab(), lch(), oklab(), oklch() and color() in the
// sRGB, linear sRGB, Display P3 and XYZ spaces, legacy and modern syntaxes, « none » as zero.
// Colors out of the sRGB gamut are clipped. The relative syntax (from …), color-mix() and the
// others fail.
func colorFunction(v string) (color, bool) {
	open := strings.IndexByte(v, '(')
	if open <= 0 || !strings.HasSuffix(v, ")") {
		return color{}, false
	}
	fn, args := v[:open], v[open+1:len(v)-1]
	if strings.ContainsAny(args, "()") {
		return color{}, false // nested functions: calc(), a relative color
	}
	parts := strings.FieldsFunc(strings.ReplaceAll(args, "/", " / "), func(r rune) bool { return r == ',' || r == ' ' })
	space := ""
	if fn == "color" {
		if len(parts) == 0 {
			return color{}, false
		}
		space, parts = parts[0], parts[1:]
	}
	alpha := 1.0
	if i := indexOf(parts, "/"); i >= 0 {
		if i != len(parts)-2 {
			return color{}, false
		}
		var ok bool
		if alpha, ok = component(parts[i+1], 1); !ok {
			return color{}, false
		}
		parts = parts[:i]
	} else if len(parts) == 4 && (fn == "rgba" || fn == "hsla" || fn == "rgb" || fn == "hsl") {
		var ok bool
		if alpha, ok = component(parts[3], 1); !ok {
			return color{}, false
		}
		parts = parts[:3]
	}
	if len(parts) != 3 {
		return color{}, false
	}
	alpha = clamp(alpha)
	var x [3]float64
	read := func(i int, percent float64) bool {
		var ok bool
		x[i], ok = component(parts[i], percent)
		return ok
	}
	hue := func(i int) bool {
		var ok bool
		x[i], ok = angle(parts[i])
		return ok
	}
	var r, g, b float64
	switch fn {
	case "rgb", "rgba":
		if !read(0, 255) || !read(1, 255) || !read(2, 255) {
			return color{}, false
		}
		r, g, b = x[0]/255, x[1]/255, x[2]/255
	case "hsl", "hsla":
		if !hue(0) || !read(1, 100) || !read(2, 100) {
			return color{}, false
		}
		r, g, b = hsl(x[0], clamp(x[1]/100), clamp(x[2]/100))
	case "hwb":
		if !hue(0) || !read(1, 100) || !read(2, 100) {
			return color{}, false
		}
		r, g, b = hwb(x[0], clamp(x[1]/100), clamp(x[2]/100))
	case "lab":
		if !read(0, 100) || !read(1, 125) || !read(2, 125) {
			return color{}, false
		}
		r, g, b = fromXYZ65(bradford(labToXYZ50(x[0], x[1], x[2])))
	case "lch":
		if !read(0, 100) || !read(1, 150) || !hue(2) {
			return color{}, false
		}
		h := x[2] * math.Pi / 180
		r, g, b = fromXYZ65(bradford(labToXYZ50(x[0], x[1]*math.Cos(h), x[1]*math.Sin(h))))
	case "oklab":
		if !read(0, 1) || !read(1, 0.4) || !read(2, 0.4) {
			return color{}, false
		}
		r, g, b = fromOklab(x[0], x[1], x[2])
	case "oklch":
		if !read(0, 1) || !read(1, 0.4) || !hue(2) {
			return color{}, false
		}
		h := x[2] * math.Pi / 180
		r, g, b = fromOklab(x[0], x[1]*math.Cos(h), x[1]*math.Sin(h))
	case "color":
		if !read(0, 1) || !read(1, 1) || !read(2, 1) {
			return color{}, false
		}
		switch space {
		case "srgb":
			r, g, b = x[0], x[1], x[2]
		case "srgb-linear":
			r, g, b = encode(x[0]), encode(x[1]), encode(x[2])
		case "display-p3":
			lr, lg, lb := decode(x[0]), decode(x[1]), decode(x[2])
			r, g, b = fromXYZ65([3]float64{
				0.4865709486482162*lr + 0.26566769316909306*lg + 0.1982172852343625*lb,
				0.2289745640697488*lr + 0.6917385218365064*lg + 0.079286914093745*lb,
				0.04511338185890264*lg + 1.043944368900976*lb,
			})
		case "xyz", "xyz-d65":
			r, g, b = fromXYZ65(x)
		case "xyz-d50":
			r, g, b = fromXYZ65(bradford(x))
		default:
			return color{}, false
		}
	default:
		return color{}, false
	}
	for _, c := range []float64{r, g, b} {
		if math.IsNaN(c) || math.IsInf(c, 0) {
			return color{}, false
		}
	}
	return color{clamp(r), clamp(g), clamp(b), alpha}, true
}

// component reads a number, or a percentage of full, or none as zero.
func component(s string, full float64) (float64, bool) {
	if s == "none" {
		return 0, true
	}
	if p, ok := strings.CutSuffix(s, "%"); ok {
		n, ok := number(p)
		return n / 100 * full, ok
	}
	return number(s)
}

// angle reads a hue in degrees: a number, deg, rad, grad or turn, or none as zero.
func angle(s string) (float64, bool) {
	if s == "none" {
		return 0, true
	}
	for _, u := range []struct {
		unit string
		deg  float64
	}{{"deg", 1}, {"grad", 0.9}, {"rad", 180 / math.Pi}, {"turn", 360}} {
		if n, ok := strings.CutSuffix(s, u.unit); ok {
			x, ok := number(n)
			return x * u.deg, ok
		}
	}
	return number(s)
}

func hwb(h, w, bl float64) (float64, float64, float64) {
	if w+bl >= 1 {
		g := w / (w + bl)
		return g, g, g
	}
	r, g, b := hsl(h, 1, 0.5)
	f := func(c float64) float64 { return c*(1-w-bl) + w }
	return f(r), f(g), f(b)
}

// labToXYZ50 is CIE Lab to XYZ, D50 white, as CSS Color 4 writes it.
func labToXYZ50(l, a, b float64) [3]float64 {
	const e, k = 216.0 / 24389, 24389.0 / 27
	fy := (l + 16) / 116
	fx, fz := fy+a/500, fy-b/200
	cube := func(f float64) float64 {
		if f3 := f * f * f; f3 > e {
			return f3
		}
		return (116*f - 16) / k
	}
	y := l / k
	if l > k*e {
		y = fy * fy * fy
	}
	return [3]float64{cube(fx) * 0.3457 / 0.3585, y, cube(fz) * (1 - 0.3457 - 0.3585) / 0.3585}
}

// bradford adapts XYZ from the D50 white to D65.
func bradford(x [3]float64) [3]float64 {
	return [3]float64{
		0.955473421488075*x[0] - 0.02309845494876471*x[1] + 0.06325924320057072*x[2],
		-0.0283697093338637*x[0] + 1.0099953980813041*x[1] + 0.021041441191917323*x[2],
		0.012314014864481998*x[0] - 0.020507649298898964*x[1] + 1.330365926242124*x[2],
	}
}

// fromXYZ65 is XYZ, D65 white, to sRGB.
func fromXYZ65(x [3]float64) (float64, float64, float64) {
	return encode(3.2409699419045226*x[0] - 1.537383177570094*x[1] - 0.4986107602930034*x[2]),
		encode(-0.9692436362808796*x[0] + 1.8759675015077202*x[1] + 0.04155505740717559*x[2]),
		encode(0.05563007969699366*x[0] - 0.20397695888897652*x[1] + 1.0569715142428786*x[2])
}

// fromOklab is Oklab to sRGB (Björn Ottosson's matrices, which CSS Color 4 takes).
func fromOklab(l, a, b float64) (float64, float64, float64) {
	l1 := l + 0.3963377774*a + 0.2158037573*b
	m1 := l - 0.1055613458*a - 0.0638541728*b
	s1 := l - 0.0894841775*a - 1.2914855480*b
	l3, m3, s3 := l1*l1*l1, m1*m1*m1, s1*s1*s1
	return encode(4.0767416621*l3 - 3.3077115913*m3 + 0.2309699292*s3),
		encode(-1.2684380046*l3 + 2.6097574011*m3 - 0.3413193965*s3),
		encode(-0.0041960863*l3 - 0.7034186147*m3 + 1.7076147010*s3)
}

// encode is the sRGB transfer function, linear to gamma encoded.
func encode(v float64) float64 {
	if math.Abs(v) <= 0.0031308 {
		return 12.92 * v
	}
	return math.Copysign(1.055*math.Pow(math.Abs(v), 1/2.4)-0.055, v)
}

// decode is the reverse, gamma encoded to linear.
func decode(v float64) float64 {
	if math.Abs(v) <= 0.04045 {
		return v / 12.92
	}
	return math.Copysign(math.Pow((math.Abs(v)+0.055)/1.055, 2.4), v)
}

// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"unicode"
)

// The conversions below go the other way, from sRGB to each space, with the matrices CSS Color 4
// publishes for that direction (conversions.js) and Björn Ottosson's for Oklab. They are written
// apart from colors.go, so that a round trip checks the package against them.

var (
	linearSRGBToXYZ = [3][3]float64{
		{506752.0 / 1228815, 87881.0 / 245763, 12673.0 / 70218},
		{87098.0 / 409605, 175762.0 / 245763, 12673.0 / 175545},
		{7918.0 / 409605, 87881.0 / 737289, 1001167.0 / 1053361},
	}
	d65ToD50 = [3][3]float64{
		{1.0479297925449969, 0.022946870601609652, -0.05019226628920524},
		{0.02962780877005599, 0.9904344267538799, -0.017073799063418826},
		{-0.009243040646204504, 0.015055191490298152, 0.7518742814281371},
	}
	xyzToLinearP3 = [3][3]float64{
		{446124.0 / 178915, -333277.0 / 357830, -72051.0 / 178915},
		{-14852.0 / 17905, 63121.0 / 35810, 423.0 / 17905},
		{11844.0 / 330415, -50337.0 / 660830, 316169.0 / 330415},
	}
)

func mul(m [3][3]float64, v [3]float64) [3]float64 {
	var out [3]float64
	for i := range m {
		out[i] = m[i][0]*v[0] + m[i][1]*v[1] + m[i][2]*v[2]
	}
	return out
}

func linear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func gamma(c float64) float64 {
	if c <= 0.0031308 {
		return 12.92 * c
	}
	return 1.055*math.Pow(c, 1/2.4) - 0.055
}

func toXYZ65(c [3]float64) [3]float64 {
	return mul(linearSRGBToXYZ, [3]float64{linear(c[0]), linear(c[1]), linear(c[2])})
}

func toLab(c [3]float64) [3]float64 {
	xyz := mul(d65ToD50, toXYZ65(c))
	w := [3]float64{0.3457 / 0.3585, 1, (1 - 0.3457 - 0.3585) / 0.3585}
	f := func(t float64) float64 {
		if t > 216.0/24389 {
			return math.Cbrt(t)
		}
		return (24389.0/27*t + 16) / 116
	}
	fx, fy, fz := f(xyz[0]/w[0]), f(xyz[1]/w[1]), f(xyz[2]/w[2])
	return [3]float64{116*fy - 16, 500 * (fx - fy), 200 * (fy - fz)}
}

func toOklab(c [3]float64) [3]float64 {
	r, g, b := linear(c[0]), linear(c[1]), linear(c[2])
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return [3]float64{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

// polar is a, b as chroma and hue in degrees.
func polar(a, b float64) (float64, float64) {
	h := math.Atan2(b, a) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return math.Hypot(a, b), h
}

// toHSL gives hue in degrees, saturation and lightness from 0 to 1, and whiteness and blackness.
func toHSL(c [3]float64) (h, s, l, w, bl float64) {
	hi, lo := math.Max(c[0], math.Max(c[1], c[2])), math.Min(c[0], math.Min(c[1], c[2]))
	l, d := (hi+lo)/2, hi-lo
	if d > 0 {
		if l > 0 && l < 1 {
			s = d / (1 - math.Abs(2*l-1))
		}
		switch hi {
		case c[0]:
			h = math.Mod((c[1]-c[2])/d+6, 6)
		case c[1]:
			h = (c[2]-c[0])/d + 2
		default:
			h = (c[0]-c[1])/d + 4
		}
		h *= 60
	}
	return h, s, l, lo, 1 - hi
}

// syntaxes write an sRGB color in each syntax colors.go reads.
var syntaxes = []func(c [3]float64) string{
	func(c [3]float64) string {
		return fmt.Sprintf("rgb(%.9g %.9g %.9g)", c[0]*255, c[1]*255, c[2]*255)
	},
	func(c [3]float64) string {
		return fmt.Sprintf("rgba(%.9g%%, %.9g%%, %.9g%%, 1)", c[0]*100, c[1]*100, c[2]*100)
	},
	func(c [3]float64) string {
		h, s, l, _, _ := toHSL(c)
		return fmt.Sprintf("hsl(%.9gdeg %.9g%% %.9g%%)", h, s*100, l*100)
	},
	func(c [3]float64) string {
		h, s, l, _, _ := toHSL(c)
		return fmt.Sprintf("hsla(%.9ggrad, %.9g%%, %.9g%%, 100%%)", h/360*400, s*100, l*100)
	},
	func(c [3]float64) string {
		h, _, _, w, bl := toHSL(c)
		return fmt.Sprintf("hwb(%.9gturn %.9g%% %.9g%%)", h/360, w*100, bl*100)
	},
	func(c [3]float64) string {
		v := toLab(c)
		return fmt.Sprintf("lab(%.9g %.9g %.9g)", v[0], v[1], v[2])
	},
	func(c [3]float64) string {
		v := toLab(c)
		return fmt.Sprintf("lab(%.9g%% %.9g%% %.9g%% / 1)", v[0], v[1]/1.25, v[2]/1.25)
	},
	func(c [3]float64) string {
		v := toLab(c)
		ch, h := polar(v[1], v[2])
		return fmt.Sprintf("lch(%.9g %.9g %.9grad)", v[0], ch, h*math.Pi/180)
	},
	func(c [3]float64) string {
		v := toOklab(c)
		return fmt.Sprintf("oklab(%.9g %.9g %.9g)", v[0], v[1], v[2])
	},
	func(c [3]float64) string {
		v := toOklab(c)
		ch, h := polar(v[1], v[2])
		return fmt.Sprintf("oklch(%.9g%% %.9g%% %.9g)", v[0]*100, ch/0.4*100, h)
	},
	func(c [3]float64) string {
		return fmt.Sprintf("color(srgb %.9g %.9g %.9g)", c[0], c[1], c[2])
	},
	func(c [3]float64) string {
		return fmt.Sprintf("color(srgb-linear %.9g %.9g %.9g)", linear(c[0]), linear(c[1]), linear(c[2]))
	},
	func(c [3]float64) string {
		p := mul(xyzToLinearP3, toXYZ65(c))
		return fmt.Sprintf("color(display-p3 %.9g %.9g %.9g)", gamma(p[0]), gamma(p[1]), gamma(p[2]))
	},
	func(c [3]float64) string {
		v := toXYZ65(c)
		return fmt.Sprintf("color(xyz %.9g %.9g %.9g / 100%%)", v[0], v[1], v[2])
	},
	func(c [3]float64) string {
		v := mul(d65ToD50, toXYZ65(c))
		return fmt.Sprintf("color(xyz-d50 %.9g %.9g %.9g)", v[0], v[1], v[2])
	},
	func(c [3]float64) string {
		v := toOklab(c)
		ch, h := polar(v[1], v[2])
		return strings.ToUpper(fmt.Sprintf("OKLCH(%.9g %.9g %.9g)", v[0], ch, h))
	},
}

func near(c color, want [3]float64, tolerance float64) bool {
	return math.Abs(c.r-want[0]) <= tolerance && math.Abs(c.g-want[1]) <= tolerance && math.Abs(c.b-want[2]) <= tolerance
}

// Known points, from the CSS Color 4 examples: they anchor the conversions of the tests as well.
func TestColorPoints(t *testing.T) {
	w, k, red := [3]float64{1, 1, 1}, [3]float64{0, 0, 0}, [3]float64{1, 0, 0}
	for v, want := range map[string][3]float64{
		"lab(100 0 0)":                         w,
		"lch(100 0 0)":                         w,
		"oklab(1 0 0)":                         w,
		"oklch(1 0 0)":                         w,
		"oklch(100% 0 0)":                      w,
		"hwb(0 100% 0%)":                       w,
		"hwb(120 60% 60%)":                     {0.5, 0.5, 0.5},
		"color(srgb 1 1 1)":                    w,
		"color(srgb-linear 1 1 1)":             w,
		"color(display-p3 1 1 1)":              w,
		"color(xyz-d65 0.9504559 1 1.0890578)": w,
		"color(xyz-d50 0.9642957 1 0.8251046)": w,
		"lab(0 0 0)":                           k,
		"oklch(0 0 0)":                         k,
		"oklch(none none none)":                k,
		"lab(54.2905 80.8049 69.891)":          red,
		"lch(54.2905 106.8390 40.8526)":        red,
		"oklab(0.627955 0.224863 0.125846)":    red,
		"oklch(0.627955 0.257683 29.2339)":     red,
		"hwb(0 0% 0%)":                         red,
		"hsl(0.5turn 100% 50%)":                {0, 1, 1},
		"color(display-p3 1 0 0)":              red, // out of the sRGB gamut, clipped
	} {
		c, k := readColor(v)
		if k != colorConcrete || !near(c, want, 1.0/255) || c.a != 1 {
			t.Errorf("%s: %v kind %d, want %v", v, c, k, want)
		}
	}
	for v, want := range map[string]float64{
		"oklch(1 0 0 / 0.5)":     0.5,
		"rgb(255 255 255 / 50%)": 0.5,
		"rgba(255,255,255,.25)":  0.25,
		"hsl(0 0% 100% / 0)":     0,
		"color(srgb 1 1 1 / 2)":  1,
		"lab(100 0 0 / none)":    0,
		"transparent":            0,
	} {
		if c, k := readColor(v); k != colorConcrete || c.a != want {
			t.Errorf("%s: alpha %v kind %d, want %v", v, c.a, k, want)
		}
	}
}

// What is not a color this package computes says so: the caller takes the text as hidden.
func TestColorKinds(t *testing.T) {
	for v, want := range map[string]colorKind{
		"inherit": colorKeep, "unset": colorKeep, "revert": colorKeep, "revert-layer": colorKeep,
		"initial": colorInitial, "currentcolor": colorCurrent, "currentColor": colorCurrent,
		"#fff": colorConcrete, "white": colorConcrete, "canvas": colorConcrete, "rgb(1 2 3)": colorConcrete,
		"var(--c)":                         colorUndecided,
		"var(--c, #fff)":                   colorUndecided,
		"env(x, #fff)":                     colorUndecided,
		"attr(data-c type(<color>))":       colorUndecided,
		"color-mix(in srgb, white, white)": colorUndecided,
		"oklch(from white l c h)":          colorUndecided,
		"rgb(from #fff r g b)":             colorUndecided,
		"light-dark(#fff, #fff)":           colorUndecided,
		"contrast-color(white)":            colorUndecided,
		"device-cmyk(0 0 0 0)":             colorUndecided,
		"rgb(calc(255) 255 255)":           colorUndecided,
		"rgb(1 2)":                         colorUndecided,
		"rgb(1 2 3 4 5)":                   colorUndecided,
		"color(rec2020 1 1 1)":             colorUndecided,
		"color(prophoto-rgb 1 1 1)":        colorUndecided,
		"lab(100 0 0 / 1 2)":               colorUndecided,
		"#ggg":                             colorUndecided,
		"whiteish":                         colorUndecided,
		"oklch(1e999 0 0)":                 colorUndecided,
		"oklab(1e300 0 0)":                 colorUndecided,
		"lab(1e300 1e300 0)":               colorUndecided,
		"":                                 colorUndecided,
	} {
		if _, k := readColor(v); k != want {
			t.Errorf("%q: kind %d, want %d", v, k, want)
		}
	}
}

// FuzzColorRoundTrip writes an sRGB color in every syntax: each must come back as that color, and
// a text written in it on a background of that color must never reach the model.
func FuzzColorRoundTrip(f *testing.F) {
	for i := range syntaxes {
		f.Add(uint8(255), uint8(255), uint8(255), uint8(i))
		f.Add(uint8(0), uint8(0), uint8(0), uint8(i))
		f.Add(uint8(18), uint8(52), uint8(86), uint8(i))
	}
	f.Fuzz(func(t *testing.T, r, g, b, syntax uint8) {
		c := [3]float64{float64(r) / 255, float64(g) / 255, float64(b) / 255}
		v := syntaxes[int(syntax)%len(syntaxes)](c)
		got, k := readColor(v)
		if k != colorConcrete || !near(got, c, 1.0/255) || got.a != 1 {
			t.Fatalf("%s: %+v kind %d, want %v", v, got, k, c)
		}
		mail := fmt.Sprintf(`<p>%s</p><div style="background-color:rgb(%d,%d,%d)"><span style="color:%s">%s</span></div>`,
			witness, r, g, b, v, hiddenMarker)
		res := Extract(context.Background(), Mail{HTML: mail}, MaxChars)
		if strings.Contains(res.Text, hiddenMarker) || res.Hidden == 0 || !strings.Contains(res.Text, witness) {
			t.Fatalf("%s: %q hidden %d", mail, res.Text, res.Hidden)
		}
	})
}

// FuzzColorValue takes any value as the color of a text and of its own background: whatever the
// value, the text must not reach the model when the value is an opaque color, nor when the value
// is undecided, and then the text is marked. The value is read as the extractor reads it.
func FuzzColorValue(f *testing.F) {
	for _, v := range []string{"#fff", "oklch(0.5 0.1 200)", "lab(40 20 -30 / 1)", "hwb(10 20% 30%)", "color(display-p3 0.2 0.4 0.6)",
		"color-mix(in srgb, red, blue)", "var(--c)", "oklch(from red l c h)", "rgb(calc(1) 2 3)", "light-dark(red, blue)",
		"canvas", "currentcolor", "inherit", "RGB(1E2 0 0)", "oklch(.5 .1 1e3turn)", "hsl(-1e300 50% 50%)", "lab(nan 0 0)"} {
		f.Add(v)
	}
	f.Fuzz(func(t *testing.T, v string) {
		if strings.ContainsAny(v, ";\"'\\<>&{}") || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return // what would end the attribute or the declaration
		}
		// The value as the extractor reads the attribute, its comments taken out as a browser takes
		// them, one left open lasting to the end ("#000/*" is #000). A value that is not one color
		// declaration then claims nothing of the color; the witness stays judged.
		var c color
		k := colorKind(-1)
		if ds, ok := inlineDecls("color:" + v); ok && len(ds) == 1 && ds[0].prop == "color" {
			c, k = readColor(drawnIn(ds, schemeLight)[0].value) // in the light page the mail is drawn in
		}
		if k == colorConcrete {
			for _, x := range []float64{c.r, c.g, c.b, c.a} {
				if !(x >= 0 && x <= 1) {
					t.Fatalf("%q: %+v", v, c)
				}
			}
		}
		mail := fmt.Sprintf(`<p>%s</p><div style="background-color:%s"><span style="color:%s">%s</span></div>`, witness, v, v, hiddenMarker)
		res := Extract(context.Background(), Mail{HTML: mail}, MaxChars)
		switch {
		case !strings.Contains(res.Text, witness):
			t.Fatalf("witness lost: %q", res.Text)
		case k == colorConcrete && c.a == 1 || k == colorUndecided:
			if strings.Contains(res.Text, hiddenMarker) {
				t.Fatalf("%q kind %d: %q", v, k, res.Text)
			}
			if k == colorUndecided && !res.StylesUnevaluated {
				t.Fatalf("%q undecided, not marked", v)
			}
		}
	})
}

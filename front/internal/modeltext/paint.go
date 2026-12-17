// SPDX-License-Identifier: AGPL-3.0-or-later

package modeltext

import "math"

// paint is what may lie behind text: one color, or, under a gradient, any luminance of a span.
// What decides whether text shows is its contrast with what lies behind, and contrast is of
// luminances: a span stands for every color between its ends. image: an image may lie there, whose
// colors are not computed. It is a span of every luminance, or of those a layer over it leaves.
type paint struct {
	c      color   // the color, opaque, when the paint is one
	lo, hi float64 // the luminances it spans, under a gradient
	span   bool
	image  bool
}

// anyImage is what an image paints: any luminance. Text stands out of no part of it.
var anyImage = paint{span: true, lo: 0, hi: 1, image: true}

func (p paint) bounds() (lo, hi float64) {
	if p.span {
		return p.lo, p.hi
	}
	l := p.c.luminance()
	return l, l
}

// under is c laid over p. Over a span, the luminance of the result grows with that of what is
// under: the ends of the span give the ends of the result.
func (p paint) under(c color) paint {
	switch {
	case c.a >= 1:
		return paint{c: c}
	case !p.span:
		return paint{c: c.over(p.c)}
	}
	return paint{span: true, lo: c.over(gray(p.lo)).luminance(), hi: c.over(gray(p.hi)).luminance(), image: p.image}
}

// standsOut says whether text of color c stands out of the paint wherever it lies. Over a span,
// the contrast is lowest where the luminance is nearest the text's own: at an end, or where it is
// the same.
func (p paint) standsOut(c color) bool {
	if !p.span {
		return contrast(c.over(p.c), p.c) >= 1.5
	}
	for _, l := range []float64{p.lo, p.hi, math.Max(p.lo, math.Min(p.hi, c.luminance()))} {
		g := gray(l)
		if contrast(c.over(g), g) < 1.5 {
			return false
		}
	}
	return true
}

// gradientSamples is how many steps between two stops of a gradient are read. The luminance along
// the way may go below both ends: in sRGB, from red to green, it does.
const gradientSamples = 16

// maxStops bounds the stops of a gradient read, and maxLayers the layers of a background: its
// gradients and images, of all its declarations, with the insets of the box's shadows (style.go).
// Past them, the background is undecided.
const (
	maxStops  = 64
	maxLayers = 16
)

// shades are the colors a gradient shows: its stops and the colors between, mixed in sRGB as
// legacy colors are, and in Oklab as the others. They are read once for a declaration; laid over
// what is under, they give the span of the luminances the gradient shows.
type shades struct {
	colors []color
	opaque bool
	lo, hi float64         // the span, when all are opaque: what is under does not show through
	memo   map[paint]paint // the spans over what was under, for the elements a sheet's rule applies to
}

const maxShadeMemo = 64

func newShades(stops []color) *shades {
	s := &shades{opaque: true, lo: 1, hi: 0, memo: map[paint]paint{}}
	for i, c := range stops {
		s.colors = append(s.colors, c)
		if i > 0 {
			for k := 1; k < gradientSamples; k++ {
				t := float64(k) / gradientSamples
				s.colors = append(s.colors, mixSRGB(stops[i-1], c, t), mixOklab(stops[i-1], c, t))
			}
		}
	}
	for _, c := range s.colors {
		if c.a < 1 {
			s.opaque = false
			continue
		}
		l := c.luminance()
		s.lo, s.hi = math.Min(s.lo, l), math.Max(s.hi, l)
	}
	return s
}

// over is the gradient laid over a paint: the span of the luminances it shows. Where it does not
// reach, the paint under it shows: the caller keeps that one too.
func (s *shades) over(p paint) paint {
	if s.opaque {
		return paint{span: true, lo: s.lo, hi: s.hi}
	}
	if q, ok := s.memo[p]; ok {
		return q
	}
	unders := []color{p.c}
	if p.span {
		unders = []color{gray(p.lo), gray(p.hi)}
	}
	lo, hi := 1.0, 0.0
	for _, c := range s.colors {
		for _, u := range unders {
			l := c.over(u).luminance()
			lo, hi = math.Min(lo, l), math.Max(hi, l)
		}
	}
	q := paint{span: true, lo: lo, hi: hi, image: p.image}
	if len(s.memo) < maxShadeMemo {
		s.memo[p] = q
	}
	return q
}

// mixSRGB is the color at t between a and b, mixed in sRGB with premultiplied alpha.
func mixSRGB(a, b color, t float64) color {
	alpha := a.a + (b.a-a.a)*t
	if alpha <= 0 {
		return color{}
	}
	mix := func(x, y float64) float64 { return clamp((x*a.a + (y*b.a-x*a.a)*t) / alpha) }
	return color{mix(a.r, b.r), mix(a.g, b.g), mix(a.b, b.b), alpha}
}

// mixOklab is the color at t between a and b, mixed in Oklab with premultiplied alpha.
func mixOklab(a, b color, t float64) color {
	alpha := a.a + (b.a-a.a)*t
	if alpha <= 0 {
		return color{}
	}
	x, y := oklabOf(a), oklabOf(b)
	var m [3]float64
	for i := range m {
		m[i] = (x[i]*a.a + (y[i]*b.a-x[i]*a.a)*t) / alpha
	}
	r, g, bl := fromOklab(m[0], m[1], m[2])
	return color{clamp(r), clamp(g), clamp(bl), alpha}
}

// oklabOf is sRGB to Oklab (Björn Ottosson's matrices).
func oklabOf(c color) [3]float64 {
	r, g, b := decode(c.r), decode(c.g), decode(c.b)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return [3]float64{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}

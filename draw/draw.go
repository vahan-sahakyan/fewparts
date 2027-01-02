// Package draw makes a picture of a core.Chart, for a messenger that can't draw one itself. It is as wide as a phone,
// and white, because it gets forwarded and printed.
package draw

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"math"
	"slices"
	"strings"

	"github.com/vahan-sahakyan/fewparts/core"
)

// All sizes are in points of a phone, which has three pixels for each.
const (
	width = 360
	dense = 3
	edge  = 16
)

var (
	white  = ink(0xffffff)
	black  = ink(0x191919)
	gray   = ink(0x666666)
	line   = ink(0xe7e7e7)
	base   = ink(0xc2c2c2)
	track  = ink(0xcce3fd)
	wash   = ink(0xe9f2fc)
	below  = ink(0xec4647)
	series = []image.Image{ink(0x257de0), ink(0xf47230), ink(0x00b894), ink(0xf2a600)} // in an order that colorblind people can tell apart
)

// PNG draws it.
func PNG(c core.Chart) ([]byte, error) {
	c.Names, c.Rows = slices.Clone(c.Names), slices.Clone(c.Rows)
	texts := []*string{&c.Title, &c.Unit}
	for i := range c.Names {
		texts = append(texts, &c.Names[i])
	}
	for i := range c.Rows {
		texts = append(texts, &c.Rows[i].Label)
	}
	notes := strings.Split(c.Note, "\n")
	for i := range notes {
		texts = append(texts, &notes[i])
	}
	for _, t := range texts {
		var err error
		if *t, err = known(*t); err != nil {
			return nil, err
		}
	}
	c.Note = strings.Join(notes, "\n")
	if len(c.Rows) < 2 || len(c.Names) == 0 || len(c.Names) > len(series) {
		return nil, errors.New("draw: no chart has this form")
	}
	height := 0.0
	page(nil, c, &height) // to measure
	p := newPage(width, height)
	page(p, c, &height)
	var b bytes.Buffer
	err := png.Encode(&b, p.img)
	return b.Bytes(), err
}

// page draws from top to bottom, and says where it ends. Without a canvas it only measures.
func page(p *canvas, c core.Chart, end *float64) {
	y := 14.0
	for _, l := range wrap(c.Title, bold, 17, width-2*edge, 3) {
		y += 21
		p.text(l, edge, y-5, bold, 17, black)
	}
	under := c.Unit
	if len(c.Names) == 1 && c.Names[0] != "" && !strings.Contains(strings.ToLower(c.Title), strings.ToLower(c.Names[0])) {
		under = strings.Trim(c.Names[0]+", "+c.Unit, ", ")
	}
	if under != "" {
		y += 17
		p.text(fit(under, regular, 12, width-2*edge), edge, y-4, regular, 12, gray)
	}
	if len(c.Names) > 1 {
		y += 4
		x := float64(edge)
		for i, name := range c.Names {
			name = fit(name, regular, 12, width/2)
			w := 16 + measure(name, regular, 12) + 14
			if i == 0 || x+w > width-edge+14 {
				x, y = edge, y+18
			}
			p.round(x, y-13, 10, 10, 3, 3, series[i])
			p.text(name, x+15, y-4, regular, 12, gray)
			x += w
		}
	}
	y += 12
	if c.Line {
		y = lines(p, c, y)
	} else {
		y = bars(p, c, y)
	}
	if c.Note != "" {
		y += 6
		for line := range strings.Lines(c.Note) {
			for _, l := range wrap(line, regular, 11, width-2*edge, 10) {
				y += 15
				p.text(l, edge, y-4, regular, 11, gray)
			}
		}
	}
	*end = y + 14
}

// bars lie, because names are long and a phone is narrow. Every bar has its number, so there is no axis.
func bars(p *canvas, c core.Chart, y float64) float64 {
	thick, gap, apart := 16.0, 2.0, 10.0
	if len(c.Names) > 1 {
		thick = 12
	}
	lowest, highest, widest, names := 0.0, 0.0, 0.0, 0.0
	for _, r := range c.Rows {
		names = max(names, measure(r.Label, regular, 13))
		for _, v := range r.Values {
			lowest, highest = min(lowest, v), max(highest, v)
			widest = max(widest, measure(core.Number(v), regular, 12))
		}
	}
	share := c.Unit == "%" && lowest == 0 && highest <= 100 // then the whole is part of what it says
	if share {
		highest = 100
	}
	from, beside := float64(edge), names <= 0.34*width
	if beside {
		from += names + 10
	}
	to := width - edge - widest - 6
	zero := from
	if lowest < 0 {
		from += widest + 6
		zero = from + (to-from)*-lowest/(highest-lowest)
	}
	long := (to - from) / max(highest-lowest, 1e-300)
	top := y
	for _, r := range c.Rows {
		n := float64(len(r.Values))
		tall := n*thick + (n-1)*gap
		if !beside {
			y += 17
			p.text(fit(r.Label, regular, 13, width-2*edge), edge, y-4, regular, 13, black)
		} else {
			p.text(r.Label, edge, y+tall/2+4.5, regular, 13, black)
		}
		for i, v := range r.Values {
			value := core.Number(v)
			if share {
				p.round(zero, y, to-zero, thick, 0, 4, track)
			}
			paint, size := series[i], math.Abs(v)*long
			if size > 0 {
				size = max(size, 1) // something is never nothing
			}
			switch {
			case v < 0:
				if len(r.Values) == 1 {
					paint = below
				}
				p.round(zero-size, y, size, thick, 4, 0, paint)
				p.text(value, zero-size-6-measure(value, regular, 12), y+thick/2+4, regular, 12, gray)
			default:
				p.round(zero, y, size, thick, 0, 4, paint)
				x := zero + size
				if share {
					x = to
				}
				p.text(value, x+6, y+thick/2+4, regular, 12, gray)
			}
			y += thick + gap
		}
		y += apart - gap
		if !beside { // the names stand in between
			p.fill(rect(zero-0.5, y-apart-tall-1, 1, tall+2), base)
		}
	}
	y -= apart
	if beside {
		p.fill(rect(zero-0.5, top-4, 1, y-top+8), base)
	}
	return y
}

// lines have the numbers on the left, and the last one at its point.
func lines(p *canvas, c core.Chart, y float64) float64 {
	const tall = 190
	lowest, highest := math.Inf(1), math.Inf(-1)
	for _, r := range c.Rows {
		for _, v := range r.Values {
			lowest, highest = min(lowest, v), max(highest, v)
		}
	}
	ticks := steps(lowest, highest)
	lowest, highest = ticks[0], ticks[len(ticks)-1]
	left, right := 0.0, 0.0
	for _, t := range ticks {
		left = max(left, measure(short(t, highest), regular, 11))
	}
	last := c.Rows[len(c.Rows)-1]
	for _, v := range last.Values {
		right = max(right, measure(core.Number(v), bold, 12))
	}
	left += edge + 8
	right = width - edge - right - 10
	y += 6
	up := func(v float64) float64 { return y + tall*(highest-v)/(highest-lowest) }
	over := func(i int) float64 { return left + (right-left)*float64(i)/float64(len(c.Rows)-1) }
	for _, t := range ticks {
		paint := line
		if t == 0 || t == lowest {
			paint = base
		}
		p.fill(rect(left, up(t)-0.5, right-left, 1), paint)
		name := short(t, highest)
		p.text(name, left-8-measure(name, regular, 11), up(t)+4, regular, 11, gray)
	}
	if len(c.Names) == 1 && lowest == 0 {
		area := []point{{left, up(0)}}
		for i, r := range c.Rows {
			area = append(area, point{over(i), up(r.Values[0])})
		}
		p.fill(append(area, point{right, up(0)}), wash)
		p.fill(rect(left, up(0)-0.5, right-left, 1), base)
	}
	for s := range c.Names {
		for i := 1; i < len(c.Rows); i++ {
			p.stroke(over(i-1), up(c.Rows[i-1].Values[s]), over(i), up(c.Rows[i].Values[s]), 2, series[s])
		}
	}
	// A number at each end says nothing if it stands on another one. Then the axis has to do.
	crowded := false
	for a, v := range last.Values {
		p.dot(right, up(v), 6, white)
		p.dot(right, up(v), 4, series[a])
		for _, w := range last.Values[:a] {
			crowded = crowded || math.Abs(up(v)-up(w)) < 13
		}
	}
	for _, v := range last.Values {
		if !crowded {
			p.text(core.Number(v), right+10, up(v)+4, bold, 12, black)
		}
	}
	if len(c.Names) == 1 { // the highest one too, if it has room
		top := 0
		for i, r := range c.Rows {
			if r.Values[0] > c.Rows[top].Values[0] {
				top = i
			}
		}
		if text := core.Number(c.Rows[top].Values[0]); right-over(top) > 40 && c.Rows[top].Values[0] > last.Values[0] {
			half := measure(text, bold, 12) / 2
			p.dot(over(top), up(c.Rows[top].Values[0]), 6, white)
			p.dot(over(top), up(c.Rows[top].Values[0]), 4, series[0])
			p.text(text, max(over(top)-half, left+4), up(c.Rows[top].Values[0])-9, bold, 12, black)
		}
	}
	y += tall + 18
	// As many names as fit, with the same distance, and the last one in any case.
	widest := 0.0
	for _, r := range c.Rows {
		widest = max(widest, min(measure(r.Label, regular, 11), 90))
	}
	n := len(c.Rows) - 1
	every := 1
	for every < n && float64(every)*(right-left)/float64(n) < widest+8 {
		every++
	}
	for i := n; i >= 0; i -= every {
		label := fit(c.Rows[i].Label, regular, 11, 90)
		w := measure(label, regular, 11)
		x := min(max(over(i)-w/2, edge), width-edge-w)
		p.text(label, x, y, regular, 11, gray)
	}
	return y + 4
}

// steps are round numbers around all values, from 0 if that doesn't flatten the line.
func steps(lowest, highest float64) (all []float64) {
	if lowest > 0 && lowest < highest*2/3 {
		lowest = 0
	}
	if highest < 0 && highest > lowest*2/3 {
		highest = 0
	}
	switch {
	case highest == 0 && lowest == 0:
		highest = 1
	case lowest == highest:
		lowest, highest = lowest-1, highest+1
	}
	rough := (highest - lowest) / 4
	step := math.Pow(10, math.Floor(math.Log10(rough)))
	for _, by := range []float64{1, 2, 5, 10} {
		if step*by >= rough*0.999 {
			step *= by
			break
		}
	}
	from, to := math.Floor(lowest/step+1e-9), math.Ceil(highest/step-1e-9)
	for i := from; i <= to; i++ {
		v := i * step
		if step < 1 { // 0.30000000000000004
			by := math.Pow10(int(math.Ceil(-math.Log10(step))))
			v = math.Round(v*by) / by
		}
		all = append(all, v)
	}
	return all
}

// short writes a step of an axis, and all of them in the same way.
func short(v, highest float64) string {
	for _, s := range []struct {
		from float64
		name string
	}{{1e9, "B"}, {1e6, "M"}, {1e4, "K"}} {
		if highest >= s.from && v != 0 {
			return core.Number(v/map[string]float64{"B": 1e9, "M": 1e6, "K": 1e3}[s.name]) + s.name
		}
	}
	return core.Number(v)
}

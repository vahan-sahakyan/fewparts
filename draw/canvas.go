package draw

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

func ink(rgb uint32) image.Image {
	return image.NewUniform(color.RGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), 255})
}

// The fonts are in the program, because a server has none. They have Latin, Greek and Cyrillic letters.
var regular, bold = parsed(goregular.TTF), parsed(gomedium.TTF)

func parsed(ttf []byte) *opentype.Font {
	f, err := opentype.Parse(ttf)
	if err != nil {
		panic(err) // it is part of the program
	}
	return f
}

func face(f *opentype.Font, size float64) font.Face {
	got, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size * dense, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		panic(err)
	}
	return got
}

// canvas takes points, and a nil one draws nothing.
type canvas struct{ img *image.RGBA }

type point struct{ x, y float64 }

func newPage(w, h float64) *canvas {
	img := image.NewRGBA(image.Rect(0, 0, int(w*dense), int(math.Ceil(h*dense))))
	draw.Draw(img, img.Bounds(), white, image.Point{}, draw.Src)
	return &canvas{img}
}

// fill paints the inside of a shape.
func (c *canvas) fill(shape []point, paint image.Image) {
	if c == nil || len(shape) < 3 {
		return
	}
	box := image.Rectangle{Min: image.Pt(math.MaxInt32, math.MaxInt32)}
	for _, p := range shape {
		box.Min.X, box.Min.Y = min(box.Min.X, int(math.Floor(p.x*dense))), min(box.Min.Y, int(math.Floor(p.y*dense)))
		box.Max.X, box.Max.Y = max(box.Max.X, int(math.Ceil(p.x*dense))), max(box.Max.Y, int(math.Ceil(p.y*dense)))
	}
	if box.Empty() {
		return
	}
	r := vector.NewRasterizer(box.Dx(), box.Dy()) // only as large as the shape, because many are small
	for i, p := range shape {
		x, y := float32(p.x*dense-float64(box.Min.X)), float32(p.y*dense-float64(box.Min.Y))
		if i == 0 {
			r.MoveTo(x, y)
		} else {
			r.LineTo(x, y)
		}
	}
	r.ClosePath()
	r.Draw(c.img, box, paint, image.Point{})
}

func rect(x, y, w, h float64) []point { return []point{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}} }

// round is a bar with round corners on its left or right end.
func (c *canvas) round(x, y, w, h, left, right float64, paint image.Image) {
	left, right = min(left, w, h/2), min(right, w, h/2)
	var shape []point
	corner := func(cx, cy, r, from float64) {
		for i := range 9 {
			a := (from + float64(i)/8) * math.Pi / 2
			shape = append(shape, point{cx + r*math.Cos(a), cy + r*math.Sin(a)})
		}
	}
	corner(x+w-right, y+h-right, right, 0)
	corner(x+left, y+h-left, left, 1)
	corner(x+left, y+left, left, 2)
	corner(x+w-right, y+right, right, 3)
	c.fill(shape, paint)
}

func (c *canvas) dot(x, y, r float64, paint image.Image) {
	var shape []point
	for i := range 40 {
		a := float64(i) * math.Pi / 20
		shape = append(shape, point{x + r*math.Cos(a), y + r*math.Sin(a)})
	}
	c.fill(shape, paint)
}

// stroke is a line with round ends.
func (c *canvas) stroke(x1, y1, x2, y2, thick float64, paint image.Image) {
	long := math.Hypot(x2-x1, y2-y1)
	if long > 0 {
		dx, dy := (x2-x1)/long*thick/2, (y2-y1)/long*thick/2
		c.fill([]point{{x1 - dy, y1 + dx}, {x2 - dy, y2 + dx}, {x2 + dy, y2 - dx}, {x1 + dy, y1 - dx}}, paint)
	}
	c.dot(x1, y1, thick/2, paint)
	c.dot(x2, y2, thick/2, paint)
}

func (c *canvas) text(text string, x, y float64, f *opentype.Font, size float64, paint image.Image) {
	if c == nil {
		return
	}
	d := font.Drawer{Dst: c.img, Src: paint, Face: face(f, size), Dot: fixed.Point26_6{X: fixed.Int26_6(x * dense * 64), Y: fixed.Int26_6(y * dense * 64)}}
	d.DrawString(text)
}

func measure(text string, f *opentype.Font, size float64) float64 {
	return float64(font.MeasureString(face(f, size), text)) / 64 / dense
}

// fit leaves out the middle of a text that is too long, because paths differ at the end.
func fit(text string, f *opentype.Font, size, most float64) string {
	all := []rune(text)
	for keep := len(all); keep > 1 && measure(text, f, size) > most; keep-- {
		text = string(all[:keep/2]) + "…" + string(all[len(all)-(keep-keep/2):])
	}
	return text
}

// wrap breaks a text between words.
func wrap(text string, f *opentype.Font, size, most float64, lines int) (all []string) {
	for _, w := range strings.Fields(text) {
		if n := len(all); n > 0 && (n == lines || measure(all[n-1]+" "+w, f, size) <= most) {
			all[n-1] += " " + w
		} else {
			all = append(all, w)
		}
	}
	for i := range all {
		all[i] = fit(all[i], f, size, most)
	}
	return all
}

// known leaves out signs that the font doesn't have, like emoji. Without a letter, a word is another one, so that is an
// error.
func known(text string) (string, error) {
	var err error
	text = strings.Map(func(r rune) rune {
		if i, wrong := regular.GlyphIndex(nil, r); wrong == nil && i != 0 {
			return r
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			err = fmt.Errorf("draw: the font has no %q", r)
		}
		return -1
	}, text)
	return strings.TrimSpace(text), err
}

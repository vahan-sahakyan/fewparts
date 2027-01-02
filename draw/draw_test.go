package draw

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/vahan-sahakyan/fewparts/core"
)

func rows(labels []string, values ...[]float64) (all []core.Row) {
	for i, l := range labels {
		r := core.Row{Label: l}
		for _, v := range values {
			r.Values = append(r.Values, v[i])
		}
		all = append(all, r)
	}
	return all
}

var days = []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}

var charts = map[string]core.Chart{
	"bars":     {Title: "What is big on the media server", Unit: "GB", Names: []string{"size"}, Rows: rows([]string{"films", "photos", "backups", "music", "books", "logs"}, []float64{412, 188.4, 96.2, 41, 3.1, 0.4})},
	"long":     {Title: "Largest folders", Unit: "MB", Names: []string{"size"}, Rows: rows([]string{"/srv/media/photos/2026/summer-in-the-mountains/raw", "/srv/media/films", "/var/lib/postgresql/16/main"}, []float64{1284, 960, 72})},
	"share":    {Title: "How full the disks are", Unit: "%", Names: []string{"used"}, Rows: rows([]string{"/", "/home", "/srv/media"}, []float64{54, 31, 92})},
	"groups":   {Title: "Power by month", Unit: "kWh", Names: []string{"2025", "2026"}, Rows: rows([]string{"September", "October", "November", "December"}, []float64{182, 201, 240, 288}, []float64{171, 188, 262, 251})},
	"below":    {Title: "Change since last month", Unit: "GB", Names: []string{""}, Rows: rows([]string{"photos", "films", "backups", "logs"}, []float64{12.5, 0, -30.1, -2})},
	"line":     {Title: "Steps in a week", Names: []string{"steps"}, Line: true, Rows: rows(days, []float64{6120, 8450, 7010, 11240, 9300, 4200, 5180})},
	"lines":    {Title: "Temperature of the processor and the disk over a week in December", Unit: "°C", Names: []string{"processor", "disk"}, Line: true, Rows: rows(days, []float64{61, 58, 63, 66, 59, 57, 60}, []float64{41, 40, 42, 44, 41, 40, 41})},
	"crowded":  {Title: "Nearly the same", Names: []string{"a", "b", "c", "d"}, Line: true, Rows: rows([]string{"2026-12-28", "2026-12-29", "2026-12-30"}, []float64{50, 51, 52}, []float64{50, 52, 52}, []float64{49, 50, 51}, []float64{20, 22, 25})},
	"flat":     {Title: "Nothing happens", Names: []string{""}, Line: true, Rows: rows(days, []float64{0, 0, 0, 0, 0, 0, 0})},
	"nothing":  {Title: "Nothing at all", Names: []string{""}, Rows: rows(days, []float64{0, 0, 0, 0, 0, 0, 0})},
	"miles":    {Title: "Mileage", Unit: "km", Names: []string{""}, Rows: rows([]string{"1", "2", "3"}, []float64{76000, 93342, 69202}), Note: "Highest: 2 (93,342 km). Lowest: 3 (69,202 km).\nConverted from miles: 58,000 mi = 93,342 km, 43,000 mi = 69,202 km."},
	"millions": {Title: "Запросы по месяцам 📈", Names: []string{""}, Line: true, Rows: rows([]string{"Oct", "Nov", "Dec"}, []float64{1200000, 2450000, 1900000})},
}

// Everybody has to look at a picture themselves: CHARTS=/tmp/charts go test ./draw puts them there.
func TestPNG(t *testing.T) {
	for name, c := range charts {
		picture, err := PNG(c)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		img, err := png.Decode(bytes.NewReader(picture))
		if err != nil {
			t.Fatal(err)
		}
		size := img.Bounds().Size()
		if size.X != width*dense || size.Y > 20*size.X || len(picture) > 1<<20 { // what Telegram takes as a photo
			t.Errorf("%s: %v with %d bytes", name, size, len(picture))
		}
		for x := range size.X { // nothing may stand over the edge
			for _, y := range []int{0, size.Y - 1} {
				if r, g, b, _ := img.At(x, y).RGBA(); r+g+b != 3*0xffff {
					t.Fatalf("%s: something is cut off at %d, %d", name, x, y)
				}
			}
		}
		for y := range size.Y {
			for _, x := range []int{0, size.X - 1} {
				if r, g, b, _ := img.At(x, y).RGBA(); r+g+b != 3*0xffff {
					t.Fatalf("%s: something is cut off at %d, %d", name, x, y)
				}
			}
		}
		if dir := os.Getenv("CHARTS"); dir != "" {
			if err := os.WriteFile(filepath.Join(dir, name+".png"), picture, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := PNG(core.Chart{Title: "Քայլեր", Names: []string{""}, Rows: rows(days, []float64{1, 2, 3, 4, 5, 6, 7})}); err == nil {
		t.Error("letters without a picture: want an error, so that the words come")
	}
	if _, err := PNG(core.Chart{}); err == nil {
		t.Error("no data: want an error")
	}
}

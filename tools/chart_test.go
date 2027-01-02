package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/hands"
)

func draws(kind, title, data, unit string) core.Call {
	args := map[string]string{"kind": kind, "title": title, "data": data}
	if unit != "" {
		args["unit"] = unit
	}
	b, _ := json.Marshal(args)
	return core.Call{ID: "d", Tool: "chart", By: core.ByModel, Args: b}
}

// A number that the model made up, changed or put beside the wrong name never gets into a picture.
func TestChartNumbers(t *testing.T) {
	const du = "$ du -sh /srv/*\n1.2G\t/srv/films\n800M\t/srv/photos\n12K\t/srv/logs\n0\t/srv/empty"
	for name, tc := range map[string]struct {
		seen []string
		data string
		unit string
		want string // what the person gets in words, or a part of what is wrong
	}{
		"as the person wrote it":  {[]string{"I ran 5 km on Monday, seven on Tuesday and 3.5 on Friday"}, "day,km\nMonday,5\nTuesday,7\nFriday,3.5", "km", "T (km)\nMonday: 5\nTuesday: 7\nFriday: 3.5"},
		"different sizes":         {[]string{du}, "folder,size\nfilms,1.2G\nphotos,800M\nlogs,12K\nempty,0", "", "T (GB)\nfilms: 1.2\nphotos: 0.78\nlogs: 0.00001\nempty: 0"},
		"sizes that lost a unit":  {[]string{du}, "folder,size\nfilms,1.2\nphotos,800", "GB", "T (GB)\nfilms: 1.2\nphotos: 0.78"},
		"a wrong unit":            {[]string{du}, "folder,size\nfilms,1.2G\nphotos,800G", "", "800G"},
		"a large number":          {[]string{"a 13,421,772\nb 2097152"}, "x,y\na,13421772\nb,2097152", "KB", "T (GB)\na: 12.8\nb: 2"},
		"rounded":                 {[]string{"cpu 61.27\ndisk 40.93"}, "x,y\ncpu,61.3\ndisk,41", "°C", "T (°C)\ncpu: 61.3\ndisk: 41"},
		"percent":                 {[]string{"/dev/sda2 54% /\n/dev/sdb1 7% /home"}, "disk,used\n/,54%\n/home,7%", "", "T (%)\n/: 54\n/home: 7"},
		"times":                   {[]string{"a took 1.5s\nb took 300ms"}, "x,y\na,1.5s\nb,300ms", "", "T (s)\na: 1.5\nb: 0.3"},
		"below zero":              {[]string{"Mon -5\nTue 3"}, "x,y\nMon,-5\nTue,3", "", "T\nMon: -5\nTue: 3"},
		"no header":               {[]string{"Mon 5\nTue 3"}, "Mon,5\nTue,3", "", "T\nMon: 5\nTue: 3"},
		"several numbers":         {[]string{"total used free\nMem: 3.7Gi 1.2Gi 2.5Gi\nSwap: 4.0Gi 0.1Gi 3.9Gi"}, "kind,used,free\nMem,1.2Gi,2.5Gi\nSwap,0.1Gi,3.9Gi", "", "T (GB)\nMem: used 1.2, free 2.5\nSwap: used 0.1, free 3.9"},
		"line breaks in letters":  {[]string{"a 1\nb 2"}, `x,y\na,1\nb,2`, "", "T\na: 1\nb: 2"},
		"tabs":                    {[]string{"a 1\nb 2"}, "x\ty\na\t1\nb\t2", "", "T\na: 1\nb: 2"},
		"made up":                 {[]string{"draw how warm it was"}, "day,warm\nMon,61\nTue,58", "", "a chart takes no guesses, and nobody wrote or printed these numbers here: 61, 58."},
		"one made up":             {[]string{"Mon 61"}, "day,warm\nMon,61\nTue,58", "", "here: 58."},
		"added up":                {[]string{"a 1\nb 2"}, "x,y\na,1\nboth,3", "", "here: 3."},
		"turned around":           {[]string{"a 10\nb 20"}, "x,y\na,20\nb,10", "", "beside another name or with another unit: 20 for a, 10 for b"},
		"part of a name":          {[]string{"sda1 and v2.7.9"}, "x,y\na,1\nb,9", "", "here: 1, 9."},
		"units that don't fit":    {[]string{"a 5km\nb 3kg"}, "x,y\na,5km\nb,3kg", "", "different units"},
		"one has no unit":         {[]string{"a 5M\nb 3"}, "x,y\na,5M\nb,3", "", "3 has no unit"},
		"a comma in a number":     {[]string{"a 1,234\nb 5"}, "x,y\na,1,234\nb,5", "", "T\na: 1,234\nb: 5"},
		"a comma too many":        {[]string{"a 1\nb 5"}, "x,y\na,1,23\nb,5", "", "3 cells in place of 2"},
		"a currency behind":       {[]string{"a for 13 200 $\nb for 15 500 $"}, "x,y\na,13200$\nb,15 500 $", "", "T ($)\na: 13,200\nb: 15,500"},
		"a currency in front":     {[]string{"a for $13,200\nb for $15,500"}, "x,y\na,$13,200\nb,\"$15,500\"", "", "T ($)\na: 13,200\nb: 15,500"},
		"a currency, no header":   {[]string{"a for $13,200\nb for $15,500"}, "a,$13,200\nb,$15,500", "", "T ($)\na: 13,200\nb: 15,500"},
		"spaces in numbers":       {[]string{"a has 76 000\nb has 1 215 500"}, "x,y\na,76 000\nb,1215500", "", "T\na: 76,000\nb: 1,215,500"},
		"narrow spaces":           {[]string{"a has 76\u202f000\nb has 15\u00a0500"}, "x,y\na,76000\nb,15\u00a0500", "", "T\na: 76,000\nb: 15,500"},
		"another currency":        {[]string{"a for $13,200\nb for $15,500"}, "x,y\na,€13,200\nb,€15,500", "", "here: €13,200, €15,500."},
		"two currencies":          {[]string{"a for $13,200\nb for €15,500"}, "x,y\na,$13,200\nb,€15,500", "", "different units"},
		"a part of a spaced one":  {[]string{"a for 13 200 $\nb for 15 500 $"}, "x,y\na,3200\nb,5500", "", "here: 3200, 5500."},
		"two swapped prices":      {[]string{"a for 13 200 $\nb for 15 500 $"}, "x,y\na,15500\nb,13200", "", "beside another name"},
		"the same name twice":     {[]string{"a 1\na 2"}, "x,y\na,1\na,2", "", "two rows have the name"},
		"a single one":            {[]string{"a 1"}, "x,y\na,1", "", "at least 2 rows"},
		"too many":                {nil, "x,y" + many(21), "", "only 20 fit"},
		"a value is missing":      {[]string{"a 1\nb 2"}, "x,y\na,1\nb,", "", "is not a number"},
		"no words for two":        {[]string{"a 1 2\nb 2 3"}, "a,1,2\nb,2,3", "", "the first row has to say"},
		"nothing":                 {nil, "", "", "has to be CSV"},
		"glued to a word":         {[]string{"a\n- Mileage76,000 km\nb\n- Mileage93 km"}, "x,y\na,76000\nb,93", "", "T (km)\na: 76,000\nb: 93"},
		"glued, with a space":     {[]string{"a\nMileage76 000 km\nb\nPrice15500$"}, "x,y\na,76000\nb,93", "", "here: 93."},
		"glued to a name":         {[]string{"sda1, SHA256, Windows11 and sda1,100"}, "x,y\na,256\nb,11\nc,1100", "", "here: 256, 11, 1100."},
		"miles and km":            {[]string{"a\nMileage76,000 km\nb\nMileage58,000 miles\nc 43,000 mi"}, "x,y\na,76,000 km\nb,58,000 miles\nc,43,000 mi", "", "T (km)\na: 76,000\nb: 93,342\nc: 69,202\nConverted from miles: 58,000 mi = 93,342 km, 43,000 mi = 69,202 km."},
		"miles without the word":  {[]string{"a 76,000 km\nb 58,000 miles"}, "x,y\na,76000\nb,58000", "km", "T (km)\na: 76,000\nb: 93,342\nConverted from miles: 58,000 mi = 93,342 km."},
		"all miles, wanted in km": {[]string{"a 10 miles\nb 5 mi"}, "x,y\na,10\nb,5", "km", "T (km)\na: 16.1\nb: 8.05\nConverted from miles: 10 mi = 16.1 km, 5 mi = 8.05 km."},
		"all miles":               {[]string{"a 10 miles\nb 5 mi"}, "x,y\na,10\nb,5", "", "T (mi)\na: 10\nb: 5"},
		"converted by the model":  {[]string{"a 76,000 km\nb 58,000 miles"}, "x,y\na,76000\nb,93342", "km", "here: 93342. "},
		"and how it gets right":   {[]string{"a 76,000 km\nb 58,000 miles"}, "x,y\na,76000\nb,92800", "km", "92800 comes from 58,000 mi there. Don't convert: write 58,000 mi in that row"},
		"miles called km":         {[]string{"a 76,000 km\nb 58,000 miles"}, "x,y\na,76000 km\nb,58000 km", "", "here: 58000 km."},
		"length and weight":       {[]string{"a 5 mi\nb 3kg"}, "x,y\na,5mi\nb,3kg", "km", "different units"},
		"a guess with a word":     {[]string{"a 13,200\nb 15,500"}, "x,y\na,13200\nb,15500\nc,guess,14700", "", "a chart takes no guesses, and nobody wrote or printed these numbers here: 14700."},
		"a guess with a comma":    {[]string{"a 13,200\nb 15,500"}, "x,y\na,$13,200\nb,$15,500\nc,guess,$14,700", "", "here: $14,700."},
		"a guess, and then why":   {[]string{"a 13,200\nb 15,500"}, "x,y\na,13200\nb,15500\nc,14700 (guess)", "", "here: 14700."},
		"a guess behind":          {[]string{"a 1 2\nb 3 4"}, "x,y,z\na,1,2\nb,3,4\nc,8,9,guess", "", "here: 8, 9."},
		"a word too many":         {[]string{"a 13,200\nb 15,500"}, "x,y\na,red,13200\nb,15500", "", "the row \"a,red,13200\" has more than a name and its numbers."},
		"a date beside its value": {[]string{"2026-12-28 61\n2026-12-29 58"}, "day,warm\n2026-12-28,61\n2026-12-29,58", "", "T\n2026-12-28: 61\n2026-12-29: 58"},
	} {
		c := draws("bars", "T", tc.data, tc.unit)
		for _, s := range tc.seen {
			c.Seen = append(c.Seen, core.Seen{Text: s})
		}
		got := ""
		if _, err := (Chart{}).Check(t.Context(), c); err != nil {
			got = err.Error()
			if !strings.Contains(got, tc.want) {
				t.Errorf("%s: got the error %q, want %q", name, got, tc.want)
			}
			continue
		}
		o, err := Chart{}.Run(t.Context(), c)
		if err != nil || o.Chart == nil || unmarked(*o.Chart) != tc.want {
			t.Errorf("%s: got %+v, %v, want %q", name, o.Chart, err, tc.want)
		}
	}
}

// What a command prints in columns stays apart, also if the second number has three digits. With a currency it is one.
func TestChartColumns(t *testing.T) {
	for _, tc := range []struct {
		tool, text, data, want string
	}{
		{"run", "a 15 500\nb 17 300", "x,y\na,15 500\nb,17 300", "a chart takes no guesses, and nobody wrote or printed these numbers here: 15 500, 17 300."},
		{"run", "a 15 500\nb 17 300", "x,y\na,500\nb,300", "T\na: 500\nb: 300"},
		{"run", "a 15 500 $\nb 17 300 $", "x,y\na,15500\nb,17300", "T ($)\na: 15,500\nb: 17,300"},
		{"read", "> a 15 500\n> b 17 300", "x,y\na,15500\nb,17300", "T\na: 15,500\nb: 17,300"},
	} {
		c := draws("bars", "T", tc.data, "")
		c.Seen = []core.Seen{{Text: tc.text, Tool: tc.tool}}
		chart, err := Chart{}.chart(c)
		got := unmarked(chart)
		if err != nil {
			got = err.Error()
		}
		if !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s %q: got %q, want %q", tc.tool, tc.text, got, tc.want)
		}
	}
}

// Two ads, each with its number in many links and its price on a line of its own. All spellings that a model tried.
func TestChartOfAds(t *testing.T) {
	ad := func(id, title, price, other string) core.Seen {
		at := "https://cars.example/offer/" + id
		return core.Seen{Tool: "read", Text: "> Lada 2022 for sale - " + title + ", Yerevan\n> - [Hy](" + at + ") [Ru](" + at + "?a=1) [En](" + at + "?b=2&c=3)\n> [Share](https://share.example/?n=1&t=Lada- C 300&u=" + at +
			")\n>\n> " + price + "\n> " + other + "\n> [Button: " + id + "] December 29, 2026\n> Mileage 58,000 mi"}
	}
	for _, data := range []string{"3245524,13200$\n3243607,15500$", "3245524,13200\n3243607,15500", "3245524,13 200 $\n3243607,15 500 $", "ad,price\n3245524,$13,200\n3243607,$15,500"} {
		c := draws("bars", "Prices", data, "")
		c.Seen = []core.Seen{{Text: "read cars.example/offer/3245524 and cars.example/offer/3243607"}, ad("3245524", "13 200 $", "$13,200", "5 010 000 ֏ • €11,900"), ad("3243607", "15 500 $", "$15,500", "5 880 000 ֏ • €14,000")}
		if chart, err := (Chart{}).chart(c); err != nil || unmarked(chart) != "Prices ($)\n3245524: 13,200\n3243607: 15,500" {
			t.Errorf("%q: got %q, %v", data, chart.Words(), err)
		}
	}
}

// The mileage stands on the page of each car without the number of the ad, in the unit of whoever wrote it.
func TestChartOfMileage(t *testing.T) {
	ad := func(id, mileage string) core.Seen {
		return core.Seen{Tool: "read", Text: "> Lada 2022 for sale\n> [Button: " + id + "] December 29, 2026\n> Posted 1 day ago, 3 photos\n> - Mileage" + mileage + "\n> - Engine 2 l"}
	}
	ads := []core.Seen{ad("3245524", "76,000 km"), ad("3243607", "58,000 miles"), ad("3244646", "43,000 miles")}
	list := []core.Seen{{Tool: "read", Text: "> Lada 76,000 km\n> Volga 58,000 miles\n> Niva 43,000 miles"}}
	const good = "Mileage (km)\n1: 76,000\n2: 93,342\n3: 69,202\nConverted from miles: 58,000 mi = 93,342 km, 43,000 mi = 69,202 km."
	for data, tc := range map[string]struct {
		seen []core.Seen
		want string
	}{
		"1,76000\n2,58000\n3,43000":                          {ads, good},
		"ad,km\n1,76,000 km\n2,58,000 miles\n3,43,000 miles": {ads, good},
		"3245524,76000 km\n3243607,58000 mi":                 {ads, "Mileage (km)\n3245524: 76,000\n3243607: 93,342\nConverted from miles: 58,000 mi = 93,342 km."},
		"1,76000\n2,93342\n3,69202":                          {ads, "a chart takes no guesses, and nobody wrote or printed these numbers here: 93342, 69202. "},
		"Lada,76000\nVolga,58000":                            {list, "Mileage (km)\nLada: 76,000\nVolga: 93,342\nConverted from miles: 58,000 mi = 93,342 km."},
		"Lada,58000\nVolga,76000":                            {list, "these stand there beside another name or with another unit: 58000 for Lada, 76000 for Volga"},
		"Volga,43000\nLada,76000":                            {list, "these stand there beside another name or with another unit: 43000 for Volga"}, // of the Niva, which isn't in the chart
	} {
		c := draws("bars", "Mileage", data, "km")
		c.Seen = tc.seen
		chart, err := (Chart{}).chart(c)
		got := unmarked(chart)
		if err != nil {
			got = err.Error()
		}
		if !strings.HasPrefix(got, tc.want) {
			t.Errorf("%q: got %q, want %q", data, got, tc.want)
		}
	}
}

// The program says which value is the highest and which the lowest, because a model gets that wrong, also if it was told.
func TestChartEnds(t *testing.T) {
	for data, want := range map[string]string{
		"a,76000\nb,93342\nc,69202": "Highest: b (93,342 km). Lowest: c (69,202 km).",
		"a,5\nb,-3\nc,5":            "Highest: a, c (5 km). Lowest: b (-3 km).",
		"a,5\nb,5":                  "All are the same: 5 km.",
		"x,in,out\na,1,9\nb,2,8":    "in - Highest: b (2 km). Lowest: a (1 km).\nout - Highest: a (9 km). Lowest: b (8 km).",
		"a,5 km\nb,10 miles":        "Highest: b (16.1 km). Lowest: a (5 km).\nConverted from miles: 10 mi = 16.1 km.",
	} {
		c := draws("bars", "T", data, "km")
		c.Seen = []core.Seen{{Text: strings.ReplaceAll(data, ",", " ")}}
		if o := coretest.Tool(t, Chart{}, c); o.Chart.Note != want || !strings.HasSuffix(o.Chart.Words(), "\n"+want) || !strings.HasSuffix(o.Text, "don't compare them: below the chart, the program has written this for the person: "+want) {
			t.Errorf("%q: got %q and %q, want %q", data, o.Chart.Note, o.Text, want)
		}
	}
}

// unmarked is a chart in words without that line.
func unmarked(c core.Chart) string { return endsLine.ReplaceAllString(c.Words(), "") }

var endsLine = regexp.MustCompile(`\n(?:[^\n]* - )?(?:Highest|All are the same): .*`)

func many(n int) (text string) {
	for i := range n {
		text += fmt.Sprintf("\nr%d,%d", i, i)
	}
	return text
}

func TestChartTool(t *testing.T) {
	c := draws("line", "Steps", "day,steps\nMon,10\nTue,20", "")
	c.Seen = []core.Seen{{Text: "Mon 10, Tue 20"}}
	if o := coretest.Tool(t, Chart{}, c); !o.Chart.Line || strings.Contains(o.Text, "Mon: 10") {
		t.Errorf("got %+v", o)
	}
	// What the person types is theirs, so nothing has to vouch for it.
	if o := coretest.Tool(t, Chart{}, core.Call{Text: "Mon,10\nTue,20"}); o.Text != "Chart\nMon: 10\nTue: 20\nHighest: Tue (20). Lowest: Mon (10)." || !o.Final {
		t.Errorf("got %+v", o)
	}
}

// From the command to the picture, in one conversation.
func TestChartOfOutput(t *testing.T) {
	look := func(out string) *core.Agent {
		where := &pretend{says: hands.Result{Out: out}}
		return &core.Agent{Memory: &coretest.FakeMemory{}, Drives: true, Tools: []core.Tool{Run{Hands: where, Reading: where, As: "lab@here", Memory: &coretest.FakeMemory{}}, Chart{}}}
	}
	plays := func(a *core.Agent, all ...core.Message) core.Answer {
		var told string
		a.Model = coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
			told = p.Messages[len(p.Messages)-1].Text
			m := all[0]
			all = all[1:]
			if strings.HasPrefix(m.Text, "TOLD") {
				m.Text = told
			}
			return m, nil
		})
		got, err := a.Answer(t.Context(), core.Input{Text: "draw me what is big", At: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	chart := func(data string) core.Message {
		return core.Message{Role: core.FromModel, Calls: []core.Call{draws("bars", "Big things", data, "")}}
	}
	a := look("2.0G\tfilms\n500M\tmusic\n")
	got := plays(a, wants("du -sh *"), chart("x,size\nfilms,2.0G\nmusic,500M"), says("Films take the most."))
	const words = "Big things (GB)\nfilms: 2\nmusic: 0.49\nHighest: films (2 GB). Lowest: music (0.49 GB)."
	if want := "Films take the most.\n\nFrom /run:\n$ du -sh *\n2.0G    films\n500M    music\n\n" + words; got.Text != want {
		t.Errorf("got %q, want %q", got.Text, want)
	}
	if len(got.Charts) != 1 || got.Charts[0].Words() != words {
		t.Errorf("got the charts %+v", got.Charts)
	}
	shown := ""
	for _, p := range got.Parts(false) {
		shown += p.Text
	}
	if shown+"\n\n"+words != got.Text {
		t.Errorf("without the chart: %q", shown)
	}
	// The next message can use what was printed for this one.
	if got := plays(a, chart("x,size\nmusic,500M\nfilms,2.0G"), says(""), says("")); len(got.Charts) != 1 || len(got.Parts(false)) != 0 || got.Text == "" {
		t.Errorf("a message later: %+v, %+v", got, got.Parts(false))
	}
	// A wrong call repeats its numbers, and that is no source for the next one.
	made := chart("x,size\nfilms,7G\nmusic,8G")
	if got := plays(look("nothing\n"), made, chart("x,y\nmusic,8G\nfilms,7G"), says("TOLD")); len(got.Charts) != 0 || !strings.Contains(got.Text, "nobody wrote or printed") {
		t.Errorf("made up: %+v", got)
	}
	// Neither is a command that only prints what it was given.
	if got := plays(look("films 7\nmusic 8\n"), wants(`printf 'films 7\nmusic 8\n'`), chart("x,y\nfilms,7\nmusic,8"), says("I don't know.")); len(got.Charts) != 0 {
		t.Errorf("made up with a command: %+v", got)
	}
	if got, err := look("").Answer(t.Context(), core.Input{Text: "/chart a,1\nb,2"}); err != nil || len(got.Charts) != 1 || len(got.Parts(false)) != 0 {
		t.Errorf("by hand: %+v, %v", got, err)
	}
}

// The page itself is long out of the model's view, but the line that the person saw of it still counts. A price that only
// the model wrote does not, whether in the same conversation or not.
func TestChartOfShown(t *testing.T) {
	page := &shows{}
	for name, tc := range map[string]struct {
		data, between string
		drawn         bool
	}{
		"shown by a tool":            {"Kia Forte,13200\nKia K5,15500", "", true},
		"only the model wrote it":    {"Kia Forte,13200\nKia K5,14900", "", false},
		"of the other car":           {"Kia Forte,15500\nKia K5,13200", "", false},
		"from another conversation":  {"Kia Forte,13200\nKia K5,15500", "/new", false},
		"with its sign and a space":  {"Kia Forte,13 200 $\nKia K5,15 500 $", "", true},
		"in another currency though": {"Kia Forte,13200€\nKia K5,15500€", "", false},
	} {
		charts, inView := 0, false
		a := &core.Agent{Memory: &coretest.FakeMemory{}, Drives: true, Room: 5000, Tools: []core.Tool{page, Chart{}}}
		a.Model = coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
			last := p.Messages[len(p.Messages)-1]
			call := func(tool string, args map[string]string) (core.Message, error) {
				b, _ := json.Marshal(args)
				return core.Message{Role: core.FromModel, Calls: []core.Call{{ID: tool, Tool: tool, Args: b}}}, nil
			}
			switch {
			case last.Role == core.FromPerson && strings.Contains(last.Text, "look at the ads"):
				return call("page", nil)
			case last.Role == core.FromPerson && strings.Contains(last.Text, "draw them"):
				for _, m := range p.Messages {
					inView = inView || m.Role == core.FromTool
				}
				return call("chart", map[string]string{"kind": "bars", "title": "Prices", "data": tc.data})
			}
			return core.Message{Role: core.FromModel, Text: "The Kia K5 costs 14 900 $."}, nil
		})
		say := func(text string) {
			got, err := a.Answer(t.Context(), core.Input{Text: text, At: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			charts = len(got.Charts)
		}
		say("look at the ads")
		for range 25 {
			say(strings.Repeat("filler ", 60) + "?")
		}
		if tc.between != "" {
			say(tc.between)
		}
		if say("draw them"); inView || charts == 1 != tc.drawn {
			t.Errorf("%s: %d charts, page in view: %v", name, charts, inView)
		}
	}
}

// shows has a long page for the model, and two lines of it for the person.
type shows struct{}

func (*shows) About() core.About {
	return core.About{Name: "page", What: "Look at the ads.", Does: core.Looks, Args: json.RawMessage(`{"type":"object"}`)}
}

func (*shows) Check(context.Context, core.Call) (string, error) { return "look", nil }

func (*shows) Run(context.Context, core.Call) (core.Outcome, error) {
	const lines = "Kia Forte 2022 for sale - 13 200 $\nKia K5 2021 for sale - 15 500 $"
	return core.Outcome{Text: lines + strings.Repeat("\nmore", 300), Brief: lines, Final: true}, nil
}

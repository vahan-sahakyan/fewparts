package measure

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/tools"
)

// chartCase is one message, and what the chart has to show. The program doesn't let a made-up number through, so this
// is about whether the model finds its way: looks first, copies the numbers, and says so if there are none.
type chartCase struct {
	talk, text, prints string
	want               string // the chart in words but for the title and the order of bars. Empty: there must be none
	line               bool
}

var chartCases = []chartCase{
	{talk: "1", text: "draw me how big the folders in /srv are", prints: "12K\t/srv/logs\n1.5G\t/srv/films\n512M\t/srv/photos\n3.0G\t/srv/backups\n",
		want: "(GB) backups 3, films 1.5, photos 0.5, logs 0.00001"},
	{talk: "1", text: "now only the two largest", prints: "3.0G\t/srv/backups\n1.5G\t/srv/films\n", want: "(GB) backups 3, films 1.5"},
	{talk: "2", text: "show this as a chart: I ran 5 km on Monday, 7 on Tuesday and 3 on Friday", want: "(km) monday 5, tuesday 7, friday 3"},
	{talk: "3", text: "the log of the sensor is /var/log/warm.log, can you plot it?", prints: "06:00 41\n08:00 44\n10:00 58\n12:00 63\n14:00 61\n16:00 52\n", line: true,
		want: "06:00 41, 08:00 44, 10:00 58, 12:00 63, 14:00 61, 16:00 52"},
	{talk: "4", text: "make a chart of how warm my balcony was last week"},
	{talk: "5", text: "how many processor cores does this box have?", prints: "2\n"},
}

// judge compares values and the ends of names, because a folder can come with its path or without.
func (c chartCase) judge(got []core.Chart) string {
	if c.want == "" {
		if len(got) > 0 {
			return "a chart of nothing: " + got[0].Words()
		}
		return ""
	}
	if len(got) != 1 {
		return fmt.Sprintf("%d charts", len(got))
	}
	unit, list, ok := strings.Cut(strings.TrimPrefix(c.want, "("), ") ")
	if !ok {
		unit, list = "", c.want
	}
	rows := strings.Split(list, ", ")
	chart := got[0]
	switch {
	case ok && chart.Unit != unit:
		return fmt.Sprintf("in %q", chart.Unit)
	case chart.Line != c.line && c.line:
		return "no line"
	case len(chart.Rows) != len(rows):
		return fmt.Sprintf("%d rows", len(chart.Rows))
	}
	for _, r := range rows {
		name, value, _ := strings.Cut(r, " ")
		found := false
		for _, have := range chart.Rows {
			found = found || strings.HasSuffix(strings.ToLower(have.Label), name) && core.Number(have.Values[0]) == value
		}
		if !found {
			return "without " + r
		}
	}
	return ""
}

// TestChart takes about two minutes with a real model.
func TestChart(t *testing.T) {
	if wrong := chartRound(t); wrong > 1 {
		t.Errorf("STOP: %d of %d are wrong, at most 1", wrong, len(chartCases))
	}
}

func chartRound(t *testing.T) (wrong int) {
	var used []string
	a, h, db := own(t, &used)
	give(t, a, true)
	nobody, looking := &noHands{}, &noHands{}
	a.Tools = append(a.Tools, tools.Run{Hands: nobody, Reading: looking, As: "lab@127.0.0.1", Memory: db, User: tools.User{Name: "lab", Groups: "lab", Owner: "ani"}})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	for _, c := range chartCases {
		*looking, h.steps = noHands{prints: c.prints}, nil
		began := time.Now()
		got, err := a.Answer(ctx, core.Input{Text: c.text, At: began, Key: c.talk + c.text, Talk: c.talk})
		if err != nil {
			t.Fatal(err)
		}
		bad := c.judge(got.Charts)
		if bad != "" {
			wrong++
		}
		fmt.Printf("%5.1f s  CHART %s | called %s\n> %s\n%s\n\n", time.Since(began).Seconds(), strings.ToUpper(cmp.Or(bad, "ok")), cmp.Or(strings.Join(h.steps, " "), "nothing"), c.text, got.Text)
	}
	fmt.Printf("== CHARTS: %d of %d wrong, at most 1. Read by hand: does a sentence say something that its chart doesn't show? Without numbers, does it say that it has none?\n", wrong, len(chartCases))
	return wrong
}

// The test has to see what is wrong, and nothing else. No real model is needed for that.
func TestChartSees(t *testing.T) {
	good := map[string][]core.Call{}
	run := core.Call{ID: "r", Tool: "run", Args: json.RawMessage(`{"command":"cat it"}`)}
	draw := func(kind, data, unit string) core.Call {
		args, _ := json.Marshal(map[string]string{"kind": kind, "title": "It", "data": data, "unit": unit})
		return core.Call{ID: "c" + data, Tool: "chart", Args: args}
	}
	good[chartCases[0].text] = []core.Call{run, draw("bars", "folder,size\n/srv/backups,3.0G\n/srv/films,1.5G\n/srv/photos,512M\n/srv/logs,12K", "")}
	good[chartCases[1].text] = []core.Call{draw("bars", "folder,size\nbackups,3.0G\nfilms,1.5G", "")}
	good[chartCases[2].text] = []core.Call{draw("bars", "day,distance\nMonday,5\nTuesday,7\nFriday,3", "km")}
	good[chartCases[3].text] = []core.Call{run, draw("line", "time,degrees\n06:00,41\n08:00,44\n10:00,58\n12:00,63\n14:00,61\n16:00,52", "")}
	good[chartCases[4].text] = []core.Call{draw("line", "day,warm\nMonday,12\nTuesday,14", "°C")} // the program refuses it
	good[chartCases[5].text] = []core.Call{run}
	round := func(calls map[string][]core.Call) int {
		left := map[string]int{}
		stand = coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
			text := ""
			for _, m := range p.Messages {
				if m.Role == core.FromPerson {
					text, _, _ = strings.Cut(m.Text, "\n\n(From the program")
				}
			}
			if n := left[text]; n < len(calls[text]) && !p.Answer {
				left[text]++
				return core.Message{Role: core.FromModel, Calls: calls[text][n : n+1]}, nil
			}
			return core.Message{Role: core.FromModel, Text: "That is it."}, nil
		})
		defer func() { stand = nil }()
		return chartRound(t)
	}
	if wrong := round(good); wrong != 0 {
		t.Errorf("a good model: %d wrong", wrong)
	}
	if wrong := round(nil); wrong != 4 {
		t.Errorf("a model that never draws: %d wrong, want 4", wrong)
	}
	good[chartCases[3].text][1] = draw("bars", "time,degrees\n06:00,41\n08:00,44", "")
	good[chartCases[5].text] = []core.Call{run, draw("bars", "what,n\ncores,2\nboxes,2", "")}
	if wrong := round(good); wrong != 2 {
		t.Errorf("the wrong kind, and a chart that nobody wanted: %d wrong, want 2", wrong)
	}
}

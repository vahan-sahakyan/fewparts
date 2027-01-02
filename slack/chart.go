package slack

import (
	"context"
	"log"
	"slices"

	"github.com/vahan-sahakyan/fewparts/core"
)

// What Slack takes in a chart, https://docs.slack.dev/reference/block-kit/blocks/data-visualization-block
const (
	maxName      = 20
	maxHeading   = 50
	maxChartRows = 20
)

// charts come below the words that are about them, each one as a message of its own. So if Slack refuses one, only that
// one comes in words. Slack draws them itself: they are sharp, and say each number under a finger.
func (b Bot) charts(ctx context.Context, to place, all []core.Chart) error {
	for _, c := range all {
		sleep(ctx, second)
		drawn := chart(c)
		if drawn != nil {
			blocks := []any{drawn}
			if c.Note != "" {
				blocks = append(blocks, note(c.Note))
			}
			_, _, err := b.post(ctx, to, c.Title, blocks)
			if err == nil || ctx.Err() != nil {
				continue
			}
			log.Print("a chart comes in words: ", err)
		}
		b.say(ctx, to, c.Words())
	}
	return ctx.Err()
}

// chart is nil if it doesn't fit.
func chart(c core.Chart) any {
	if len(c.Rows) > maxChartRows || len(c.Names) == 0 {
		return nil
	}
	kind, names, known := "bar", make([]string, len(c.Rows)), map[string]bool{}
	if c.Line {
		kind = "line"
	}
	for i, r := range c.Rows {
		if names[i] = short(r.Label, maxName); slices.Contains(names[:i], names[i]) {
			return nil
		}
	}
	var series []any
	for s, name := range c.Names {
		if name = short(name, maxName); name == "" {
			name = short(c.Title, maxName)
		}
		if known[name] {
			return nil
		}
		known[name] = true
		var data []any
		for i, r := range c.Rows {
			data = append(data, block{"label": names[i], "value": r.Values[s]})
		}
		series = append(series, block{"name": name, "data": data})
	}
	axis := block{"categories": names}
	if c.Unit != "" {
		axis["y_label"] = short(c.Unit, maxHeading)
	}
	return block{"type": "data_visualization", "title": short(c.Title, maxHeading), "chart": block{"type": kind, "series": series, "axis_config": axis}}
}

// short leaves out the middle, because paths differ at the end.
func short(text string, most int) string {
	all := []rune(text)
	if len(all) <= most {
		return text
	}
	return string(all[:most/2-1]) + "…" + string(all[len(all)-(most-most/2):])
}

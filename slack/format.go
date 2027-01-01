package slack

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/pieces"
)

const (
	maxPiece = 3000 // characters in one block
	maxPage  = 9000 // and in one message
)

// page is one message. text is for a notification, and for who can't see the blocks.
type page struct {
	text   string
	blocks []any
	size   int
}

type block = map[string]any

// pages puts an answer together from blocks, so that nothing but the words of the model is read as Markdown. What a
// command said is folded up below them, because those tell the same. If there are no words, it is the answer.
func pages(parts []core.Part) (all []page) {
	add := func(text string, b any) {
		size := utf8.RuneCountInString(text)
		if len(all) == 0 || all[len(all)-1].size+size > maxPage {
			all = append(all, page{})
		}
		p := &all[len(all)-1]
		p.blocks, p.size = append(p.blocks, b), p.size+size
		if p.text == "" {
			p.text = text
		}
	}
	words := false
	for _, p := range parts {
		words = words || p.Kind == core.Written
	}
	for _, p := range parts {
		for _, text := range split(p.Text, maxPiece) {
			switch {
			case p.Kind == core.Written:
				add(text, block{"type": "markdown", "text": text})
			case p.Kind == core.Printed && words:
				add(text, block{"type": "container", "title": plainText("Output"), "is_collapsible": true, "default_collapsed": true,
					"child_blocks": []any{rich("rich_text_preformatted", text)}})
			case p.Kind == core.Printed:
				add(text, rich("rich_text_preformatted", text))
			default:
				add(text, rich("rich_text_section", text))
			}
		}
	}
	return all
}

// rich shows a text as it is, whatever characters are in it.
func rich(kind, text string) block {
	return block{"type": "rich_text", "elements": []any{block{"type": kind, "elements": []any{block{"type": "text", "text": text}}}}}
}

func plainText(text string) block { return block{"type": "plain_text", "text": text} }

func note(text string) block {
	return block{"type": "context", "elements": []any{plainText(text)}}
}

// actions is a row of buttons. It is nil if there are none, or if one doesn't fit.
func actions(choices []core.Choice) any {
	var all []any
	for i, c := range choices {
		value := c.To + ":" + c.Text
		if utf8.RuneCountInString(c.Label) > 75 || utf8.RuneCountInString(value) > 2000 || i == 25 {
			return nil
		}
		all = append(all, block{"type": "button", "action_id": fmt.Sprint("choice", i), "text": plainText(c.Label), "value": value})
	}
	if all == nil {
		return nil
	}
	return block{"type": "actions", "elements": all}
}

// without returns the blocks of a message but for its buttons.
func without(blocks []json.RawMessage) (all []any) {
	for _, b := range blocks {
		var what struct{ Type string }
		if json.Unmarshal(b, &what) == nil && what.Type != "actions" {
			all = append(all, b)
		}
	}
	return all
}

func encode(blocks []any) string {
	text, _ := json.Marshal(blocks)
	return string(text)
}

// escape is for the text of a message. Otherwise <!channel> in an answer would call everybody.
func escape(text string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(text)
}

func split(text string, most int) (all []string) {
	for _, at := range pieces.Of(text, most, func(rune) int { return 1 }) {
		all = append(all, text[at[0]:at[1]])
	}
	return all
}

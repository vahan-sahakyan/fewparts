package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

// seen writes the marks of a text into it, as Telegram would find them.
func seen(text string, marks []entity) string {
	all := utf16.Encode([]rune(text))
	out := ""
	at := 0
	for _, m := range marks {
		out += string(utf16.Decode(all[at:m.Offset])) + "<" + m.Kind + ":" + string(utf16.Decode(all[m.Offset:m.Offset+m.Length])) + ">"
		at = m.Offset + m.Length
	}
	return out + string(utf16.Decode(all[at:]))
}

func TestMarkdown(t *testing.T) {
	for text, want := range map[string]string{
		"- `lab/` - owned by lab":             "- <code:lab/> - owned by lab",
		"🦊 **Three lamps**, and `two` more":   "🦊 <bold:Three lamps>, and <code:two> more",
		"## What is there\n\nA lamp":          "<bold:What is there>\n\nA lamp",
		"Look:\n```sh\nls -la\ncd /\n```\nOk": "Look:\n<pre:ls -la\ncd />\nOk",
		"**Use `ls` here**":                   "<bold:Use ><code:ls><bold: here>",
		"2 ** 3 ** 4 and a*b*c, __init__":     "2 ** 3 ** 4 and a*b*c, __init__",
		"an open ` and ** too":                "an open ` and ** too",
		"```\nnever closed":                   "```\nnever closed",
		"#hashtag `` x":                       "#hashtag `` x",
		"Ողջույն **Անի**":                     "Ողջույն <bold:Անի>",
	} {
		got, marks := format([]core.Part{{Text: text, Kind: core.Written}})
		if got := seen(got, within(got, marks, 0, len(got))); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

// A mark that goes over the end of a message goes on in the next one.
func TestMarksInPieces(t *testing.T) {
	text, marks := format([]core.Part{{Text: "Two: "}, {Text: "🦊 one\ntwo three", Kind: core.Printed}})
	var all []string
	for _, c := range cuts(text, 12) {
		all = append(all, seen(text[c[0]:c[1]], within(text, marks, c[0], c[1])))
	}
	if !slices.Equal(all, []string{"Two: <pre:🦊 one>", "<pre:two three>"}) {
		t.Errorf("got %q", all)
	}
}

// printer is a tool that reads something from outside.
type printer struct{ says string }

func (printer) About() core.About {
	return core.About{Name: "look", Does: core.Looks, Outside: true, Args: json.RawMessage(`{"type":"object"}`)}
}
func (printer) Check(context.Context, core.Call) (string, error) { return "Look", nil }
func (p printer) Run(context.Context, core.Call) (core.Outcome, error) {
	return core.Outcome{Text: p.says, Final: true}, nil
}

func TestFolded(t *testing.T) {
	for name, tc := range map[string]struct{ words, want string }{
		"with words": {"There is a `lamp`.", "There is a <code:lamp>.\n\nFrom /look:\n<expandable_blockquote:a lamp with **two** arms>"},
		"without":    {"", "From /look:\n<pre:a lamp with **two** arms>"},
	} {
		f := newFake(t)
		stop := f.start(&core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{printer{"a lamp with **two** arms"}}, Drives: true, Model: coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
			if p.Messages[len(p.Messages)-1].Role == core.FromTool {
				return core.Message{Role: core.FromModel, Text: tc.words}, nil
			}
			return core.Message{Role: core.FromModel, Calls: []core.Call{{ID: "1", Tool: "look", Args: json.RawMessage(`{}`)}}}, nil
		})})
		f.write("what is there?")
		f.settled()
		if got := seen(f.sent[0].Text, f.sent[0].Marks); got != tc.want {
			t.Errorf("%s: got %q", name, got)
		}
		// If Telegram doesn't want the marks, the words come as they are.
		f.setTrouble(func(w http.ResponseWriter, method string) (bool, bool) {
			if method == "sendMessage" {
				f.setTrouble(nil)
				w.WriteHeader(400)
				fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities"}`)
				return true, false
			}
			return false, false
		})
		f.write("and now?")
		f.settled()
		if got := f.sent[1]; len(got.Marks) != 0 || !strings.Contains(got.Text, tc.words) || !strings.Contains(got.Text, "a lamp with **two** arms") {
			t.Errorf("%s, refused: got %+v", name, got)
		}
		stop()
	}
}

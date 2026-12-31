// Package llm talks to any server with an OpenAI-style chat API, such as llama.cpp,
// Ollama or a paid service. It implements core.Model.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

type Client struct {
	URL     string // up to and including /v1, for example http://127.0.0.1:8081/v1
	Name    string // model name; llama.cpp ignores it
	Key     string // API key; empty for a local server
	Timeout time.Duration
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Calls   []call `json:"tool_calls,omitempty"`
	CallID  string `json:"tool_call_id,omitempty"`
}

type call struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` // JSON inside a string
	} `json:"function"`
}

// Next sends only what every server accepts. Set temperature and answer length on the server.
func (c Client) Next(ctx context.Context, p core.Prompt) (core.Message, error) {
	in := map[string]any{"model": c.Name, "messages": messages(p)}
	if len(p.Tools) > 0 {
		in["tools"] = tools(p.Tools)
		if p.Answer { // the tools stay in the prompt, so that the server doesn't have to read it again
			in["tool_choice"] = "none"
		}
	}
	var out struct {
		Choices []struct {
			Message message `json:"message"`
			Finish  string  `json:"finish_reason"`
		} `json:"choices"`
	}
	err := c.post(ctx, "/chat/completions", in, &out)
	if strict := alternate(messages(p)); err != nil && ctx.Err() == nil && len(strict) < len(p.Messages)+1 {
		// Some models want strict turns. That fails before they read anything, so it costs no time.
		in["messages"] = strict
		err = c.post(ctx, "/chat/completions", in, &out)
	}
	if err != nil {
		return core.Message{}, err
	}
	if len(out.Choices) == 0 {
		return core.Message{}, core.ErrNoAnswer
	}
	got := out.Choices[0].Message
	// The text goes back to the server as it came, or it would have to read it again.
	m := core.Message{Role: core.FromModel, Text: answer(got.Content)}
	for i, one := range got.Calls {
		if one.ID == "" {
			one.ID = fmt.Sprintf("call%05d", i)
		}
		args := one.Function.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		m.Calls = append(m.Calls, core.Call{ID: one.ID, Tool: one.Function.Name, Args: json.RawMessage(args)})
	}
	cut := out.Choices[0].Finish == "length"
	switch {
	case strings.TrimSpace(m.Text) == "" && len(m.Calls) == 0 && cut:
		return core.Message{}, fmt.Errorf("%w: it reached the limit of the server while it was thinking", core.ErrNoAnswer)
	case strings.TrimSpace(m.Text) == "" && len(m.Calls) == 0:
		return core.Message{}, core.ErrNoAnswer
	case cut && len(m.Calls) == 0:
		m.Text += " ..." // so that nobody takes half an answer for a whole one
	}
	return m, nil
}

// answer leaves out what a model thought first, if the server did not take it out already.
// A model that ran out of room while it was thinking has no answer.
func answer(text string) string {
	if i := strings.LastIndex(text, "</think>"); i >= 0 {
		return strings.TrimSpace(text[i+len("</think>"):])
	}
	if strings.HasPrefix(strings.TrimSpace(text), "<think>") {
		return ""
	}
	return text
}

func messages(p core.Prompt) []message {
	all := []message{{Role: "system", Content: p.System}}
	for _, m := range p.Messages {
		one := message{Role: "user", Content: m.Text}
		switch {
		case m.Role == core.FromModel:
			one.Role = "assistant"
			for _, c := range m.Calls {
				out := call{ID: c.ID, Type: "function"}
				out.Function.Name, out.Function.Arguments = c.Tool, string(c.Args)
				one.Calls = append(one.Calls, out)
			}
		case m.Role == core.FromTool && m.ID != "": // without an ID there was no call, so it reads like a message
			one.Role, one.CallID = "tool", m.ID
		}
		all = append(all, one)
	}
	return all
}

// alternate makes one message of two that the model wrote in a row, and leaves out one that comes before
// anything the person said.
func alternate(all []message) []message {
	var strict []message
	for _, m := range all {
		last := len(strict) - 1
		switch {
		case m.Role != "assistant" || len(m.Calls) > 0:
			strict = append(strict, m)
		case strict[last].Role == "assistant":
			strict[last].Content += "\n\n" + m.Content
		case strict[last].Role != "system":
			strict = append(strict, m)
		}
	}
	return strict
}

func tools(all []core.About) []any {
	var out []any
	for _, t := range all {
		args := t.Args
		if len(args) == 0 {
			args = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out = append(out, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.What, "parameters": args}})
	}
	return out
}

func (c Client) post(ctx context.Context, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimSuffix(c.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("model server: %s: %.200s", res.Status, data)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("model server: %w", err)
	}
	return nil
}

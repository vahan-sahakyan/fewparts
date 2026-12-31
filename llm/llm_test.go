package llm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
)

// A stand-in for a server. It fills in a form if there is one, and calls a tool if there is one.
func TestContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Model    string
			Messages []message
			Tools    []struct{ Function struct{ Name string } }
		}
		json.NewDecoder(r.Body).Decode(&in)
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer secret" ||
			in.Model != "small" || len(in.Messages) < 2 || in.Messages[0].Role != "system" {
			t.Errorf("bad request: %s %+v", r.URL.Path, in)
		}
		last := in.Messages[len(in.Messages)-1]
		reply := map[string]any{"role": "assistant", "content": " Hello \n"}
		switch {
		case last.Role == "tool":
			if before := in.Messages[len(in.Messages)-2]; len(before.Calls) != 1 || before.Calls[0].ID != last.CallID || before.Calls[0].Function.Arguments != `{"color":"blue"}` {
				t.Errorf("the result does not follow its call: %+v", in.Messages)
			}
		case len(in.Tools) > 0:
			reply = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{"type": "function",
				"function": map[string]any{"name": in.Tools[0].Function.Name, "arguments": `{"color":"blue"}`}}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": reply}}})
	}))
	defer srv.Close()
	client := Client{URL: srv.URL + "/v1", Name: "small", Key: "secret", Timeout: time.Second}
	coretest.Model(t, client)

	// The text comes back untouched, because it goes to the server again with the next message.
	got, err := client.Next(t.Context(), core.Prompt{Messages: []core.Message{{Role: core.FromPerson, Text: "Hi"}}})
	if err != nil || got.Text != " Hello \n" {
		t.Errorf("got %q, %v", got.Text, err)
	}
}

func TestThinking(t *testing.T) {
	for text, want := range map[string]string{
		"<think>Hm.</think>\n\nYes.": "Yes.",
		"Hm.</think>Yes.":            "Yes.", // the server gave the first mark to the model itself
		"<think>Hm. Well":            "",
		"I think so. ":               "I think so. ",
	} {
		if got := answer(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
}

// A result without an ID belongs to no call, so a server would refuse it as one.
func TestResultWithoutCall(t *testing.T) {
	got := messages(core.Prompt{Messages: []core.Message{{Role: core.FromPerson, Text: "a"}, {Role: core.FromModel, Text: "{}"}, {Role: core.FromTool, Text: "wrong"}}})
	if last := got[len(got)-1]; last.Role != "user" || last.Content != "wrong" {
		t.Errorf("got %+v", last)
	}
}

// Runs against a real server: MODEL_URL=http://127.0.0.1:8081/v1 go test ./llm
func TestRealServer(t *testing.T) {
	url := os.Getenv("MODEL_URL")
	if url == "" {
		t.Skip("MODEL_URL is not set")
	}
	coretest.Model(t, Client{URL: url, Name: os.Getenv("MODEL_NAME"), Key: os.Getenv("MODEL_KEY"), Timeout: 2 * time.Minute})
}

func TestFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		want    string
	}{
		"error status": {func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "loading model", 503) }, "loading model"},
		"not JSON":     {func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("<html>")) }, "invalid character"},
		"no answer":    {func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"choices":[]}`)) }, "no answer"},
		"only thought": {func(w http.ResponseWriter, _ *http.Request) {
			w.Write([]byte(`{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"","reasoning_content":"Hm. Well"}}]}`))
		}, "no answer: it reached the limit of the server"},
		"too slow": {func(_ http.ResponseWriter, r *http.Request) { time.Sleep(200 * time.Millisecond) }, "deadline"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			_, err := Client{URL: srv.URL, Timeout: 100 * time.Millisecond}.Next(t.Context(), core.Prompt{Messages: []core.Message{{Role: core.FromPerson, Text: "hi"}}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error with %q", err, tc.want)
			}
		})
	}
}

// A reminder comes after the model's own words, so two of its messages can stand in a row.
// They go out as they are, because then the server reads only what is new. A model that wants strict turns gets one.
func TestTwoInARow(t *testing.T) {
	say := func(r core.Role, text string) core.Message { return core.Message{Role: r, Text: text} }
	p := core.Prompt{System: "s", Messages: []core.Message{say(core.FromModel, "Reminder: tea"), say(core.FromPerson, "ok"),
		say(core.FromModel, "Fine."), say(core.FromModel, "Reminder: milk"), say(core.FromPerson, "thanks")}}
	for _, strict := range []bool{false, true} {
		var got []string
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var in struct{ Messages []message }
			json.NewDecoder(r.Body).Decode(&in)
			got = nil
			for i, m := range in.Messages {
				got = append(got, m.Role+": "+m.Content)
				if want := []string{"assistant", "user"}[i%2]; strict && i > 0 && m.Role != want {
					http.Error(w, "roles must alternate", 500)
					return
				}
			}
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Hi"}}]}`))
		}))
		if _, err := (Client{URL: s.URL, Timeout: time.Second}).Next(t.Context(), p); err != nil {
			t.Error(err)
		}
		want := "system: s|assistant: Reminder: tea|user: ok|assistant: Fine.|assistant: Reminder: milk|user: thanks"
		if strict {
			want = "system: s|user: ok|assistant: Fine.\n\nReminder: milk|user: thanks"
		}
		if strings.Join(got, "|") != want {
			t.Errorf("strict %v: sent %q", strict, got)
		}
		s.Close()
	}
}

func TestCutOff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"The first thing is"}}]}`))
	}))
	defer srv.Close()
	m, err := Client{URL: srv.URL, Timeout: time.Second}.Next(t.Context(), core.Prompt{Messages: []core.Message{{Role: core.FromPerson, Text: "hi"}}})
	if err != nil || m.Text != "The first thing is ..." {
		t.Errorf("got %q, %v", m.Text, err)
	}
}

// Who has to answer may not call a tool, and still reads the same prompt.
func TestMustAnswer(t *testing.T) {
	for _, must := range []bool{false, true} {
		var in struct {
			Tools  []any
			Choice string `json:"tool_choice"`
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			json.NewDecoder(r.Body).Decode(&in)
			w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Yes."}}]}`))
		}))
		c := Client{URL: srv.URL, Timeout: time.Second}
		if _, err := c.Next(t.Context(), core.Prompt{Messages: []core.Message{{Role: core.FromPerson, Text: "hi"}}, Tools: []core.About{{Name: "look"}}, Answer: must}); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if want := map[bool]string{true: "none"}[must]; in.Choice != want || len(in.Tools) != 1 {
			t.Errorf("must answer %v: got %+v", must, in)
		}
	}
}

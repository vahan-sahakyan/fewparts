package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/sqlite"
	"github.com/vahan-sahakyan/fewparts/tools"
)

const (
	owner    = 42
	stranger = 99
	token    = "12345:SECRET-part_of_the_token"
)

var logs safeBuffer

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// Every test runs with short waits, and at the end the token must not be in anything that was logged.
func TestMain(m *testing.M) {
	second = 10 * time.Millisecond
	log.SetOutput(&logs)
	code := m.Run()
	if strings.Contains(logs.String(), "SECRET") {
		fmt.Println("the token is in the log:\n" + logs.String())
		code = 1
	}
	os.Exit(code)
}

// fakeTelegram follows the rules of the Bot API that matter here: an update stays until
// getUpdates is called with a higher offset, and a text has at most 4096 characters.
type fakeTelegram struct {
	*httptest.Server
	t       *testing.T
	mu      sync.Mutex
	queue   []update
	next    int64
	sent    []sent
	actions int
	marked  []int64 // the messages with a hand on them
	// trouble may answer a request itself. lost makes it lose the answer after the work is done.
	trouble func(w http.ResponseWriter, method string) (handled, lost bool)
}

type sent struct {
	Chat int64  `json:"chat_id"`
	Text string `json:"text"`
}

func newFake(t *testing.T) *fakeTelegram {
	f := &fakeTelegram{t: t, next: 700}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+token+"/")
	if !ok {
		w.WriteHeader(401)
		w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
		return
	}
	f.mu.Lock()
	trouble := f.trouble
	f.mu.Unlock()
	lost := false
	if trouble != nil {
		var handled bool
		if handled, lost = trouble(w, method); handled {
			return
		}
	}
	result := f.work(w, r, method)
	if lost {
		panic(http.ErrAbortHandler) // cuts the connection
	}
	if result != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}
}

func (f *fakeTelegram) work(w http.ResponseWriter, r *http.Request, method string) any {
	switch method {
	case "getMe":
		return account{ID: 12345, Username: "lamp_bot"}
	case "sendChatAction":
		f.mu.Lock()
		defer f.mu.Unlock()
		f.actions++
		return true
	case "setMessageReaction":
		var in struct {
			Chat     int64 `json:"chat_id"`
			ID       int64 `json:"message_id"`
			Reaction []struct{ Type, Emoji string }
		}
		json.NewDecoder(r.Body).Decode(&in)
		if in.Chat != owner || len(in.Reaction) != 1 || in.Reaction[0].Type != "emoji" || in.Reaction[0].Emoji != "✍" {
			f.t.Errorf("a wrong mark: %+v", in)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.marked = append(f.marked, in.ID)
		return true
	case "sendMessage":
		var in sent
		json.NewDecoder(r.Body).Decode(&in)
		if n := len(utf16.Encode([]rune(in.Text))); n == 0 || n > 4096 {
			w.WriteHeader(400)
			w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message is too long"}`))
			return nil
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.sent = append(f.sent, in)
		return map[string]int{"message_id": len(f.sent)}
	case "getUpdates":
		var in struct {
			Offset  int64
			Limit   int
			Timeout int
		}
		json.NewDecoder(r.Body).Decode(&in)
		for i := 0; ; i++ {
			f.mu.Lock()
			f.queue = slices.DeleteFunc(f.queue, func(u update) bool { return u.ID < in.Offset })
			got := slices.Clone(f.queue[:min(len(f.queue), in.Limit)])
			f.mu.Unlock()
			if len(got) > 0 || in.Timeout == 0 || i == 5 {
				return append([]update{}, got...)
			}
			select {
			case <-r.Context().Done():
				return nil
			case <-time.After(2 * time.Millisecond):
			}
		}
	}
	f.t.Errorf("unknown method %s", method)
	return nil
}

func (f *fakeTelegram) add(from, chat int64, text string, edited bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := &message{ID: 40 + f.next, From: account{ID: from, Name: "Ani"}, Date: 1767225600, Text: text}
	m.Chat.ID = chat
	u := update{ID: f.next, Message: m}
	if edited {
		u = update{ID: f.next, Edited: m}
	}
	f.next++
	f.queue = append(f.queue, u)
}

func (f *fakeTelegram) write(texts ...string) {
	for _, text := range texts {
		f.add(owner, owner, text, false)
	}
}

func (f *fakeTelegram) setTrouble(trouble func(http.ResponseWriter, string) (bool, bool)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.trouble = trouble
}

func (f *fakeTelegram) replies() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var texts []string
	for _, s := range f.sent {
		if s.Chat != owner {
			f.t.Errorf("a message went to chat %d: %q", s.Chat, s.Text)
		}
		texts = append(texts, s.Text)
	}
	return texts
}

// settled waits until every update is handled and Telegram was told so.
func (f *fakeTelegram) settled() {
	f.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		f.mu.Lock()
		left := len(f.queue)
		f.mu.Unlock()
		if left == 0 {
			return
		}
	}
	f.t.Fatalf("updates are still waiting. The log says:\n%s", logs.String())
}

func (f *fakeTelegram) client() Client {
	c, err := NewClient(f.URL, token)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// start runs a bot. stop ends it the way a restart does.
func (f *fakeTelegram) start(a *core.Agent) (stop func()) {
	ctx, cancel := context.WithCancel(f.t.Context())
	done := make(chan struct{})
	go func() {
		Bot{Client: f.client(), Agent: a, Owner: owner}.Run(ctx)
		close(done)
	}()
	return func() { cancel(); <-done }
}

// agent has a memory, the tools for it, and a model if there is one.
func agent(m core.Memory, model func(ctx context.Context, user string) (string, error)) *core.Agent {
	a := &core.Agent{Memory: m, Tools: []core.Tool{tools.Remember{Memory: m}, tools.Pin{Memory: m}, tools.Find{Memory: m, Kinds: []string{core.Note}}, tools.Forget{Memory: m}}}
	if model != nil {
		a.Model = modelFunc(model)
	}
	return a
}

type modelFunc func(ctx context.Context, user string) (string, error)

func (m modelFunc) Next(ctx context.Context, p core.Prompt) (core.Message, error) {
	text, err := m(ctx, p.Messages[len(p.Messages)-1].Text)
	return core.Message{Text: text}, err
}

func save(t *testing.T, m core.Memory, text string) {
	t.Helper()
	if _, err := m.Save(t.Context(), core.Item{Kind: core.Note, Text: text, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
}

func TestConversation(t *testing.T) {
	f := newFake(t)
	defer f.start(agent(&coretest.FakeMemory{}, func(_ context.Context, user string) (string, error) {
		if strings.Contains(user, "Where is the lamp?") {
			return "On the top shelf.", nil
		}
		return "Fine.", nil
	}))()
	for _, step := range []struct{ write, want string }{
		{"Remember the lamp is on the top shelf", "Saved as 1. Undo: /forget_1"},
		{"How are you?", "Fine."},
		{"/pin We live in number 12", "Saved as 2. Undo: /forget_2"},
		{"Where is the lamp?", "On the top shelf.\n\nFrom memory:\n[1] 2026-01-01  The lamp is on the top shelf"},
		{"/find shelf", "[1] 2026-01-01  The lamp"},
		{"/forget_1", "Forgotten: 1."},
		{"/etc/hosts is broken", "I don't know /etc/hosts"},
		{"", "plain text"}, // a photo or a voice message has no text
		{"/remember " + strings.Repeat("a", core.MaxText+1), "The text is longer than 2000 characters."},
		{"/remember <b>5 < 6 & *stars*</b>", "Saved as 3."},
	} {
		before := len(f.replies())
		f.write(step.write)
		f.settled()
		got := f.replies()[before:]
		if len(got) != 1 || !strings.Contains(got[0], step.want) {
			t.Errorf("%.40q: got %q, want one reply with %q", step.write, got, step.want)
		}
	}

	f.add(owner, owner, "The lamp is broken", true)
	f.settled()
	if got := f.replies(); !strings.Contains(got[len(got)-1], "edits") {
		t.Errorf("an edit: got %q", got[len(got)-1])
	}
}

func TestStrangers(t *testing.T) {
	memory := &coretest.FakeMemory{}
	save(t, memory, "The spare key is under the flowerpot")
	f := newFake(t)
	stop := f.start(agent(memory, nil))
	for _, text := range []string{"/start", "Where is the key?", "/find key", "/forget 1", "I was here"} {
		f.add(stranger, stranger, text, false)
		f.add(owner, -1000, text, false)    // the owner, in a group
		f.add(stranger, -1000, text, false) // someone else, in a group
		f.add(stranger, owner, text, false) // never happens, and must not work either
		f.add(stranger, stranger, text, true)
	}
	f.mu.Lock()
	f.queue = append(f.queue, update{ID: f.next}) // an update of some other kind
	f.next++
	f.mu.Unlock()
	f.settled()
	stop()
	if got := f.replies(); len(got) != 0 || f.actions != 0 {
		t.Errorf("a stranger got something: %q, %d actions", got, f.actions)
	}
	if notes, _ := memory.Search(t.Context(), "key here", 10, core.Note); len(notes) != 1 {
		t.Errorf("a stranger changed the notes: %v", notes)
	}
}

// Restarts, lost connections and errors at every step. Each note must be there exactly once.
func TestNothingLostNothingTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.db")
	f := newFake(t)
	var n int
	var mu sync.Mutex
	f.setTrouble(func(w http.ResponseWriter, method string) (bool, bool) {
		mu.Lock()
		n++
		turn := n % 7
		mu.Unlock()
		switch turn {
		case 1:
			return false, true // the work was done, the answer got lost
		case 3:
			w.WriteHeader(502)
			w.Write([]byte("<html>bad gateway</html>"))
			return true, false
		case 5:
			w.WriteHeader(429)
			w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":2}}`))
			return true, false
		}
		return false, false
	})
	const count = 60
	go func() {
		for i := range count {
			f.write(fmt.Sprintf("Remember lamp number%d", i))
			time.Sleep(3 * time.Millisecond)
		}
	}()
	left := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.queue) + int(700+count-f.next) }
	restarts := 0
	for ; left() > 0 && restarts < 2000; restarts++ {
		db, err := sqlite.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		stop := f.start(agent(db, nil))
		time.Sleep(time.Duration(restarts%40) * time.Millisecond)
		stop()
		db.Close()
	}
	db, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	notes, err := db.Search(t.Context(), "lamp", 1000, core.Note)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, n := range notes {
		seen[n.Text]++
	}
	if len(notes) != count || len(seen) != count {
		t.Errorf("wrote %d notes, found %d, %d of them different", count, len(notes), len(seen))
	}
	answered := strings.Join(f.replies(), "\n") + "\n"
	for _, n := range notes {
		if !strings.Contains(answered, fmt.Sprintf("Saved as %d. ", n.ID)) {
			t.Errorf("note %d was never confirmed", n.ID)
		}
	}
	t.Logf("%d restarts, %d replies for %d notes", restarts, len(f.replies()), count)
}

// A reminder counts as delivered only if Telegram took it, and the bot must not say anything else.
func TestReminderRefused(t *testing.T) {
	f := newFake(t)
	m := &coretest.FakeMemory{}
	m.Save(t.Context(), core.Item{Kind: tools.Reminder, Text: "water the fern", At: time.Now().Add(-time.Second)})
	blocked := func(yes bool) {
		f.setTrouble(func(w http.ResponseWriter, method string) (bool, bool) {
			if yes && method == "sendMessage" {
				w.WriteHeader(403)
				w.Write([]byte(`{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`))
				return true, false
			}
			return false, false
		})
	}
	bot := Bot{Client: f.client(), Owner: owner, Agent: &core.Agent{}}
	run := func(d time.Duration) {
		ctx, cancel := context.WithTimeout(t.Context(), d)
		defer cancel()
		tools.Deliver(ctx, m, 5*time.Millisecond, bot.Say)
	}
	blocked(true)
	run(100 * time.Millisecond)
	if set, _ := m.List(t.Context(), tools.Reminder); len(set) != 1 {
		t.Fatalf("while Telegram refuses, %v is set", set)
	}
	if got, _ := m.List(t.Context(), tools.Reminded); len(got) != 0 {
		t.Fatalf("nobody got it, and the trace says %v", got)
	}
	blocked(false)
	run(100 * time.Millisecond)
	if got := f.replies(); len(got) != 1 || got[0] != "Reminder: water the fern" {
		t.Errorf("then it came as %q", got)
	}
	if got, _ := m.List(t.Context(), tools.Reminded); len(got) != 1 {
		t.Errorf("the trace is %v", got)
	}
}

// A message that was kept gets a mark from the program. If Telegram refuses that, it stands below the answer.
func TestMark(t *testing.T) {
	f := newFake(t)
	m := &coretest.FakeMemory{}
	a := &core.Agent{Memory: m, Keep: true, Tools: []core.Tool{tools.Remember{Memory: m}},
		Model: coretest.FakeModel(func(core.Prompt) (core.Message, error) { return core.Message{Text: "Noted."}, nil })}
	defer f.start(a)()
	f.write("log this: the tyres were changed", "how are you?", "/status")
	f.settled()
	if !slices.Equal(f.marked, []int64{740}) {
		t.Errorf("marked %v", f.marked)
	}
	f.setTrouble(func(w http.ResponseWriter, method string) (handled, lost bool) {
		if method == "setMessageReaction" {
			w.WriteHeader(400)
			w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: REACTION_INVALID"}`))
			return true, false
		}
		return false, false
	})
	f.write("the brakes were changed too")
	f.settled()
	if got := f.replies(); len(got) != 4 || got[0] != "Noted." || got[3] != "Noted.\n\nKept as 2. Undo: /forget_2" {
		t.Errorf("got %q", got)
	}
}

// The model knows that a reminder came, and that it is the one who said it.
func TestReminderInConversation(t *testing.T) {
	f := newFake(t)
	m := &coretest.FakeMemory{}
	var saw []core.Message
	a := &core.Agent{Memory: m, Tools: []core.Tool{tools.Remember{Memory: m}}, Model: coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
		saw = p.Messages
		return core.Message{Text: "You're welcome!"}, nil
	})}
	defer f.start(a)()
	f.write("Remember I drink too little water")
	f.settled()
	if err := (Bot{Client: f.client(), Owner: owner, Agent: a}).Say(t.Context(), "Reminder: drink a cup of water"); err != nil {
		t.Fatal(err)
	}
	f.write("thank you")
	f.settled()
	if len(saw) != 4 || saw[1].Role != core.FromModel || saw[2].Role != core.FromModel || saw[2].Text != "Reminder: drink a cup of water" || saw[3].Text != "thank you" {
		t.Errorf("the model saw %+v", saw)
	}
}

// After a quiet week Telegram may go on with lower numbers.
func TestNumbersStartLower(t *testing.T) {
	memory := &coretest.FakeMemory{}
	f := newFake(t)
	defer f.start(agent(memory, nil))()
	f.write("/remember first lamp")
	f.settled()
	time.Sleep(30 * time.Millisecond) // an empty answer or two
	f.mu.Lock()
	f.next = 5
	f.mu.Unlock()
	f.write("/remember second lamp")
	f.settled()
	if notes, _ := memory.Search(t.Context(), "lamp", 10, core.Note); len(notes) != 2 {
		t.Fatalf("got %v, want 2 notes", notes)
	}
}

func TestSlowAndStoppedModel(t *testing.T) {
	memory := &coretest.FakeMemory{}
	save(t, memory, "The lamp is on the top shelf")

	t.Run("not that slow", func(t *testing.T) {
		f := newFake(t)
		defer f.start(agent(memory, func(context.Context, string) (string, error) {
			time.Sleep(15 * second)
			return "On the top shelf.", nil
		}))()
		f.write("Where is the lamp?")
		f.settled()
		if got := f.replies(); len(got) != 1 || !strings.HasPrefix(got[0], "On the top shelf") {
			t.Errorf("got %q, want only the answer", got)
		}
	})

	t.Run("slow", func(t *testing.T) {
		f := newFake(t)
		defer f.start(agent(memory, func(context.Context, string) (string, error) {
			time.Sleep(45 * second)
			return "On the top shelf.", nil
		}))()
		f.write("Where is the lamp?", "Remember to buy oil")
		f.settled()
		got := f.replies()
		if len(got) != 3 || !strings.Contains(got[0], "Still working") || !strings.HasPrefix(got[1], "On the top shelf") || !strings.HasPrefix(got[2], "Saved") {
			t.Errorf("got %q", got)
		}
		if f.actions < 2 {
			t.Errorf("typing was shown %d times", f.actions)
		}
	})

	t.Run("stopped", func(t *testing.T) {
		f := newFake(t)
		defer f.start(agent(memory, func(context.Context, string) (string, error) {
			return "", errors.New("connection refused")
		}))()
		f.write("Where is the lamp?")
		f.settled()
		if got := f.replies(); len(got) != 1 || !strings.Contains(got[0], "gave no answer") || !strings.Contains(got[0], "top shelf") {
			t.Errorf("got %q", got)
		}
	})

	t.Run("restart while it thinks", func(t *testing.T) {
		f := newFake(t)
		thinking := make(chan struct{}, 1)
		stop := f.start(agent(memory, func(ctx context.Context, _ string) (string, error) {
			thinking <- struct{}{}
			<-ctx.Done()
			return "", ctx.Err()
		}))
		f.write("Where is the lamp?")
		<-thinking
		stop()
		defer f.start(agent(memory, func(context.Context, string) (string, error) {
			return "On the top shelf.", nil
		}))()
		f.settled()
		if got := f.replies(); len(got) == 0 || !strings.HasPrefix(got[len(got)-1], "On the top shelf") {
			t.Errorf("the question got lost: %q", got)
		}
	})
}

type brokenMemory struct {
	core.Memory
	mu   sync.Mutex
	left int
}

func (b *brokenMemory) Save(ctx context.Context, i core.Item) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.left > 0 {
		b.left--
		return 0, errors.New("disk full")
	}
	return b.Memory.Save(ctx, i)
}

func TestStorageTrouble(t *testing.T) {
	f := newFake(t)
	defer f.start(agent(&brokenMemory{Memory: &coretest.FakeMemory{}, left: 3}, nil))()
	f.write("Remember to buy lamp oil")
	f.settled()
	got := f.replies()
	if len(got) != 2 || !strings.Contains(got[0], "keep trying") || !strings.HasPrefix(got[1], "Saved as 1.") {
		t.Errorf("got %q", got)
	}
}

func TestLongAnswer(t *testing.T) {
	memory := &coretest.FakeMemory{}
	for range 5 {
		save(t, memory, "lamp "+strings.Repeat("Ջահ 💡 ", 300))
	}
	f := newFake(t)
	defer f.start(agent(memory, nil))()
	f.write("/find lamp")
	f.settled()
	got := f.replies()
	if len(got) < 3 || strings.Count(strings.Join(got, " "), "💡") != 1500 {
		t.Errorf("got %d messages with %d lamps, want all 1500", len(got), strings.Count(strings.Join(got, " "), "💡"))
	}
}

func TestSplit(t *testing.T) {
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"", nil},
		{"short", []string{"short"}},
		{"0123456789", []string{"0123456789"}},
		{"01234567890", []string{"0123456789", "0"}},
		{"line one\nline two", []string{"line one", "line two"}},
		{"two words here", []string{"two words", "here"}},
		{"💡💡💡💡💡💡", []string{"💡💡💡💡💡", "💡"}},
	} {
		if got := split(tc.text, 10); !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestTokenStaysOut(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("a redirect was followed to %s, coming from %s", r.URL, r.Referer())
	}))
	defer elsewhere.Close()
	redirect := httptest.NewServer(http.RedirectHandler(elsewhere.URL, 307))
	defer redirect.Close()
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // only then the server notices that the other side left
		<-r.Context().Done()
	}))
	defer silent.Close()
	refuses := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
	}))
	defer refuses.Close()

	for name, api := range map[string]string{
		"nobody there": "http://127.0.0.1:1", "no such name": "http://nothing.invalid", "bad address": "http://bad host",
		"no scheme": "127.0.0.1", "redirect": redirect.URL, "silent": silent.URL, "refuses": refuses.URL,
	} {
		c, err := NewClient(api, token)
		if err != nil {
			t.Fatal(err)
		}
		err = c.once(t.Context(), 100*time.Millisecond, "getMe", nil, nil)
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: got %v, want an error without the token", name, err)
		}
	}
	for _, bad := range []string{"", "SECRET", "12345:SECRET with space", "12345:SECRET/../x", "12345:SECRET\n", "12345:%zzSECRET"} {
		if _, err := NewClient(API, bad); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("token %q: got %v, want an error without the token", bad, err)
		}
	}
}

func TestPair(t *testing.T) {
	f := newFake(t)
	f.write("written before pairing")
	var out safeBuffer
	type result struct {
		owner int64
		err   error
	}
	paired := make(chan result, 1)
	go func() {
		id, err := Pair(t.Context(), f.client(), &out)
		paired <- result{id, err}
	}()
	var code []string
	for code == nil {
		time.Sleep(time.Millisecond)
		code = regexp.MustCompile(`https://t\.me/lamp_bot\?start=(\S+)`).FindStringSubmatch(out.String())
	}
	f.add(stranger, stranger, "/start", false)
	f.add(stranger, stranger, "/start WRONG", false)
	f.add(owner, -1000, "/start "+code[1], false) // in a group, where others see it
	f.settled()
	f.write("/start " + strings.ToLower(code[1]))
	got := <-paired
	if got.err != nil || got.owner != owner {
		t.Fatalf("got %+v, want account %d", got, owner)
	}
	if strings.Contains(out.String(), "SECRET") {
		t.Error("the token is on the screen")
	}
	if len(f.queue) != 0 {
		t.Errorf("the code is still waiting for the bot: %v", f.queue)
	}
	if replies := f.replies(); len(replies) != 1 || !strings.HasPrefix(replies[0], "Paired.") {
		t.Errorf("got %q", replies)
	}
}

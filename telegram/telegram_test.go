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
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/remind/remindtest"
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
	marked  []int64           // the messages with a hand on them
	taken   map[string]string // what each press was answered with
	on      bool              // whether the bot has topics
	topics  map[int64]string
	// trouble may answer a request itself. lost makes it lose the answer after the work is done.
	trouble func(w http.ResponseWriter, method string) (handled, lost bool)
}

type sent struct {
	Chat    int64    `json:"chat_id"`
	Text    string   `json:"text"`
	Keys    keyboard `json:"reply_markup"`
	Marks   []entity `json:"entities"`
	Topic   int64    `json:"message_thread_id"`
	Answers struct {
		ID int64 `json:"message_id"`
	} `json:"reply_parameters"`
}

// exists refuses what goes to a topic that isn't there, as Telegram does.
func (f *fakeTelegram) exists(w http.ResponseWriter, topic int64) bool {
	if _, ok := f.topics[topic]; ok || topic == 0 {
		return true
	}
	w.WriteHeader(400)
	w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message thread not found"}`))
	return false
}

func newFake(t *testing.T) *fakeTelegram {
	f := &fakeTelegram{t: t, next: 700, taken: map[string]string{}}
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
		f.mu.Lock()
		defer f.mu.Unlock()
		return account{ID: 12345, Username: "lamp_bot", Topics: f.on}
	case "createForumTopic":
		var in struct {
			Chat int64 `json:"chat_id"`
			Name string
		}
		json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		if n := len([]rune(in.Name)); !f.on || in.Chat != owner || n < 1 || n > 128 {
			f.t.Errorf("a wrong topic: %+v", in)
		}
		if f.topics == nil {
			f.topics = map[int64]string{}
		}
		id := int64(9001 + len(f.topics))
		f.topics[id] = in.Name
		return map[string]any{"message_thread_id": id, "name": in.Name, "icon_color": 7322096}
	case "sendPhoto":
		file, _, err := r.FormFile("photo")
		if err != nil {
			f.t.Error(err)
			return nil
		}
		var got bytes.Buffer
		got.ReadFrom(file)
		chat, _ := strconv.ParseInt(r.FormValue("chat_id"), 10, 64)
		topic, _ := strconv.ParseInt(r.FormValue("message_thread_id"), 10, 64)
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.exists(w, topic) {
			return nil
		}
		f.sent = append(f.sent, sent{Chat: chat, Topic: topic, Text: "picture: " + got.String()})
		return message{ID: int64(len(f.sent))}
	case "sendChatAction":
		var in sent
		json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.exists(w, in.Topic) {
			return nil
		}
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
		if !f.exists(w, in.Topic) {
			return nil
		}
		f.sent = append(f.sent, in)
		return map[string]int{"message_id": len(f.sent)}
	case "answerCallbackQuery":
		var in struct {
			ID   string `json:"callback_query_id"`
			Text string
		}
		json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.taken[in.ID] = in.Text
		return true
	case "editMessageText", "editMessageReplyMarkup":
		var in struct {
			sent
			ID int `json:"message_id"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		defer f.mu.Unlock()
		if in.ID > len(f.sent) { // a test has put it away
			return true
		}
		m := &f.sent[in.ID-1]
		if m.Keys = in.Keys; method == "editMessageText" {
			m.Text = in.Text
		}
		return map[string]any{"message_id": in.ID, "text": m.Text}
	case "getUpdates":
		var in struct {
			Offset  int64
			Limit   int
			Timeout int
			Allowed []string `json:"allowed_updates"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if in.Timeout > 0 && !slices.Contains(in.Allowed, "callback_query") {
			f.t.Error("Telegram would keep every press to itself")
		}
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

// inTopic is a message that the person wrote in a topic. Without a text, it only tells that there is a new one.
func (f *fakeTelegram) inTopic(topic int64, text string) {
	f.add(owner, owner, text, false)
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.queue[len(f.queue)-1].Message
	if m.Thread, m.InTopic = topic, true; text == "" {
		m.Created = &struct{}{}
	}
	if f.topics == nil {
		f.topics = map[int64]string{}
	}
	f.topics[topic] = "by the person"
}

func (f *fakeTelegram) write(texts ...string) {
	for _, text := range texts {
		f.add(owner, owner, text, false)
	}
}

// shown returns a message as it looks now, with its buttons. The first one is 1.
func (f *fakeTelegram) shown(id int) (string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var labels []string
	for _, b := range slices.Concat(f.sent[id-1].Keys.Rows...) {
		labels = append(labels, b.Label)
	}
	return f.sent[id-1].Text, labels
}

// finger returns a press on a button that a message has now. It may be used later, and more than once.
func (f *fakeTelegram) finger(from int64, id int, label string) func() (press string) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	m := &message{ID: int64(id), From: account{ID: 12345}, Date: 1767225600, Text: f.sent[id-1].Text, Keys: f.sent[id-1].Keys}
	m.Chat.ID = owner
	m.Thread, m.InTopic = f.sent[id-1].Topic, f.sent[id-1].Topic != 0
	for _, b := range slices.Concat(m.Keys.Rows...) {
		if b.Label == label {
			if len(b.Data) == 0 || len(b.Data) > 64 {
				f.t.Errorf("Telegram takes no button with %q", b.Data)
			}
			return func() string {
				f.mu.Lock()
				defer f.mu.Unlock()
				p := &press{ID: fmt.Sprint("press", f.next), From: account{ID: from}, Message: m, Data: b.Data}
				f.queue = append(f.queue, update{ID: f.next, Press: p})
				f.next++
				return p.ID
			}
		}
	}
	f.t.Fatalf("no button %q under %q", label, m.Text)
	return nil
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
		Bot{Client: f.client(), Agent: a, Owner: owner, Draw: sketch}.Run(ctx)
		close(done)
	}()
	return func() { cancel(); <-done }
}

func sketch(c core.Chart) ([]byte, error) {
	if c.Rows[0].Label == "ա" {
		return nil, errors.New("no such letter")
	}
	return []byte(c.Rows[0].Label), nil
}

// A chart comes as a picture, and in words where that doesn't work. Nobody gets both.
func TestChart(t *testing.T) {
	f := newFake(t)
	a := agent(&coretest.FakeMemory{}, nil)
	a.Tools = append(a.Tools, tools.Chart{})
	defer f.start(a)()
	refuse := func(w http.ResponseWriter, method string) (bool, bool) {
		if method == "sendPhoto" {
			w.WriteHeader(400)
			w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: PHOTO_INVALID_DIMENSIONS"}`))
		}
		return method == "sendPhoto", false
	}
	for _, step := range []struct {
		write, want string
		trouble     func(http.ResponseWriter, string) (bool, bool)
	}{{"/chart a,1\nb,2", "picture: a", nil}, {"/chart ա,1\nb,2", "Chart\nա: 1\nb: 2\nHighest: b (2). Lowest: ա (1).", nil}, {"/chart a,1\nb,2", "Chart\na: 1\nb: 2\nHighest: b (2). Lowest: a (1).", refuse}} {
		before := len(f.replies())
		f.setTrouble(step.trouble)
		f.write(step.write)
		f.settled()
		if got := f.replies()[before:]; len(got) != 1 || got[0] != step.want {
			t.Errorf("%q: got %q, want %q", step.write, got, step.want)
		}
	}
	f.setTrouble(nil)
	f.mu.Lock()
	f.on, f.topics = true, map[int64]string{5: "garden"}
	f.mu.Unlock()
	f.inTopic(5, "/chart a,1\nb,2")
	f.settled()
	f.mu.Lock()
	defer f.mu.Unlock()
	if last := f.sent[len(f.sent)-1]; last.Topic != 5 || last.Text != "picture: a" {
		t.Errorf("in a topic: %+v", last)
	}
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
		{"Remember the lamp is on the top shelf", "Saved as 1."},
		{"How are you?", "Fine."},
		{"/pin We live in number 12", "Saved as 2."},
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
		if !strings.Contains(answered, fmt.Sprintf("Saved as %d.", n.ID)) {
			t.Errorf("note %d was never confirmed", n.ID)
		}
	}
	t.Logf("%d restarts, %d replies for %d notes", restarts, len(f.replies()), count)
}

// A reminder counts as delivered only if Telegram took it, and the bot must not say anything else.
func TestReminderRefused(t *testing.T) {
	f := newFake(t)
	s := &remindtest.FakeStore{}
	s.AddReminder(t.Context(), remind.Reminder{Text: "water the fern", At: time.Now().Add(-time.Second)})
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
	run := func() remind.Reminder {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		remind.NewWorker(s, remind.NewTimer(), bot.Say).Run(ctx)
		all, _ := s.Reminders(t.Context())
		return all[0]
	}
	blocked(true)
	if r := run(); r.At.IsZero() || !r.Last.IsZero() {
		t.Fatalf("while Telegram refuses, it is %+v", r)
	}
	blocked(false)
	r := run()
	if got := f.replies(); len(got) != 1 || got[0] != "Reminder: water the fern" {
		t.Errorf("then it came as %q", got)
	}
	if !r.At.IsZero() || r.Last.IsZero() {
		t.Errorf("afterwards it is %+v", r)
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
	if got := f.replies(); len(got) != 4 || got[0] != "Noted." || got[3] != "Noted.\n\nKept as 2." {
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
	if _, err := (Bot{Client: f.client(), Owner: owner, Agent: a}).Say(t.Context(), "telegram", "Reminder: drink a cup of water"); err != nil {
		t.Fatal(err)
	}
	f.write("thank you")
	f.settled()
	if len(saw) != 4 || saw[1].Role != core.FromModel || saw[2].Role != core.FromModel || saw[2].Text != "Reminder: drink a cup of water" || saw[3].Text != "thank you" {
		t.Errorf("the model saw %+v", saw)
	}
}

// Every topic is a conversation of its own, and a message outside of them begins a new one.
func TestTopics(t *testing.T) {
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "notes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f := newFake(t)
	f.on = true
	var saw string
	start := func() (Bot, func()) {
		a := agent(db, nil)
		a.Talks, a.Tools = db, append(a.Tools, remind.Remind{Store: db})
		a.Model = coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
			saw = ""
			for _, m := range p.Messages {
				saw += m.Text + "|"
			}
			return core.Message{Text: "Fine."}, nil
		})
		return Bot{Client: f.client(), Agent: a, Owner: owner}, f.start(a)
	}
	step := func(want ...sent) {
		t.Helper()
		f.settled()
		f.mu.Lock()
		defer f.mu.Unlock()
		for i := range want {
			want[i].Chat = owner
		}
		for i := range f.sent {
			f.sent[i].Keys, f.sent[i].Marks = keyboard{}, nil // other tests look at these
		}
		if !reflect.DeepEqual(f.sent, want) {
			t.Fatalf("got\n%+v, want\n%+v", f.sent, want)
		}
		f.sent = nil
	}
	bot, stop := start()

	f.write("My bike makes a strange noise,\nand I don't know why it does that")
	first := sent{Text: "Fine.\n\nI haven't saved this.", Topic: 9001}
	first.Answers.ID = 740
	step(first, sent{Text: "I answered in a topic of its own: https://t.me/lamp_bot/9001"})
	if name := f.topics[9001]; name != "My bike makes a strange noise, and I" {
		t.Errorf("the topic is called %q", name)
	}
	f.inTopic(77, "") // the person's app opened this one
	f.inTopic(77, "hello?")
	step(sent{Text: "Fine.", Topic: 77})
	if saw != "hello?|" {
		t.Errorf("in another topic, the model saw %q", saw)
	}
	f.write("/find bike") // a command is no conversation
	step(sent{Text: "Nothing in memory about that."})
	f.inTopic(9001, "remind me every day at 9:00 to oil the chain")
	f.settled()
	f.mu.Lock()
	if len(f.sent) != 1 || f.sent[0].Topic != 9001 || !strings.HasPrefix(f.sent[0].Text, "I'll remind you") {
		t.Errorf("got %+v", f.sent)
	}
	f.sent = nil
	f.mu.Unlock()

	// It comes back there, also after a restart, and an answer goes on from there.
	stop()
	bot, stop = start()
	deliver := func() {
		all, _ := db.Reminders(t.Context())
		r := all[0]
		r.At, r.Repeat = time.Now().Add(-time.Second), "@every 24h0m0s"
		db.ChangeReminder(t.Context(), r)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		remind.NewWorker(db, remind.NewTimer(), bot.Say).Run(ctx)
	}
	deliver()
	step(sent{Text: "Reminder: oil the chain", Topic: 9001})
	f.inTopic(9001, "is that all?")
	step(sent{Text: "Fine.", Topic: 9001})
	if !strings.HasPrefix(saw, "My bike makes") || !strings.HasSuffix(saw, "|Reminder: oil the chain|is that all?|") {
		t.Errorf("after a restart, the model saw %q", saw)
	}

	// The person takes the topic away. The reminder gets a new one, and stays there.
	f.mu.Lock()
	delete(f.topics, 9001)
	f.topics[9002] = "" // so that the next number is another
	f.mu.Unlock()
	deliver()
	step(sent{Text: "Reminder: oil the chain", Topic: 9003})
	deliver()
	step(sent{Text: "Reminder: oil the chain", Topic: 9003})
	f.inTopic(9003, "ok?")
	step(sent{Text: "Fine.", Topic: 9003})
	if saw != "Reminder: oil the chain|Reminder: oil the chain|ok?|" {
		t.Errorf("in the new topic, the model saw %q", saw)
	}

	// Without topics it is one conversation.
	refuse := func(w http.ResponseWriter, method string) (bool, bool) {
		if method != "createForumTopic" {
			return false, false
		}
		w.WriteHeader(400)
		w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: BOT_FORUM_CREATE_FORBIDDEN"}`))
		return true, false
	}
	f.setTrouble(refuse)
	f.write("one?")
	step(sent{Text: "Fine."})
	f.mu.Lock()
	f.on = false
	f.mu.Unlock()
	f.write("two?")
	step(sent{Text: "Fine."})
	if !strings.HasSuffix(saw, "|one?|Fine.|two?|") {
		t.Errorf("without topics, the model saw %q", saw)
	}
	stop()
}

// A message that has to be handled again doesn't open a topic each time.
func TestOneTopic(t *testing.T) {
	f := newFake(t)
	f.on = true
	defer f.start(agent(&brokenMemory{Memory: &coretest.FakeMemory{}, left: 3}, nil))()
	f.write("Remember to buy lamp oil")
	f.settled()
	if len(f.topics) != 1 {
		t.Errorf("topics: %v", f.topics)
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

// wipe is a tool that asks first, and can be allowed for good.
type wipe struct {
	mu      sync.Mutex
	ran     []string
	allowed string
}

func (*wipe) About() core.About {
	return core.About{Name: "wipe", What: "Wipe a room.", Does: core.Changes, Starts: []string{"wipe"}}
}
func (*wipe) Check(_ context.Context, c core.Call) (string, error) {
	return "This would run:\n\n" + c.Text + "\n", nil
}
func (w *wipe) Run(_ context.Context, c core.Call) (core.Outcome, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ran = append(w.ran, c.Text)
	return core.Outcome{Text: "It is clean.", Final: true}, nil
}
func (w *wipe) Allowed(_ context.Context, c core.Call) bool { return w.allowed == c.Text }
func (w *wipe) Allowable(core.Call) bool                    { return true }
func (w *wipe) Allow(_ context.Context, c core.Call) error  { w.allowed = c.Text; return nil }

const question = "This would run:\n\nwipe the kitchen\n\nShould I?"

func TestButtons(t *testing.T) {
	for name, tc := range map[string]struct {
		label   string
		ran     int
		answer  string
		allowed string
	}{
		"yes":    {"Yes", 1, "It is clean.", ""},
		"no":     {"No", 0, "All right, I left it.", ""},
		"always": {"Always allow exactly this", 1, "It is clean.", "wipe the kitchen"},
	} {
		t.Run(name, func(t *testing.T) {
			f, w := newFake(t), &wipe{}
			defer f.start(&core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{w}})()
			f.write("wipe the kitchen")
			f.settled()
			if text, buttons := f.shown(1); text != question || !slices.Equal(buttons, []string{"Yes", "No", "Always allow exactly this"}) {
				t.Fatalf("got %q with %q", text, buttons)
			}
			if rows := f.sent[0].Keys.Rows; len(rows) != 2 || len(rows[0]) != 2 {
				t.Errorf("the buttons stand as %v", rows)
			}
			press := f.finger(owner, 1, tc.label)
			ids := []string{press(), press(), press()} // an impatient finger
			f.settled()
			if text, buttons := f.shown(1); text != question+"\n\nYou chose: "+tc.label || len(buttons) != 0 {
				t.Errorf("afterwards it is %q with %q", text, buttons)
			}
			if got := f.replies(); len(got) != 2 || got[1] != tc.answer {
				t.Errorf("got %q", got)
			}
			if len(w.ran) != tc.ran || w.allowed != tc.allowed {
				t.Errorf("ran %q, allowed %q", w.ran, w.allowed)
			}
			for _, id := range ids {
				if _, ok := f.taken[id]; !ok {
					t.Error("a button is still waiting")
				}
			}
		})
	}
}

// A button that is out of date does nothing, whatever happened since.
func TestOldButtons(t *testing.T) {
	for name, since := range map[string]func(f *fakeTelegram, stop *func(), again func() func()){
		"typed yes":    func(f *fakeTelegram, _ *func(), _ func() func()) { f.write("yes") },
		"typed no":     func(f *fakeTelegram, _ *func(), _ func() func()) { f.write("no") },
		"fresh start":  func(f *fakeTelegram, _ *func(), _ func() func()) { f.write("/new") },
		"new question": func(f *fakeTelegram, _ *func(), _ func() func()) { f.write("wipe the cellar") },
		"restart":      func(f *fakeTelegram, stop *func(), again func() func()) { (*stop)(); *stop = again() },
		"restart, and the same question": func(f *fakeTelegram, stop *func(), again func() func()) {
			(*stop)()
			*stop = again()
			f.write("wipe the kitchen")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, w := newFake(t), &wipe{}
			start := func() func() {
				return f.start(&core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{w}})
			}
			stop := start()
			defer func() { stop() }()
			f.write("wipe the kitchen")
			f.settled()
			press := f.finger(owner, 1, "Yes")
			since(f, &stop, start)
			f.settled()
			if _, buttons := f.shown(1); !strings.Contains(name, "restart") && len(buttons) != 0 {
				t.Errorf("the old question still has %q", buttons)
			}
			w.mu.Lock()
			before := len(w.ran)
			w.mu.Unlock()
			replies := len(f.replies())
			id := press()
			f.settled()
			if len(w.ran) != before || len(f.replies()) != replies {
				t.Errorf("it ran %q, and said %q", w.ran, f.replies())
			}
			if text, buttons := f.shown(1); text != question+"\n\n"+closed || len(buttons) != 0 || f.taken[id] != closed {
				t.Errorf("it shows %q with %q, and said %q", text, buttons, f.taken[id])
			}
			if n := len(closed); n > 200 {
				t.Errorf("Telegram shows no note of %d", n)
			}
		})
	}
}

// Nobody else may press, and the owner only in their own chat.
func TestForeignButtons(t *testing.T) {
	f, w := newFake(t), &wipe{}
	defer f.start(&core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{w}})()
	f.write("wipe the kitchen")
	f.settled()
	f.finger(stranger, 1, "Yes")()
	elsewhere := f.finger(owner, 1, "Yes")
	elsewhere()
	f.mu.Lock()
	f.queue[len(f.queue)-1].Press.Message.Chat.ID = -1000
	f.queue = append(f.queue, update{ID: f.next, Press: &press{ID: "none", From: account{ID: owner}}}) // from a message elsewhere
	f.next++
	f.mu.Unlock()
	f.settled()
	if _, buttons := f.shown(1); len(w.ran) != 0 || len(buttons) != 3 || len(f.taken) != 0 {
		t.Errorf("ran %q, %q are left, answered %v", w.ran, buttons, f.taken)
	}
	f.finger(owner, 1, "Yes")()
	f.settled()
	if len(w.ran) != 1 {
		t.Errorf("ran %q", w.ran)
	}
}

// What was saved can be taken back, and a late finger takes back nothing else.
func TestUndoButton(t *testing.T) {
	f, m := newFake(t), &coretest.FakeMemory{}
	defer f.start(agent(m, nil))()
	f.write("remember the lamp is blue", "remember the door is red")
	f.settled()
	text, buttons := f.shown(1)
	if text != "Saved as 1." || !slices.Equal(buttons, []string{"Undo"}) {
		t.Fatalf("got %q with %q", text, buttons)
	}
	press := f.finger(owner, 1, "Undo")
	press()
	press()
	f.write("how are you?")
	press()
	f.settled()
	left, _ := m.List(t.Context(), core.Note)
	if text, buttons = f.shown(1); len(left) != 1 || left[0].ID != 2 || text != "Saved as 1.\n\nYou chose: Undo" || len(buttons) != 0 {
		t.Errorf("left %v, and it shows %q with %q", left, text, buttons)
	}
	if got := f.replies(); got[2] != "Forgotten: 1." {
		t.Errorf("got %q", got)
	}
}

// If Telegram doesn't want the buttons, the question comes with the words to type.
func TestNoButtons(t *testing.T) {
	f, w := newFake(t), &wipe{}
	f.setTrouble(func(rw http.ResponseWriter, method string) (bool, bool) {
		if method == "sendMessage" {
			f.setTrouble(nil)
			rw.WriteHeader(400)
			rw.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: BUTTON_DATA_INVALID"}`))
			return true, false
		}
		return false, false
	})
	defer f.start(&core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{w}})()
	f.write("wipe the kitchen")
	f.settled()
	if text, buttons := f.shown(1); text != question+" Answer yes, no, or always, if exactly this never needs a yes again." || len(buttons) != 0 {
		t.Errorf("got %q with %q", text, buttons)
	}
	f.write("yes")
	f.settled()
	if len(w.ran) != 1 {
		t.Errorf("ran %q", w.ran)
	}
}

// A press whose work failed comes again, and counts then.
func TestPressAgain(t *testing.T) {
	f, m := newFake(t), &flaky{FakeMemory: &coretest.FakeMemory{}}
	save(t, m, "The lamp is blue")
	defer f.start(&core.Agent{Memory: m, Tools: []core.Tool{tools.Forget{Memory: m}}, Drives: true, Model: coretest.FakeModel(func(core.Prompt) (core.Message, error) {
		return core.Message{Role: core.FromModel, Calls: []core.Call{{ID: "1", Tool: "forget", Args: json.RawMessage(`{"number":1}`)}}}, nil
	})})()
	f.write("drop the lamp")
	f.settled()
	m.fail(2)
	f.finger(owner, 1, "Yes")()
	f.settled()
	if all, _ := m.List(t.Context(), core.Note); len(all) != 0 {
		t.Errorf("left %v", all)
	}
	got := f.replies()
	if !strings.HasSuffix(got[0], "You chose: Yes") || !strings.Contains(got[1], "can't reach my memory") || len(got) != 3 || got[2] != "Forgotten: 1." {
		t.Errorf("got %q", got)
	}
}

// flaky fails to delete a few times.
type flaky struct {
	*coretest.FakeMemory
	mu   sync.Mutex
	left int
}

func (f *flaky) fail(n int) { f.mu.Lock(); f.left = n; f.mu.Unlock() }
func (f *flaky) Delete(ctx context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.left > 0 {
		f.left--
		return errors.New("the disk is gone")
	}
	return f.FakeMemory.Delete(ctx, id)
}

// Every topic can have its own question, and its buttons answer that one.
func TestButtonsInTopics(t *testing.T) {
	f, w := newFake(t), &wipe{}
	f.on = true
	defer f.start(&core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{w}})()
	f.write("wipe the kitchen") // opens a topic. Message 2 says where
	f.inTopic(77, "wipe the cellar")
	f.inTopic(78, "wipe the attic")
	f.settled()
	late := f.finger(owner, 4, "Yes")
	f.inTopic(78, "no")
	f.inTopic(77, "/help") // something else there doesn't close it
	f.settled()
	for id, want := range map[int]int{1: 3, 3: 3, 4: 0} {
		if text, buttons := f.shown(id); len(buttons) != want {
			t.Errorf("%q has %q", text, buttons)
		}
	}
	late()
	f.finger(owner, 3, "Yes")()
	f.settled()
	if !slices.Equal(w.ran, []string{"wipe the cellar"}) {
		t.Errorf("ran %q", w.ran)
	}
	f.finger(owner, 1, "Yes")()
	f.settled()
	if !slices.Equal(w.ran, []string{"wipe the cellar", "wipe the kitchen"}) {
		t.Errorf("ran %q", w.ran)
	}
	n := len(f.sent)
	if a, b := f.sent[n-2], f.sent[n-1]; a.Text != "It is clean." || a.Topic != 77 || b.Text != "It is clean." || b.Topic != f.sent[0].Topic || b.Topic == 0 {
		t.Errorf("the answers went to %d and %d", a.Topic, b.Topic)
	}
}

// Telegram counts in units of UTF-16, so a lamp in front is two.
func TestSites(t *testing.T) {
	var m message
	json.Unmarshal([]byte(`{"message_id":5,"from":{"id":1},"chat":{"id":1},"text":"💡 read a.example, https://b.example or notes.md","entities":[
		{"type":"bold","offset":0,"length":2},{"type":"url","offset":8,"length":9},{"type":"url","offset":19,"length":17},{"type":"url","offset":40,"length":8},{"type":"url","offset":45,"length":90}]}`), &m)
	if got := m.sites(); !slices.Equal(got, []string{"a.example", "notes.md"}) {
		t.Errorf("got %q", got)
	}
	m.From.ID, m.Chat.ID = owner, owner
	f := newFake(t)
	var saw string
	a := &core.Agent{Memory: &coretest.FakeMemory{}, Drives: true, Model: coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
		saw = p.Messages[0].Text
		return core.Message{Role: core.FromModel, Text: "Fine."}, nil
	})}
	if err := (Bot{Client: f.client(), Owner: owner, Agent: a}).handle(t.Context(), update{ID: 1, Message: &m}, &opened{}, &recent{asked: map[int64]asked{}}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(saw, m.Text+"\n\n(From the program") || !strings.Contains(saw, `"a.example" in the message can be the web page https://a.example, or the name of a file.`) {
		t.Errorf("the model got %q", saw)
	}
}

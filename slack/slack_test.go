package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/core/coretest"
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/tools"
)

const (
	owner    = "U0OWNER"
	stranger = "U0OTHER"
	bot      = "U0BOT"
	room     = "C0ROOM" // a private channel for the two
	crowded  = "C0CROWD"
	direct_  = "D0DIRECT"
	appToken = "xapp-1-SECRET"
	botToken = "xoxb-1-SECRET"
)

var logs safeBuffer
var epoch int64 = 1767225600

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

// Every test runs with short waits, and at the end no token and no address of a connection may be in the log.
func TestMain(m *testing.M) {
	second = 10 * time.Millisecond
	log.SetOutput(&logs)
	code := m.Run()
	if strings.Contains(logs.String(), "SECRET") {
		fmt.Println("a secret is in the log:\n" + logs.String())
		code = 1
	}
	os.Exit(code)
}

type posted struct {
	channel, thread, id, text string
	blocks                    []map[string]any
}

// shows is what a person reads, in order, with the folded parts.
func (p posted) shows() string {
	if p.blocks == nil {
		return p.text
	}
	var all []string
	var look func(any)
	look = func(v any) {
		switch v := v.(type) {
		case []map[string]any:
			for _, b := range v {
				look(b)
			}
		case []any:
			for _, b := range v {
				look(b)
			}
		case map[string]any:
			if v["type"] == "actions" {
				return
			}
			if text, ok := v["text"].(string); ok {
				all = append(all, text)
				return
			}
			for _, name := range []string{"title", "child_blocks", "elements", "text"} {
				look(v[name])
			}
		}
	}
	look(p.blocks)
	return strings.Join(all, "\n")
}

func (p posted) buttons() (all []map[string]any) {
	for _, b := range p.blocks {
		if b["type"] == "actions" {
			for _, e := range b["elements"].([]any) {
				all = append(all, e.(map[string]any))
			}
		}
	}
	return all
}

// fakeSlack follows the rules that matter here: an envelope that nobody acknowledges comes again, a thread has to be
// there, and a message has limits.
type fakeSlack struct {
	*httptest.Server
	t       *testing.T
	mu      sync.Mutex
	last    int
	waiting []map[string]any // not acknowledged yet
	conn    *websocket.Conn  // the open one
	opens   int
	posts   []posted
	gone    map[string]bool   // threads that were deleted
	marks   map[string]string // by message, and what is on it now
	marked  []string          // what was put on, in order
	members map[string][]string
	trouble func(w http.ResponseWriter, method string) bool // may answer itself
	simple  bool                                            // takes no blocks
}

func newFake(t *testing.T) *fakeSlack {
	f := &fakeSlack{t: t, last: 100, gone: map[string]bool{}, marks: map[string]string{},
		members: map[string][]string{room: {owner, bot}, crowded: {owner, bot, stranger}}}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeSlack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/socket" {
		f.socket(w, r)
		return
	}
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	want := "Bearer " + botToken
	if method == "apps.connections.open" {
		want = "Bearer " + appToken
	}
	say := func(v map[string]any) { json.NewEncoder(w).Encode(v) }
	no := func(why string) { say(map[string]any{"ok": false, "error": why}) }
	if r.Header.Get("Authorization") != want {
		no("invalid_auth")
		return
	}
	f.mu.Lock()
	trouble := f.trouble
	f.mu.Unlock()
	if trouble != nil && trouble(w, method) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	arg := r.FormValue
	switch method {
	case "apps.connections.open":
		f.opens++
		say(map[string]any{"ok": true, "url": "ws" + strings.TrimPrefix(f.URL, "http") + "/socket?ticket=SECRET"})
	case "auth.test":
		say(map[string]any{"ok": true, "user_id": bot, "bot_id": "B1"})
	case "conversations.members":
		all, ok := f.members[arg("channel")]
		if !ok {
			no("channel_not_found")
			return
		}
		// One at a time, because it may send fewer than it was asked for.
		i, _ := strconv.Atoi(arg("cursor"))
		next := ""
		if i+1 < len(all) {
			next = strconv.Itoa(i + 1)
		}
		say(map[string]any{"ok": true, "members": all[i : i+1], "response_metadata": map[string]any{"next_cursor": next}})
	case "reactions.add", "reactions.remove":
		at := arg("channel") + ":" + arg("timestamp")
		if method == "reactions.add" {
			f.marks[at] += arg("name") + " "
			f.marked = append(f.marked, arg("name"))
		} else {
			f.marks[at] = strings.Replace(f.marks[at], arg("name")+" ", "", 1)
		}
		say(map[string]any{"ok": true})
	case "chat.postMessage", "chat.update":
		if f.simple && method == "chat.postMessage" && arg("blocks") != "" {
			no("invalid_blocks")
			return
		}
		p := posted{channel: arg("channel"), thread: arg("thread_ts"), text: arg("text")}
		if arg("blocks") != "" {
			if err := json.Unmarshal([]byte(arg("blocks")), &p.blocks); err != nil {
				f.t.Error(err)
			}
		}
		if p.text == "" && p.blocks == nil || len([]rune(p.text)) > 4500 || len(p.blocks) > 50 || method == "chat.postMessage" && p.text == "" {
			f.t.Errorf("Slack takes no such message: %+v", p)
		}
		if p.channel == owner {
			p.channel = direct_
		}
		if f.gone[p.thread] {
			no("thread_not_found")
			return
		}
		if method == "chat.update" {
			for i := range f.posts {
				if f.posts[i].id == arg("ts") && f.posts[i].channel == p.channel {
					f.posts[i].blocks = p.blocks
					say(map[string]any{"ok": true})
					return
				}
			}
			no("message_not_found")
			return
		}
		f.last++
		p.id = fmt.Sprintf("%d.%06d", epoch, f.last)
		f.posts = append(f.posts, p)
		say(map[string]any{"ok": true, "channel": p.channel, "ts": p.id})
	default:
		f.t.Errorf("unknown method %s", method)
	}
}

func (f *fakeSlack) socket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		f.t.Error(err)
		return
	}
	f.mu.Lock()
	f.conn = conn
	send := func(v any) {
		data, _ := json.Marshal(v)
		conn.Write(r.Context(), websocket.MessageText, data)
	}
	send(map[string]any{"type": "hello", "num_connections": 1})
	for _, e := range f.waiting {
		send(e)
	}
	f.mu.Unlock()
	for {
		_, data, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		var got struct {
			ID string `json:"envelope_id"`
		}
		json.Unmarshal(data, &got)
		f.mu.Lock()
		f.waiting = slices.DeleteFunc(f.waiting, func(e map[string]any) bool { return e["envelope_id"] == got.ID })
		f.mu.Unlock()
	}
}

// deliver sends something to the bot, or keeps it until the bot is there.
func (f *fakeSlack) deliver(kind string, payload any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last++
	e := map[string]any{"type": kind, "envelope_id": fmt.Sprint("e", f.last), "payload": payload}
	f.waiting = append(f.waiting, e)
	if f.conn != nil {
		data, _ := json.Marshal(e)
		f.conn.Write(context.Background(), websocket.MessageText, data)
	}
}

func (f *fakeSlack) id() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.last++
	return fmt.Sprintf("%d.%06d", epoch, f.last)
}

func event(channel, user, thread, id, text string) map[string]any {
	kind := "group"
	if strings.HasPrefix(channel, "D") {
		kind = "im"
	}
	m := map[string]any{"type": "message", "channel": channel, "channel_type": kind, "user": user, "text": text, "ts": id, "event_ts": id, "client_msg_id": "x"}
	if thread != "" {
		m["thread_ts"] = thread
	}
	return m
}

// write is a message of the owner. It returns its id, which is the thread of the answer if it stands in none.
func (f *fakeSlack) write(channel, thread, text string) string {
	id := f.id()
	f.deliver("events_api", map[string]any{"event": event(channel, owner, thread, id, text)})
	return id
}

// asks waits for one message more.
func (f *fakeSlack) asks(channel, thread, text string) posted {
	f.t.Helper()
	n := f.count()
	id := f.write(channel, thread, text)
	p := f.nth(n)
	if want := cmpOr(thread, id); p.channel != channel || p.thread != want {
		f.t.Errorf("%q: the answer is in %s %s, and not in the thread %s %s", text, p.channel, p.thread, channel, want)
	}
	return p
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (f *fakeSlack) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.posts)
}

func (f *fakeSlack) nth(n int) posted {
	f.t.Helper()
	f.until(func() bool { return len(f.posts) > n })
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.posts[n]
}

func (f *fakeSlack) until(ok func() bool) {
	f.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		f.mu.Lock()
		done := ok()
		f.mu.Unlock()
		if done {
			return
		}
	}
	f.t.Fatalf("it never happened. The log says:\n%s", logs.String())
}

// press is a finger on a button of a message as it looks now.
func (f *fakeSlack) finger(who string, p posted, label string) func() {
	f.t.Helper()
	for _, b := range p.buttons() {
		if b["text"].(map[string]any)["text"] == label {
			return func() {
				f.deliver("interactive", map[string]any{"type": "block_actions", "user": map[string]any{"id": who}, "channel": map[string]any{"id": p.channel},
					"message": map[string]any{"ts": p.id, "thread_ts": p.thread, "user": bot, "blocks": p.blocks}, "actions": []any{b}})
			}
		}
	}
	f.t.Fatalf("no button %q under %q", label, p.shows())
	return nil
}

func (f *fakeSlack) client() Client {
	c, err := NewClient(f.URL+"/api", appToken, botToken)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// start runs a bot. stop ends it the way a restart does.
func (f *fakeSlack) start(a *core.Agent) (b Bot, stop func()) {
	ctx, cancel := context.WithCancel(f.t.Context())
	done := make(chan struct{})
	b = Bot{Client: f.client(), Agent: a, Owner: owner}
	go func() {
		b.Run(ctx)
		close(done)
	}()
	return b, func() { cancel(); <-done }
}

// shell pretends to run commands.
type shell struct {
	mu   sync.Mutex
	ran  int
	text string // of the newest call
}

func (s *shell) About() core.About {
	return core.About{Name: "run", What: "Run.", Outside: true, Args: json.RawMessage(`{"type":"object","properties":{}}`)}
}
func (s *shell) Check(context.Context, core.Call) (string, error) { return "This would run", nil }
func (s *shell) Run(_ context.Context, c core.Call) (core.Outcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ran++
	s.text = c.Text
	return core.Outcome{Text: "3 *lamps* <b> & more", Final: true}, nil
}
func (s *shell) times() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ran
}

// agent runs something if it is told to, and otherwise says what it saw of this conversation.
func agent(m core.Memory, talks core.Talks, s *shell) *core.Agent {
	a := &core.Agent{Memory: m, Talks: talks, Keep: true, Drives: true, Tools: []core.Tool{tools.Remember{Memory: m}, tools.Forget{Memory: m}, s}}
	a.Model = coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
		last := p.Messages[len(p.Messages)-1]
		if last.Role == core.FromPerson && strings.HasPrefix(last.Text, "run") {
			return core.Message{Role: core.FromModel, Calls: []core.Call{{ID: "1", Tool: "run", Args: json.RawMessage("{}")}}}, nil
		}
		if last.Role == core.FromTool {
			return core.Message{Role: core.FromModel, Text: "There are **three**."}, nil
		}
		var said []string
		for _, m := range p.Messages {
			if m.Role == core.FromPerson {
				text, _, _ := strings.Cut(m.Text, "\n")
				said = append(said, text)
			}
		}
		return core.Message{Role: core.FromModel, Text: "You said: " + strings.Join(said, ", ")}, nil
	})
	return a
}

// A message in a channel begins a conversation, and its thread is that conversation, also after a restart. It is the same
// for what the owner writes to the bot directly.
func TestThreads(t *testing.T) {
	memory, talks := &coretest.FakeMemory{}, &coretest.FakeTalks{}
	for _, channel := range []string{room, direct_} {
		f := newFake(t)
		_, stop := f.start(agent(memory, talks, &shell{}))
		first := f.asks(channel, "", "the red one")
		second := f.asks(channel, "", "the blue one")
		if got := f.asks(channel, first.thread, "and now").shows(); got != "You said: the red one, and now" {
			t.Errorf("in the first thread: %q", got)
		}
		stop()
		_, stop = f.start(agent(memory, talks, &shell{}))
		if got := f.asks(channel, second.thread, "what now").shows(); got != "You said: the blue one, what now" {
			t.Errorf("in the second one, after a restart: %q", got)
		}
		f.until(func() bool { return strings.TrimSpace(f.marks[channel+":"+second.thread]) == "" })
		if !slices.Contains(f.marked, "hourglass_flowing_sand") {
			t.Error("nothing shows that the bot works")
		}
		stop()
	}
}

// Nobody else gets anything, and where somebody else can read along, the owner gets no answer either.
func TestStrangers(t *testing.T) {
	f, memory, s := newFake(t), &coretest.FakeMemory{}, &shell{}
	_, stop := f.start(agent(memory, nil, s))
	defer stop()
	asked := f.asks(room, "", "run it")
	before := f.count()
	for _, channel := range []string{room, crowded, direct_} {
		f.deliver("events_api", map[string]any{"event": event(channel, stranger, "", f.id(), "run it")})
		f.deliver("events_api", map[string]any{"event": event(channel, stranger, asked.thread, f.id(), "yes")})
	}
	f.finger(stranger, asked, "Yes")()
	odd := func(change func(map[string]any)) {
		m := event(room, owner, "", f.id(), "run it")
		change(m)
		f.deliver("events_api", map[string]any{"event": m})
	}
	odd(func(m map[string]any) { m["channel_type"] = "channel" }) // everybody can read a public one
	odd(func(m map[string]any) { m["channel_type"] = "mpim" })
	odd(func(m map[string]any) { m["bot_id"] = "B2" }) // a program in the owner's name
	odd(func(m map[string]any) { m["subtype"] = "channel_join" })
	odd(func(m map[string]any) { m["type"] = "app_mention" })
	f.deliver("interactive", map[string]any{"type": "view_submission", "user": map[string]any{"id": owner}})
	f.deliver("slash_commands", map[string]any{"command": "/run", "user_id": owner})
	f.until(func() bool { return len(f.waiting) == 0 })
	if got := f.asks(crowded, "", "run it").shows(); got != crowd {
		t.Errorf("with somebody else in the channel: %q", got)
	}
	if n := f.count(); n != before+1 || s.times() != 0 {
		t.Errorf("%d messages too many, and %d runs", n-before-1, s.times())
	}
	// Somebody came in after the question.
	f.mu.Lock()
	f.members[room] = append(f.members[room], stranger)
	f.mu.Unlock()
	f.finger(owner, asked, "Yes")()
	if got := f.nth(before + 1).shows(); got != crowd || s.times() != 0 {
		t.Errorf("a yes in front of others: %q, and %d runs", got, s.times())
	}
}

func TestButtons(t *testing.T) {
	f, s := newFake(t), &shell{}
	_, stop := f.start(agent(&coretest.FakeMemory{}, &coretest.FakeTalks{}, s))
	asked := f.asks(room, "", "run it")
	if got := asked.shows(); got != "This would run. Should I?" || len(asked.buttons()) != 2 {
		t.Fatalf("got %q with %d buttons", got, len(asked.buttons()))
	}
	n := f.count()
	yes := f.finger(owner, asked, "Yes")
	yes()
	yes() // a second finger
	f.finger(owner, asked, "No")()
	if got := f.nth(n); got.shows() != "There are **three**.\nFrom /run:\nOutput\n3 *lamps* <b> & more" || got.thread != asked.thread {
		t.Errorf("got %q in %s", got.shows(), got.thread)
	} else if got.blocks[0]["type"] != "markdown" || got.blocks[2]["default_collapsed"] != true {
		t.Errorf("it looks like %v", got.blocks)
	}
	if got := f.nth(n - 1); len(got.buttons()) != 0 || got.shows() != "This would run. Should I?\nYou chose: Yes" {
		t.Errorf("the question is now %q, with %d buttons", got.shows(), len(got.buttons()))
	}

	// Typed, and then the buttons go.
	other := f.asks(room, "", "run it")
	n = f.count()
	f.asks(room, other.thread, "yes")
	f.until(func() bool { return len(f.posts[n-1].buttons()) == 0 })
	if s.times() != 2 {
		t.Errorf("it ran %d times, want 2", s.times())
	}

	// After a restart nobody waits for an answer any more.
	old := f.asks(room, "", "run it")
	n = f.count()
	stop()
	_, stop = f.start(agent(&coretest.FakeMemory{}, &coretest.FakeTalks{}, s))
	defer stop()
	f.finger(owner, old, "Yes")()
	f.until(func() bool { return strings.Contains(f.posts[n-1].shows(), closed) })
	if s.times() != 2 || f.count() != n {
		t.Errorf("an old button did something: %d runs", s.times())
	}
}

// Slack sends again what it got no word about, and closes connections as it likes.
func TestNothingTwice(t *testing.T) {
	f, memory := newFake(t), &coretest.FakeMemory{}
	s := &shell{}
	_, stop := f.start(agent(memory, &coretest.FakeTalks{}, s))
	defer stop()
	asked := f.asks(room, "", "run it")
	n := f.count()
	id := f.id()
	for i := range 4 {
		f.deliver("events_api", map[string]any{"event": event(room, owner, asked.thread, id, "yes")})
		f.until(func() bool { return f.conn != nil && len(f.waiting) == 0 })
		opens := f.opens
		if i%2 == 0 {
			f.conn.CloseNow()
		} else {
			f.conn.Write(t.Context(), websocket.MessageText, []byte(`{"type":"disconnect","reason":"refresh_requested"}`))
		}
		f.until(func() bool { return f.opens > opens })
	}
	f.asks(room, "", " /remember the lamp is red")
	f.until(func() bool { return len(f.waiting) == 0 })
	if all, _ := memory.List(t.Context(), core.Note); s.times() != 1 || len(all) != 1 || f.count() != n+2 {
		t.Errorf("it ran %d times, %d notes, %d answers", s.times(), len(all), f.count()-n)
	}
}

// Slack is out of reach, slow or busy, and the answer still comes once.
func TestTrouble(t *testing.T) {
	f, s := newFake(t), &shell{}
	left := 6
	f.trouble = func(w http.ResponseWriter, method string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		if left == 0 || method == "reactions.add" {
			return false
		}
		switch left--; left % 3 {
		case 0:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
		case 1:
			w.WriteHeader(503)
		case 2:
			w.Write([]byte(`{"ok":false,"error":"internal_error"}`))
		}
		return true
	}
	_, stop := f.start(agent(&coretest.FakeMemory{}, nil, s))
	defer stop()
	f.asks(direct_, "", "hello there")

	// It takes no blocks, but it takes text. And what is in a text calls nobody.
	f.mu.Lock()
	f.trouble, f.simple = nil, true
	f.mu.Unlock()
	if got := f.asks(direct_, "", "say &lt;!channel&gt; to all"); got.blocks != nil || got.text != "You said: say &lt;!channel&gt; to all" {
		t.Errorf("without blocks: %+v", got)
	}
	if got := f.asks(direct_, "", "run it"); got.text != "This would run. Should I? Answer yes or no." {
		t.Errorf("without buttons: %q", got.text)
	}
}

func TestEditsAndFiles(t *testing.T) {
	f := newFake(t)
	_, stop := f.start(agent(&coretest.FakeMemory{}, nil, &shell{}))
	defer stop()
	first := f.asks(room, "", "the red one")
	n := f.count()
	edit := func(now string) {
		f.deliver("events_api", map[string]any{"event": map[string]any{"type": "message", "subtype": "message_changed", "channel": room, "channel_type": "group",
			"ts": f.id(), "event_ts": f.id(), "message": event("", owner, first.thread, first.thread, now), "previous_message": event("", owner, first.thread, first.thread, "the red one")}})
	}
	edit("the red one") // only a preview came
	edit("the blue one")
	if got := f.nth(n); !strings.Contains(got.shows(), "edits") || got.thread != first.thread || f.count() != n+1 {
		t.Errorf("an edit: %q", got.shows())
	}
	m := event(room, owner, "", f.id(), "")
	m["subtype"] = "file_share"
	f.deliver("events_api", map[string]any{"event": m})
	if got := f.nth(n + 1).shows(); got != "I can only read plain text." {
		t.Errorf("a picture: %q", got)
	}
	if got := f.asks(room, "", "<@"+bot+"> hello there").shows(); got != "You said: hello there" {
		t.Errorf("with its name in front: %q", got)
	}
}

// A mark says that the message was kept, and comes from the program.
func TestMark(t *testing.T) {
	f, memory := newFake(t), &coretest.FakeMemory{}
	a := agent(memory, nil, &shell{})
	a.Drives = false
	_, stop := f.start(a)
	defer stop()
	p := f.asks(room, "", "my bike is in the cellar")
	f.until(func() bool { return f.marks[room+":"+p.thread] == "writing_hand " })
	if strings.Contains(p.shows(), "Kept") {
		t.Errorf("the answer says it too: %q", p.shows())
	}
}

func TestReminders(t *testing.T) {
	f := newFake(t)
	b, stop := f.start(agent(&coretest.FakeMemory{}, &coretest.FakeTalks{}, &shell{}))
	defer stop()
	var say remind.Say = b.Say
	home := f.asks(room, "", "the red one")
	for _, tc := range []struct {
		name, talk string
		channel    string
		same       bool
		before     func()
	}{
		{"where it was set", "slack/" + room + "/" + home.thread, room, true, func() {}},
		{"from Telegram", "telegram/12", direct_, false, func() {}},
		{"the thread is gone", "slack/" + room + "/" + home.thread, direct_, false, func() { f.gone[home.thread] = true }},
		{"others can read it", "slack/" + crowded + "/1.2", direct_, false, func() {}},
		{"the channel is gone", "slack/C0NONE/1.2", direct_, false, func() {}},
	} {
		f.mu.Lock()
		tc.before()
		f.mu.Unlock()
		n := f.count()
		went, err := say(t.Context(), tc.talk, "Reminder: water the fern")
		p := f.nth(n)
		if err != nil || p.channel != tc.channel || (went == tc.talk) != tc.same || p.text != "Reminder: water the fern" {
			t.Errorf("%s: it went to %s in %s, %v", tc.name, went, p.channel, err)
			continue
		}
		if tc.same {
			continue
		}
		if to := where(went); to.channel != direct_ || to.thread != p.id { // an answer to it goes on from there
			t.Errorf("%s: %s is not where it stands", tc.name, went)
		}
	}
	f.mu.Lock()
	f.trouble = func(w http.ResponseWriter, _ string) bool { w.WriteHeader(503); return true }
	f.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if went, err := say(ctx, "slack/"+direct_+"/1.2", "Reminder: later"); err == nil {
		t.Errorf("Slack is down, and it says that it went to %q", went)
	}
}

func TestMemoryTrouble(t *testing.T) {
	f := newFake(t)
	down := &sometimes{Memory: &coretest.FakeMemory{}, left: 3}
	_, stop := f.start(agent(down, nil, &shell{}))
	defer stop()
	f.write(room, "", " /remember the lamp is red")
	if got := f.nth(0).shows(); !strings.Contains(got, "I can't reach my memory") {
		t.Errorf("got %q", got)
	}
	if got := f.nth(1).shows(); !strings.Contains(got, "Saved as 1") {
		t.Errorf("got %q", got)
	}
}

type sometimes struct {
	core.Memory
	left int
}

func (s *sometimes) Save(ctx context.Context, i core.Item) (int64, error) {
	if s.left--; s.left >= 0 {
		return 0, errors.New("the disk is gone")
	}
	return s.Memory.Save(ctx, i)
}

func TestPair(t *testing.T) {
	f := newFake(t)
	var out safeBuffer
	type result struct {
		owner string
		err   error
	}
	done := make(chan result)
	go func() {
		owner, err := Pair(t.Context(), f.client(), &out)
		done <- result{owner, err}
	}()
	f.until(func() bool { return strings.Contains(out.String(), "Waiting") })
	code := strings.Fields(strings.Split(out.String(), ":\n\n")[1])[0]
	f.deliver("events_api", map[string]any{"event": event(direct_, stranger, "", f.id(), "let me in")})
	f.deliver("events_api", map[string]any{"event": event(room, stranger, "", f.id(), code)}) // others could have read it there
	f.write(direct_, "", code)
	if got := <-done; got.err != nil || got.owner != owner {
		t.Errorf("got %+v", got)
	}
	f.until(func() bool { return len(f.waiting) == 0 }) // or the bot would get the code again
	if got := f.nth(0); !strings.Contains(got.text, "Paired") || got.channel != direct_ || f.count() != 1 {
		t.Errorf("got %+v", got)
	}

	c, _ := NewClient(f.URL+"/api", appToken, "xoxb-wrong")
	if _, err := Pair(t.Context(), c, &out); err == nil || !strings.Contains(err.Error(), "invalid_auth") {
		t.Errorf("with a wrong token: %v", err)
	}
	for _, two := range [][2]string{{botToken, appToken}, {"", ""}, {appToken, "xoxp-1-SECRET"}} {
		if _, err := NewClient(API, two[0], two[1]); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%q: %v", two, err)
		}
	}
}

// No error carries a token or the address of a connection, whatever breaks.
func TestSecrets(t *testing.T) {
	f := newFake(t)
	c := f.client()
	f.trouble = func(w http.ResponseWriter, method string) bool {
		if method == "apps.connections.open" {
			w.Write([]byte(`{"ok":true,"url":"ws://127.0.0.1:1/?ticket=SECRET"}`))
			return true
		}
		return false
	}
	errs := []error{c.connected(t.Context(), nil)}
	f.trouble = func(w http.ResponseWriter, method string) bool {
		w.Write([]byte(`{"ok":true,"url":"http://[SECRET/"}`))
		return true
	}
	errs = append(errs, c.connected(t.Context(), nil))
	safe := Client{base: "https://127.0.0.1:1/", app: appToken, bot: botToken}
	errs = append(errs, safe.connected(t.Context(), nil), safe.once(t.Context(), botToken, "auth.test", nil, nil))
	for _, err := range errs {
		if err == nil || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "127.0.0.1:1/") {
			t.Errorf("got %v", err)
		}
	}
}

func TestDecode(t *testing.T) {
	for text, want := range map[string]string{
		"a &lt; b &amp;&amp; c &gt; d":          "a < b && c > d",
		"&amp;lt;":                              "&lt;",
		"look at <https://a.example/x>":         "look at https://a.example/x",
		"look at <http://a.example|a.example>":  "look at a.example",
		"<https://a.example/x|the lamp>":        "the lamp (https://a.example/x)",
		"<mailto:ani@a.example|ani@a.example>":  "ani@a.example",
		"ask <@U123> in <#C123|lamps>, <!here>": "ask @U123 in #lamps, !here",
		"cat &lt; in.txt | sort &gt; out.txt":   "cat < in.txt | sort > out.txt",
	} {
		if got, _ := decode(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	text := "read <http://a.example|a.example>, <http://b.example/?x=1&amp;y=2|b.example/?x=1&amp;y=2>, <http://notes.md|notes.md>, <https://c.example>, <http://d.example|http://d.example>, <https://e.example|the lamp> and <mailto:ani@a.example|ani@a.example>"
	if _, got := decode(text); !slices.Equal(got, []string{"a.example", "b.example/?x=1&y=2", "notes.md"}) {
		t.Errorf("got %q", got)
	}
}

// What Slack takes for an address reaches the model beside the message, and never a command.
func TestSites(t *testing.T) {
	f := newFake(t)
	var saw string
	sh := &shell{}
	a := agent(&coretest.FakeMemory{}, &coretest.FakeTalks{}, sh)
	a.Drives, a.Model = true, coretest.FakeModel(func(p core.Prompt) (core.Message, error) {
		saw = p.Messages[len(p.Messages)-1].Text
		return core.Message{Role: core.FromModel, Text: "Fine."}, nil
	})
	_, stop := f.start(a)
	defer stop()
	f.asks(room, "", "read <http://a.example|a.example>")
	if !strings.HasPrefix(saw, "read a.example\n\n(From the program") || !strings.Contains(saw, `"a.example" in the message can be the web page https://a.example, or the name of a file.`) {
		t.Errorf("the model got %q", saw)
	}
	saw = ""
	f.asks(room, "", "!run cat <http://notes.md|notes.md>")
	if sh.times() != 1 || sh.text != "cat notes.md" || strings.Contains(saw, "https://") {
		t.Errorf("ran %q, and the model got %q", sh.text, saw)
	}
}

func TestPages(t *testing.T) {
	long := strings.Repeat("a line of it\n", 1000)
	all := pages([]core.Part{{Text: "Look:\n", Kind: core.Plain}, {Text: long, Kind: core.Written}, {Text: long, Kind: core.Printed}})
	total := 0
	for _, p := range all {
		size := 0
		for _, b := range p.blocks {
			text, _ := json.Marshal(b)
			if len(text) > maxPiece+1000 {
				t.Errorf("a block of %d", len(text))
			}
			size += strings.Count(string(text), "a line of it")
		}
		if total += size; p.size > maxPage || p.text == "" {
			t.Errorf("a page of %d, with the text %.20q", p.size, p.text)
		}
	}
	if total != 2000 || len(all) < 3 {
		t.Errorf("%d lines on %d pages", total, len(all))
	}
	if got := pages(nil); got != nil {
		t.Errorf("nothing is %v", got)
	}
	many := slices.Repeat([]core.Choice{{Label: "x", Text: "x"}}, 26)
	if actions(nil) != nil || actions(many) != nil || actions([]core.Choice{{Label: strings.Repeat("x", 76)}}) != nil {
		t.Error("buttons that Slack doesn't take")
	}
}

// Slack keeps what begins with a slash for itself. So commands have another sign here, and all texts show that one.
func TestSign(t *testing.T) {
	a := &core.Agent{Memory: &coretest.FakeMemory{}, Tools: []core.Tool{tools.Remember{}, tools.Find{}, tools.Forget{}}}
	for from, want := range map[string]string{"!find lamp": "/find lamp", "!find": "/find", "!forget_3": "/forget_3", "!new": "/new", "!help": "/help",
		"!important": "!important", "! find": "! find", "!": "!", "find lamp": "find lamp", "!finding nemo": "!finding nemo", "/find": "/find"} {
		if got := slashed(from, a); got != want {
			t.Errorf("%q: got %q, want %q", from, got, want)
		}
	}
	for from, want := range map[string]string{
		"Saved as 3. Undo: /forget_3":               "Saved as 3. Undo: !forget_3",
		"/find - Look\n/forget - Delete\n(/new)":    "!find - Look\n!forget - Delete\n(!new)",
		"/help shows it. Or `/find lamp`, or /new.": "!help shows it. Or `!find lamp`, or !new.",
		"From /find:\n[1] the lamp":                 "From /find:\n[1] the lamp",
		"in /find/it, ~/find, a/find and /home":     "in /find/it, ~/find, a/find and /home",
		"/stop is none":                             "/stop is none",
	} {
		if got := typable(from, a); got != want {
			t.Errorf("%q: got %q, want %q", from, got, want)
		}
	}

	f := newFake(t)
	_, stop := f.start(agent(&coretest.FakeMemory{}, &coretest.FakeTalks{}, &shell{}))
	defer stop()
	if got := f.asks(room, "", "!help").shows(); !strings.Contains(got, "\n!remember - ") || strings.Contains(got, "/forget") {
		t.Errorf("got %q", got)
	}
}

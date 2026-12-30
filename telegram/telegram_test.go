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
	m := &message{From: account{ID: from, Name: "Ani"}, Date: 1767225600, Text: text}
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
func (f *fakeTelegram) start(c core.Core) (stop func()) {
	ctx, cancel := context.WithCancel(f.t.Context())
	done := make(chan struct{})
	go func() {
		Bot{Client: f.client(), Core: c, Owner: owner}.Run(ctx)
		close(done)
	}()
	return func() { cancel(); <-done }
}

type modelFunc func(ctx context.Context, user string) (string, error)

func (m modelFunc) Complete(ctx context.Context, _ string, said ...string) (string, error) {
	return m(ctx, said[len(said)-1])
}

func TestConversation(t *testing.T) {
	model := modelFunc(func(_ context.Context, user string) (string, error) {
		if strings.Contains(user, "Where is the lamp?") {
			return "On the top shelf.", nil
		}
		if user == "How are you?" {
			return "Fine.", nil
		}
		return core.NothingSaved, nil
	})
	f := newFake(t)
	defer f.start(core.Core{Memory: &coretest.FakeMemory{}, Model: model})()
	for _, step := range []struct{ write, want string }{
		{"Remember the lamp is on the top shelf", "Saved as 1. Undo: /delete_1"},
		{"How are you?", "Fine."},
		{"/pin We live in number 12", "Saved as 2. Undo: /delete_2"},
		{"Where is the lamp?", "On the top shelf.\n\nNotes that match:\n[1] 2026-01-01  The lamp is on the top shelf"},
		{"Որտե՞ղ է lamp", "Notes that match:\n[1]"},
		{"/ask shelf", "Notes that match:\n[1]"},
		{"/ask What is my shoe size?", core.NothingSaved},
		{"/save Buy oil?", "Saved as 3."},
		{"/find oil", "[3] 2026-01-01  Buy oil?"},
		{"/find nothing", core.NothingSaved},
		{"/FIND", "like this: /find lamp"},
		{"/ask", "like this: /ask"},
		{"/delete_3", "Deleted 3."},
		{"/delete 3", "There is no note 3."},
		{"/delete the lamp", "like this: /delete 12"},
		{"/etc/hosts is broken", "I don't know /etc/hosts"},
		{"/start", "I save it"},
		{"/new", "Forgotten."},
		{"", "plain text"}, // a photo or a voice message has no text
		{"/save " + strings.Repeat("a", core.MaxText+1), "Not saved: the text is longer than 2000 characters."},
		{"/save <b>5 < 6 & *stars*</b>", "Saved as 4."},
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
	c := core.Core{Memory: memory}
	c.Save(t.Context(), "The spare key is under the flowerpot", false)
	f := newFake(t)
	stop := f.start(c)
	for _, text := range []string{"/start", "Where is the key?", "/find key", "/delete 1", "I was here"} {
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
	if notes, _ := memory.Search(t.Context(), "key here", 10); len(notes) != 1 {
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
			f.write(fmt.Sprintf("lamp number%d", i))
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
		stop := f.start(core.Core{Memory: db})
		time.Sleep(time.Duration(restarts%40) * time.Millisecond)
		stop()
		db.Close()
	}
	db, err := sqlite.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	notes, err := db.Search(t.Context(), "lamp", 1000)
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

// After a quiet week Telegram may go on with lower numbers.
func TestNumbersStartLower(t *testing.T) {
	memory := &coretest.FakeMemory{}
	f := newFake(t)
	defer f.start(core.Core{Memory: memory})()
	f.write("first lamp")
	f.settled()
	time.Sleep(30 * time.Millisecond) // an empty answer or two
	f.mu.Lock()
	f.next = 5
	f.mu.Unlock()
	f.write("second lamp")
	f.settled()
	if notes, _ := memory.Search(t.Context(), "lamp", 10); len(notes) != 2 {
		t.Fatalf("got %v, want 2 notes", notes)
	}
}

func TestSlowAndStoppedModel(t *testing.T) {
	memory := &coretest.FakeMemory{}
	core.Core{Memory: memory}.Save(t.Context(), "The lamp is on the top shelf", false)

	t.Run("slow", func(t *testing.T) {
		f := newFake(t)
		defer f.start(core.Core{Memory: memory, Model: modelFunc(func(context.Context, string) (string, error) {
			time.Sleep(30 * second)
			return "On the top shelf.", nil
		})})()
		f.write("Where is the lamp?", "Remember to buy oil")
		f.settled()
		got := f.replies()
		if len(got) != 3 || !strings.Contains(got[0], "can take a minute") || !strings.HasPrefix(got[1], "On the top shelf") || !strings.HasPrefix(got[2], "Saved") {
			t.Errorf("got %q", got)
		}
		if f.actions < 2 {
			t.Errorf("typing was shown %d times", f.actions)
		}
	})

	t.Run("stopped", func(t *testing.T) {
		f := newFake(t)
		defer f.start(core.Core{Memory: memory, Model: modelFunc(func(context.Context, string) (string, error) {
			return "", errors.New("connection refused")
		})})()
		f.write("Where is the lamp?")
		f.settled()
		if got := f.replies(); len(got) != 1 || !strings.Contains(got[0], "gave no answer") || !strings.Contains(got[0], "top shelf") {
			t.Errorf("got %q", got)
		}
	})

	t.Run("restart while it thinks", func(t *testing.T) {
		f := newFake(t)
		thinking := make(chan struct{}, 1)
		stop := f.start(core.Core{Memory: memory, Model: modelFunc(func(ctx context.Context, _ string) (string, error) {
			thinking <- struct{}{}
			<-ctx.Done()
			return "", ctx.Err()
		})})
		f.write("Where is the lamp?")
		<-thinking
		stop()
		defer f.start(core.Core{Memory: memory, Model: modelFunc(func(context.Context, string) (string, error) {
			return "On the top shelf.", nil
		})})()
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

func (b *brokenMemory) Save(ctx context.Context, n core.Note) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.left > 0 {
		b.left--
		return 0, errors.New("disk full")
	}
	return b.Memory.Save(ctx, n)
}

func TestStorageTrouble(t *testing.T) {
	f := newFake(t)
	defer f.start(core.Core{Memory: &brokenMemory{Memory: &coretest.FakeMemory{}, left: 3}})()
	f.write("Buy lamp oil")
	f.settled()
	got := f.replies()
	if len(got) != 2 || !strings.Contains(got[0], "keep trying") || !strings.HasPrefix(got[1], "Saved as 1.") {
		t.Errorf("got %q", got)
	}
}

func TestLongAnswer(t *testing.T) {
	memory := &coretest.FakeMemory{}
	for range 5 {
		core.Core{Memory: memory}.Save(t.Context(), "lamp "+strings.Repeat("Ջահ 💡 ", 300), false)
	}
	f := newFake(t)
	defer f.start(core.Core{Memory: memory})()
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

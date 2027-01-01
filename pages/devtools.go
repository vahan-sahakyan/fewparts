package pages

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const maxMessage = 32 << 20 // bytes of one message from Chromium. The tree of a page is one

// names are what Chromium and its relatives are called, the smallest one first.
var names = []string{"chromium-headless-shell", "chrome-headless-shell", "chromium", "chromium-browser", "google-chrome", "google-chrome-stable"}

var errNone = errors.New("no Chromium is installed here")

func (r *Reader) program() (string, error) {
	if r.Chromium != "" {
		path, err := exec.LookPath(r.Chromium)
		if err != nil {
			return "", fmt.Errorf("%w, at least not as %s", errNone, r.Chromium)
		}
		return path, nil
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errNone
}

// flags are for a Chromium that shows one page and needs as little as it can. Above all they leave it one way out.
func flags(profile, proxy string) []string {
	return []string{
		"--headless", "--remote-debugging-pipe", "--user-data-dir=" + profile,
		// Without the second line, what is on this computer would go past the proxy. The third is for names, which Chromium
		// would look up by itself now and then, and the fourth for calls between browsers, which go past every proxy. That
		// one has had two names. See also noCalls.
		"--proxy-server=http://" + proxy,
		"--proxy-bypass-list=<-loopback>",
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp", "--webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--disable-quic",
		// One process for the page and its frames, none for parts of a window that nobody sees, no pictures, and a limit
		// for what JavaScript can fill.
		"--renderer-process-limit=1", "--disable-site-isolation-trials", "--disable-component-extensions-with-background-pages",
		"--disable-features=IsolateOrigins,site-per-process,Translate,OptimizationHints,MediaRouter,DialMediaRouteProvider,WebUIOmniboxPopup,WebUIOmniboxAimPopup,WebUIReloadButton",
		"--blink-settings=imagesEnabled=false", "--js-flags=--max-old-space-size=256", "--disable-gpu", "--mute-audio",
		"--disable-background-networking", "--disable-component-update", "--disable-default-apps", "--disable-domain-reliability", "--disable-extensions",
		"--disable-sync", "--disable-breakpad", "--disable-notifications", "--no-first-run", "--no-default-browser-check", "--no-pings", "--password-store=basic",
		"about:blank",
	}
}

// chromium is one that runs, with a pipe to it. Nothing listens on a port, so nobody else can steer it.
type chromium struct {
	cmd     *exec.Cmd
	profile string
	to      *os.File
	from    *os.File
	said    *tail // what it complained about
	event   func(message)
	ended   chan struct{} // closed when nothing comes any more

	mu      sync.Mutex
	last    int
	waiting map[int]chan message
	wrong   error
}

type message struct {
	ID      int                       `json:"id,omitempty"`
	Session string                    `json:"sessionId,omitempty"`
	Method  string                    `json:"method,omitempty"`
	Params  json.RawMessage           `json:"params,omitempty"`
	Result  json.RawMessage           `json:"result,omitempty"`
	Error   *struct{ Message string } `json:"error,omitempty"`
}

// start runs a Chromium in an empty folder of its own. event gets what it tells without being asked, one after the
// other, and must not wait for anything.
func start(program, proxy string, event func(message)) (_ *chromium, err error) {
	c := &chromium{event: event, said: &tail{}, ended: make(chan struct{}), waiting: map[int]chan message{}}
	if c.profile, err = os.MkdirTemp("", "fewparts-page-"); err != nil {
		return nil, err
	}
	theirIn, to, err := os.Pipe()
	if err != nil {
		os.RemoveAll(c.profile)
		return nil, err
	}
	from, theirOut, err := os.Pipe()
	if err != nil {
		theirIn.Close()
		to.Close()
		os.RemoveAll(c.profile)
		return nil, err
	}
	c.to, c.from = to, from
	c.cmd = exec.Command(program, flags(c.profile, proxy)...)
	c.cmd.ExtraFiles = []*os.File{theirIn, theirOut} // these are 3 and 4, where it looks for them
	c.cmd.Stderr = c.said
	c.cmd.Dir = c.profile
	c.cmd.WaitDelay = time.Second
	// It gets to know nothing from this program, above all no tokens. Its home is the folder that goes afterwards.
	c.cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + c.profile, "TMPDIR=" + c.profile, "LC_ALL=C.UTF-8", "TZ=" + os.Getenv("TZ")}
	alone(c.cmd)
	err = c.cmd.Start()
	theirIn.Close()
	theirOut.Close()
	if err != nil {
		to.Close()
		from.Close()
		os.RemoveAll(c.profile)
		return nil, fmt.Errorf("it didn't start: %w", err)
	}
	go c.listen()
	return c, nil
}

// close ends Chromium and everything that it started, and takes its folder away. It is for every end, good or bad.
func (c *chromium) close() error {
	kill(c.cmd)
	c.to.Close()
	c.from.SetReadDeadline(time.Now().Add(time.Second)) // in case something still holds the other end
	<-c.ended
	c.from.Close()
	c.cmd.Wait()
	var err error
	for range 20 { // a process of it that is just ending may still write something
		if err = os.RemoveAll(c.profile); err == nil {
			if _, gone := os.Stat(c.profile); gone != nil {
				return nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

func (c *chromium) listen() {
	r := bufio.NewReaderSize(c.from, 64<<10)
	var err error
	for err == nil {
		var raw []byte
		if raw, err = next(r); err != nil {
			break
		}
		var m message
		if err = json.Unmarshal(raw, &m); err != nil {
			break
		}
		if m.ID == 0 {
			c.event(m)
			continue
		}
		c.mu.Lock()
		answer := c.waiting[m.ID]
		delete(c.waiting, m.ID)
		c.mu.Unlock()
		if answer != nil {
			answer <- m
		}
	}
	c.mu.Lock()
	c.wrong = err
	c.mu.Unlock()
	kill(c.cmd) // it may be fine, but nobody listens to it any more
	close(c.ended)
}

var errLarge = errors.New("the page is too large")

// next reads up to the next zero byte, which ends every message.
func next(r *bufio.Reader) ([]byte, error) {
	var all []byte
	for {
		part, err := r.ReadSlice(0)
		if len(all)+len(part) > maxMessage {
			return nil, errLarge
		}
		all = append(all, part...)
		if err == nil {
			return bytes.TrimSuffix(all, []byte{0}), nil
		}
		if err != bufio.ErrBufferFull {
			return nil, err
		}
	}
}

// send asks Chromium for something and doesn't wait for the answer.
func (c *chromium) send(session, method string, params any) (int, chan message, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return 0, nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.last++
	raw, err = json.Marshal(message{ID: c.last, Session: session, Method: method, Params: raw})
	if err != nil {
		return 0, nil, err
	}
	answer := make(chan message, 1)
	c.waiting[c.last] = answer
	c.to.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = c.to.Write(append(raw, 0))
	return c.last, answer, err
}

// call asks for something and waits for the answer. result may be nil.
func (c *chromium) call(ctx context.Context, session, method string, params, result any) error {
	id, answer, err := c.send(session, method, params)
	if err != nil {
		select {
		case <-c.ended:
			return c.why()
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
			return err
		}
	}
	select {
	case m := <-answer:
		if m.Error != nil {
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(m.Result, result)
	case <-c.ended:
		return c.why()
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// why says what made it end.
func (c *chromium) why() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if errors.Is(c.wrong, errLarge) {
		return errLarge
	}
	if said := c.said.last(); said != "" {
		return errors.New("it ended by itself and said: " + said)
	}
	return errors.New("it ended by itself")
}

// tail keeps the end of what a program says.
type tail struct {
	mu   sync.Mutex
	text []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.text = append(t.text, p...)
	t.text = t.text[max(0, len(t.text)-4096):]
	return len(p), nil
}

// last is the line that says most: the one about a fatal error, or else the last one.
func (t *tail) last() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	best := ""
	for line := range strings.Lines(string(t.text)) {
		if line = tidy(line); line != "" && !strings.Contains(best, "FATAL") {
			best = line
		}
	}
	return best[:min(len(best), 300)]
}

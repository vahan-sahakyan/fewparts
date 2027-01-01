package slack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// API is Slack's own server.
const API = "https://slack.com/api"

// Client calls the Web API, https://docs.slack.dev/apis/web-api/, and listens in Socket Mode, where this program opens
// the connection, so nothing here has to be reachable from the internet. Both tokens are secret, and so is the address
// of a connection. No error from here may carry one of them.
type Client struct{ base, app, bot string }

var appShape, botShape = regexp.MustCompile(`^xapp-[A-Za-z0-9-]+$`), regexp.MustCompile(`^xoxb-[A-Za-z0-9-]+$`)

// NewClient takes the app-level token, which opens connections, and the one of the bot, which does everything else.
func NewClient(api, app, bot string) (Client, error) {
	switch {
	case !appShape.MatchString(app):
		return Client{}, errors.New("this does not look like an app-level token, which begins with xapp-")
	case !botShape.MatchString(bot):
		return Client{}, errors.New("this does not look like the token of a bot, which begins with xoxb-")
	}
	return Client{base: strings.TrimSuffix(api, "/") + "/", app: app, bot: bot}, nil
}

// refusal is an answer from Slack that says no.
type refusal struct {
	method, why string
	wait        time.Duration // not zero if it may work later
}

func (r refusal) Error() string { return "slack: " + r.method + ": " + r.why }

// refused says whether Slack took a look and said no for good.
func refused(err error) bool {
	var no refusal
	return errors.As(err, &no) && no.wait == 0
}

// A redirect would send the token somewhere else, so none is followed.
var web = http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

var second = time.Second // shorter in tests

// plain takes the address out of an error.
func plain(err error) error {
	var withAddress *url.Error
	if errors.As(err, &withAddress) {
		err = withAddress.Err
	}
	return fmt.Errorf("slack: %w", err)
}

// once sends the arguments as a form, because not every method takes JSON.
func (c Client) once(ctx context.Context, token, method string, in map[string]string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	form := url.Values{}
	for name, value := range in {
		form.Set(name, value)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+method, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("slack: bad address")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := web.Do(req)
	if err != nil {
		return plain(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return plain(err)
	}
	var answer struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if res.StatusCode == http.StatusTooManyRequests {
		wait, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		return refusal{method, "too many requests", time.Duration(max(wait, 1)) * second}
	}
	if err := json.Unmarshal(data, &answer); err != nil || !answer.OK && answer.Error == "" {
		return fmt.Errorf("slack: %s: %s, and not in the usual form", method, res.Status)
	}
	if !answer.OK {
		no := refusal{method: method, why: answer.Error}
		if slices.Contains([]string{"ratelimited", "rate_limited", "internal_error", "service_unavailable", "request_timeout"}, no.why) {
			no.wait = second
		}
		return no
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}

// call repeats until it works, ctx ends, or Slack refuses in a way that waiting does not change.
func (c Client) call(ctx context.Context, method string, in map[string]string, out any) error {
	for wait := second; ; wait = min(2*wait, 60*second) {
		err := c.once(ctx, c.bot, method, in, out)
		if err == nil || ctx.Err() != nil || refused(err) {
			return err
		}
		pause := wait
		var no refusal
		if errors.As(err, &no) {
			pause = max(pause, no.wait)
		}
		log.Printf("%v, trying again in %v", err, pause)
		sleep(ctx, pause)
	}
}

// try is for what only looks nicer, so nothing waits for it for long.
func (c Client) try(ctx context.Context, method string, in map[string]string) error {
	short, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := c.once(short, c.bot, method, in, nil)
	if err != nil && ctx.Err() == nil {
		log.Print(err)
	}
	return err
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// me is the bot's own user.
func (c Client) me(ctx context.Context) (id string, err error) {
	var out struct {
		User string `json:"user_id"`
	}
	err = c.call(ctx, "auth.test", nil, &out)
	return out.User, err
}

// members are those who are in a channel. A list can go on also when it is shorter than it may be.
func (c Client) members(ctx context.Context, channel string) (all []string, err error) {
	in := map[string]string{"channel": channel, "limit": "100"}
	for {
		var out struct {
			Members []string
			More    struct {
				Cursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := c.call(ctx, "conversations.members", in, &out); err != nil {
			return nil, err
		}
		if all = append(all, out.Members...); out.More.Cursor == "" {
			return all, nil
		}
		in["cursor"] = out.More.Cursor
	}
}

// react puts a small picture on a message, or takes it away.
func (c Client) react(ctx context.Context, how, name string, channel, ts string) error {
	return c.try(ctx, "reactions."+how, map[string]string{"channel": channel, "timestamp": ts, "name": name})
}

// envelope is what comes over a connection. Slack wants to hear soon that it has arrived.
type envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"envelope_id"`
	Reason  string          `json:"reason"`
	Payload json.RawMessage `json:"payload"`
}

// listen keeps a connection open until ctx ends. take gets everything that comes, and says whether it has it. What it
// doesn't have, Slack sends again. Slack closes every connection after some hours, and that is no trouble.
func (c Client) listen(ctx context.Context, take func(envelope) bool) {
	wait := second
	for ctx.Err() == nil {
		began := time.Now()
		err := c.connected(ctx, take)
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) > 60*second {
			wait = second
		}
		if err == nil && time.Since(began) > second { // it only wants a new one
			continue
		}
		if err != nil {
			log.Printf("%v, connecting again in %v", err, wait)
		}
		sleep(ctx, wait)
		wait = min(2*wait, 60*second)
	}
}

// connected is one connection. Without an error, Slack has asked for the next one.
func (c Client) connected(ctx context.Context, take func(envelope) bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var where struct{ URL string }
	if err := c.once(ctx, c.app, "apps.connections.open", nil, &where); err != nil {
		return err
	}
	if !strings.HasPrefix(where.URL, "wss://") && strings.HasPrefix(c.base, "https://") {
		return errors.New("slack: the connection would not be encrypted")
	}
	opening, opened := context.WithTimeout(ctx, 15*time.Second)
	conn, _, err := websocket.Dial(opening, where.URL, &websocket.DialOptions{HTTPClient: &web})
	opened()
	if err != nil {
		return plain(err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)
	go func() { // a connection can die without a word, and then nothing would ever come
		for sleep(ctx, 30*second); ctx.Err() == nil; sleep(ctx, 30*second) {
			alive, stop := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(alive)
			stop()
			if err != nil {
				conn.CloseNow()
				return
			}
		}
	}()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return plain(err)
		}
		var e envelope
		switch err := json.Unmarshal(data, &e); {
		case err != nil || e.Type == "hello":
		case e.Type == "disconnect" && e.Reason == "link_disabled":
			return errors.New("slack: Socket Mode is switched off for this app")
		case e.Type == "disconnect":
			conn.Close(websocket.StatusNormalClosure, "")
			return nil
		case e.ID != "" && take(e):
			got, _ := json.Marshal(map[string]string{"envelope_id": e.ID})
			last, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second) // also when this was the last one
			err := conn.Write(last, websocket.MessageText, got)
			stop()
			if err != nil {
				return plain(err)
			}
		}
	}
}

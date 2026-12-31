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
	"net/url"
	"regexp"
	"strings"
	"time"
)

// API is Telegram's own server.
const API = "https://api.telegram.org"

// Client calls the Bot API, https://core.telegram.org/bots/api.
// The token is part of every address, so no error from here may carry an address.
type Client struct {
	base string // ends with the token
	bot  string // the number in front of the token, which is not secret
}

var tokenShape = regexp.MustCompile(`^([0-9]+):[A-Za-z0-9_-]+$`)

func NewClient(api, token string) (Client, error) {
	parts := tokenShape.FindStringSubmatch(token)
	if parts == nil {
		return Client{}, errors.New("this does not look like a bot token, which is a number, a colon and a long code")
	}
	return Client{base: strings.TrimSuffix(api, "/") + "/bot" + token + "/", bot: parts[1]}, nil
}

// refusal is an answer from Telegram that says no.
type refusal struct {
	Code       int    `json:"error_code"`
	Text       string `json:"description"`
	Parameters struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

func (r refusal) Error() string { return fmt.Sprintf("telegram: %d %s", r.Code, r.Text) }

// A redirect would send the token somewhere else, so none is followed.
var web = http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c Client) once(ctx context.Context, slowest time.Duration, method string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, slowest)
	defer cancel()
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("telegram: bad address") // err has the address in it
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := web.Do(req)
	if err != nil {
		var withAddress *url.Error
		if errors.As(err, &withAddress) {
			err = withAddress.Err
		}
		return fmt.Errorf("telegram: %w", err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("telegram: %w", err)
	}
	var answer struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		refusal
	}
	if err := json.Unmarshal(data, &answer); err != nil || !answer.OK && answer.Code == 0 {
		return fmt.Errorf("telegram: %s, and not in the usual form", res.Status)
	}
	if !answer.OK {
		return answer.refusal
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer.Result, out)
}

var second = time.Second // shorter in tests

// call repeats until it works, ctx ends, or Telegram refuses in a way that waiting does not change.
func (c Client) call(ctx context.Context, slowest time.Duration, method string, in, out any) error {
	for wait := second; ; wait = min(2*wait, 60*second) {
		err := c.once(ctx, slowest, method, in, out)
		if err == nil || ctx.Err() != nil {
			return err
		}
		pause := wait
		var no refusal
		if errors.As(err, &no) {
			if no.Code != http.StatusTooManyRequests && no.Code < 500 {
				return err
			}
			pause = max(pause, time.Duration(no.Parameters.RetryAfter)*second)
		}
		log.Printf("%v, trying again in %v", err, pause)
		sleep(ctx, pause)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

type account struct {
	ID       int64  `json:"id"`
	Name     string `json:"first_name"`
	Username string `json:"username"`
}

type message struct {
	ID   int64   `json:"message_id"`
	From account `json:"from"`
	Chat struct {
		ID int64 `json:"id"` // in a private chat, the same as From.ID
	} `json:"chat"`
	Date int64  `json:"date"`
	Text string `json:"text"`
}

type update struct {
	ID      int64    `json:"update_id"`
	Message *message `json:"message"`
	Edited  *message `json:"edited_message"`
}

// next waits up to 50 seconds for one update. Asking with an offset tells Telegram
// to forget every update before it, so pass one only for updates that are done.
// One at a time means that a crash repeats one message at most.
func (c Client) next(ctx context.Context, offset int64) ([]update, error) {
	in := map[string]any{"limit": 1, "timeout": 50, "allowed_updates": []string{"message", "edited_message"}}
	if offset != 0 {
		in["offset"] = offset
	}
	var updates []update
	err := c.call(ctx, 65*time.Second, "getUpdates", in, &updates)
	return updates, err
}

// mark puts a writing hand on a message. Only bots and people can do that, and no text of a model.
func (c Client) mark(ctx context.Context, chat, id int64) error {
	hand := []map[string]string{{"type": "emoji", "emoji": "✍"}} // one of the few that Telegram takes
	return c.once(ctx, 5*time.Second, "setMessageReaction", map[string]any{"chat_id": chat, "message_id": id, "reaction": hand}, nil)
}

// send cuts a long text into several messages. Telegram asks for at most one a second in a chat.
func (c Client) send(ctx context.Context, chat int64, text string) error {
	for i, part := range split(text, 4096) {
		if i > 0 {
			sleep(ctx, second)
		}
		in := map[string]any{"chat_id": chat, "text": part, "link_preview_options": map[string]bool{"is_disabled": true}}
		if err := c.call(ctx, 15*time.Second, "sendMessage", in, nil); err != nil {
			return err
		}
	}
	return nil
}

// split cuts at the end of a line if it can, then at a space, then anywhere.
// It counts a character outside the basic plane, such as most emoji, as two.
func split(text string, most int) []string {
	var parts []string
	for text = strings.TrimSpace(text); text != ""; text = strings.TrimSpace(text) {
		end, size := len(text), 0
		for i, r := range text {
			size++
			if r > 0xFFFF {
				size++
			}
			if size > most {
				end = i
				break
			}
		}
		if end < len(text) {
			if i := strings.LastIndexByte(text[:end], '\n'); i > end/2 {
				end = i
			} else if i := strings.LastIndexByte(text[:end], ' '); i > end/2 {
				end = i
			}
		}
		parts = append(parts, strings.TrimSpace(text[:end]))
		text = text[end:]
	}
	return parts
}

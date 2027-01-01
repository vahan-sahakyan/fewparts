package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/vahan-sahakyan/fewparts/pieces"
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
	body, kind, err := encode(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.base+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("telegram: bad address") // err has the address in it
	}
	req.Header.Set("Content-Type", kind)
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

// photo is the one thing that JSON can't take along.
type photo struct {
	picture []byte
	with    map[string]any
}

func encode(in any) (body []byte, kind string, err error) {
	p, ok := in.(photo)
	if !ok {
		body, err = json.Marshal(in)
		return body, "application/json", err
	}
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	for name, value := range p.with {
		if err := form.WriteField(name, fmt.Sprint(value)); err != nil {
			return nil, "", err
		}
	}
	part, err := form.CreateFormFile("photo", "chart.png")
	if err != nil {
		return nil, "", err
	}
	part.Write(p.picture) // into memory, so it can't fail
	err = form.Close()    // it writes the end
	return b.Bytes(), form.FormDataContentType(), err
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
	Topics   bool   `json:"has_topics_enabled"` // only getMe tells
}

type message struct {
	ID   int64   `json:"message_id"`
	From account `json:"from"`
	Chat struct {
		ID int64 `json:"id"` // in a private chat, the same as From.ID
	} `json:"chat"`
	Date    int64    `json:"date"`
	Text    string   `json:"text"` // empty in a message with buttons that Telegram doesn't give out any more
	Keys    keyboard `json:"reply_markup"`
	Marks   []entity `json:"entities"`
	Thread  int64    `json:"message_thread_id"`
	InTopic bool     `json:"is_topic_message"`

	// Telegram tells about topics in messages, too. Nobody wrote those.
	Created  *struct{} `json:"forum_topic_created"`
	Changed  *struct{} `json:"forum_topic_edited"`
	Closed   *struct{} `json:"forum_topic_closed"`
	Reopened *struct{} `json:"forum_topic_reopened"`
}

// sites are the web addresses that Telegram has found in the text and that have no https:// in front.
func (m message) sites() (all []string) {
	text := utf16.Encode([]rune(m.Text))
	for _, e := range m.Marks {
		if e.Kind != "url" || e.Offset < 0 || e.Length < 0 || e.Offset > len(text) || e.Length > len(text)-e.Offset {
			continue
		}
		if site := string(utf16.Decode(text[e.Offset : e.Offset+e.Length])); !strings.Contains(site, "://") {
			all = append(all, site)
		}
	}
	return all
}

// keyboard is what stands under a message: rows of buttons.
type keyboard struct {
	Rows [][]button `json:"inline_keyboard"`
}

type button struct {
	Label string `json:"text"`
	Data  string `json:"callback_data"` // comes back with a press. At most 64 bytes
}

// press is a finger on a button.
type press struct {
	ID      string   `json:"id"`
	From    account  `json:"from"`
	Message *message `json:"message"` // the one with the button, so it is from the bot
	Data    string   `json:"data"`
}

func (m message) aboutTopic() bool {
	return m.Created != nil || m.Changed != nil || m.Closed != nil || m.Reopened != nil
}

func (m message) topic() int64 {
	if !m.InTopic {
		return 0
	}
	return m.Thread
}

// place is where in the chat a message goes.
type place struct {
	topic   int64 // 0 means outside of any
	answers int64 // a message that stands somewhere else, to show what this is about. 0 means none
}

func (p place) in(chat int64, more map[string]any) map[string]any {
	more["chat_id"] = chat
	if p.topic != 0 {
		more["message_thread_id"] = p.topic
	}
	return more
}

// notThere is how Telegram refuses a message to a topic that the person has deleted, among other things.
func notThere(err error) bool {
	var no refusal
	return errors.As(err, &no) && no.Code == http.StatusBadRequest
}

// me says what the bot is right now. The person can switch topics on and off at any time.
func (c Client) me(ctx context.Context) (bot account) {
	if err := c.once(ctx, 5*time.Second, "getMe", nil, &bot); err != nil && ctx.Err() == nil {
		log.Print(err)
	}
	return bot
}

const maxName = 40 // characters of a topic's name. Telegram takes 128, but a list on a phone shows few

// open makes a topic for a text. It returns 0 if that doesn't work, and then the chat is one conversation as before.
func (c Client) open(ctx context.Context, chat int64, text string) int64 {
	var new struct {
		Topic int64 `json:"message_thread_id"`
	}
	name := split(strings.Join(strings.Fields(text), " "), maxName)[0]
	if err := c.once(ctx, 10*time.Second, "createForumTopic", map[string]any{"chat_id": chat, "name": name}, &new); err != nil && ctx.Err() == nil {
		log.Print("no topic: ", err)
	}
	return new.Topic
}

func (c Client) typing(ctx context.Context, chat int64, to place) {
	c.once(ctx, 3*time.Second, "sendChatAction", to.in(chat, map[string]any{"action": "typing"}), nil)
}

type update struct {
	ID      int64    `json:"update_id"`
	Message *message `json:"message"`
	Edited  *message `json:"edited_message"`
	Press   *press   `json:"callback_query"`
}

// next waits up to 50 seconds for one update. Asking with an offset tells Telegram
// to forget every update before it, so pass one only for updates that are done.
// One at a time means that a crash repeats one message at most.
func (c Client) next(ctx context.Context, offset int64) ([]update, error) {
	in := map[string]any{"limit": 1, "timeout": 50, "allowed_updates": []string{"message", "edited_message", "callback_query"}}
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

// taken ends the waiting that Telegram shows on a button. A note comes up for a moment.
func (c Client) taken(ctx context.Context, p *press, note string) {
	c.try(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": p.ID, "text": note})
}

// close takes the buttons of a message away, and writes below it what became of them.
func (c Client) close(ctx context.Context, chat int64, m message, became string) {
	in := map[string]any{"chat_id": chat, "message_id": m.ID}
	if text := m.Text + "\n\n" + became; m.Text != "" && became != "" && len(split(text, maxText)) == 1 {
		in["text"], in["link_preview_options"] = text, noPreview
		if len(m.Marks) > 0 {
			in["entities"] = m.Marks // the new words stand behind them, so they still fit
		}
		c.try(ctx, "editMessageText", in)
		return
	}
	c.try(ctx, "editMessageReplyMarkup", in)
}

// try is for what only looks nicer, so nothing waits for it for long.
func (c Client) try(ctx context.Context, method string, in any) {
	if err := c.once(ctx, 5*time.Second, method, in, nil); err != nil && ctx.Err() == nil {
		log.Print(method, ": ", err)
	}
}

const maxText = 4096 // in one message

var noPreview = map[string]bool{"is_disabled": true}

// send cuts a long text into several messages, and returns the last one, which gets the buttons.
// Telegram asks for at most one a second in a chat.
func (c Client) send(ctx context.Context, chat int64, to place, text string, rows ...[]button) (last message, err error) {
	return c.show(ctx, chat, to, text, nil, rows)
}

// show is send for a text with marks.
func (c Client) show(ctx context.Context, chat int64, to place, text string, marks []mark, rows [][]button) (last message, err error) {
	parts := cuts(text, maxText)
	for i, part := range parts {
		if i > 0 {
			sleep(ctx, second)
		}
		in := to.in(chat, map[string]any{"text": text[part[0]:part[1]], "link_preview_options": noPreview})
		if i == 0 && to.answers != 0 {
			in["reply_parameters"] = map[string]any{"message_id": to.answers, "allow_sending_without_reply": true}
		}
		if some := within(text, marks, part[0], part[1]); len(some) > 0 {
			in["entities"] = some
		}
		if i == len(parts)-1 && len(rows) > 0 {
			in["reply_markup"] = keyboard{Rows: rows}
		}
		if err := c.call(ctx, 15*time.Second, "sendMessage", in, &last); err != nil {
			return last, err
		}
	}
	return last, nil
}

// photo sends a picture.
func (c Client) photo(ctx context.Context, chat int64, to place, picture []byte) error {
	return c.call(ctx, 60*time.Second, "sendPhoto", photo{picture, to.in(chat, map[string]any{})}, nil)
}

// split cuts a text into pieces that Telegram takes.
func split(text string, most int) (parts []string) {
	for _, at := range cuts(text, most) {
		parts = append(parts, text[at[0]:at[1]])
	}
	return parts
}

// cuts says where.
func cuts(text string, most int) [][2]int {
	return pieces.Of(text, most, func(r rune) int { return units(string(r)) })
}

package telegram

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"strings"
	"time"
)

// Pair finds out who the owner is: the one who sends the bot a code that only this terminal shows.
func Pair(ctx context.Context, c Client, out io.Writer) (owner int64, err error) {
	var bot account
	if err := c.call(ctx, 15*time.Second, "getMe", struct{}{}, &bot); err != nil {
		return 0, err
	}
	code := rand.Text()[:10]
	fmt.Fprintf(out, "The bot is @%s. Send it this message from your own Telegram account:\n\n  /start %s\n\n", bot.Username, code)
	fmt.Fprintf(out, "Or open https://t.me/%s?start=%s and press Start.\nWaiting...\n", bot.Username, code)

	var done int64
	for {
		updates, err := c.next(ctx, done)
		if err != nil {
			return 0, err
		}
		done = 0
		for _, u := range updates {
			done = u.ID + 1
			m := u.Message
			if m == nil || m.From.ID == 0 || m.From.ID != m.Chat.ID ||
				!strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(m.Text, "/start")), code) {
				continue
			}
			// Tell Telegram that this one is done, so that the running bot does not get it again.
			if err := c.call(ctx, 15*time.Second, "getUpdates", map[string]any{"offset": done, "limit": 1}, nil); err != nil {
				return 0, err
			}
			fmt.Fprintf(out, "Paired with %q, account number %d.\n", m.From.Name, m.From.ID)
			if _, err := c.send(ctx, m.From.ID, place{topic: m.topic()}, "Paired. I answer only you. Send /help to see what I can do."); err != nil {
				return 0, err
			}
			return m.From.ID, nil
		}
	}
}

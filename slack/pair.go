package slack

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"strings"
)

// Pair finds out who the owner is: the one who sends the bot a code that only this terminal shows.
func Pair(ctx context.Context, c Client, out io.Writer) (owner string, err error) {
	if _, err := c.me(ctx); err != nil {
		return "", err
	}
	code := rand.Text()[:10]
	fmt.Fprintf(out, "In Slack, open your app under Apps, and send it this message:\n\n  %s\n\nWaiting...\n", code)

	waiting, found := context.WithCancel(ctx)
	defer found()
	var to place
	c.listen(waiting, func(e envelope) bool {
		// Only directly, where nobody else can read it. Whoever knows the code is the owner.
		if m, ok := direct(e); ok && owner == "" && strings.EqualFold(strings.TrimSpace(m.Text), code) {
			owner, to = m.User, m.place(m.Channel)
			defer found()
		}
		return true
	})
	if owner == "" {
		return "", ctx.Err()
	}
	fmt.Fprintf(out, "Paired with the user %s.\n", owner)
	b := Bot{Client: c, Owner: owner}
	return owner, b.say(ctx, to, "Paired. I answer only you. Ask me what I can do. A command like /help needs a space in front of it, or Slack takes it for one of its own.")
}

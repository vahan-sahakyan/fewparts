// Inbox is the example program: it saves notes, finds them, and answers from them.
// This file reads the settings and picks the adapters. A swap is one line here.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/llm"
	"github.com/vahan-sahakyan/fewparts/sqlite"
)

const usage = `usage:
  inbox save [-pin] TEXT   save a note; a pinned one goes along with every question
  inbox find WORDS         list matching notes
  inbox ask QUESTION       answer from the notes, using the model if there is one
  inbox delete ID
  inbox backup DIR         write a checked copy into DIR and keep the newest 7
  inbox serve              HTTP on INBOX_ADDR, and the Telegram bot if there is one
  inbox telegram           connect a Telegram bot that answers only you

settings, from the environment:
  INBOX_DB       ~/.local/share/inbox/inbox.db
  INBOX_ADDR     127.0.0.1:8080
  INBOX_TOKEN    required by serve
  MODEL_URL      for example http://127.0.0.1:8081/v1; empty means no model
  MODEL_NAME, MODEL_KEY, MODEL_TIMEOUT (90s)
  MODEL_ABOUT    who the model is in a chat, for example: Your name is Ada. You run on a small server at home.
  TZ             your time zone, for example Europe/Paris, if the server runs on another
  TELEGRAM_TOKEN, TELEGRAM_OWNER   written by "inbox telegram"
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, errUsage) {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "inbox:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("usage")

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	command, args := args[0], args[1:]
	text := strings.Join(args, " ")

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if command == "telegram" && text == "" {
		return connectTelegram(ctx, filepath.Join(home, ".config/inbox.env"))
	}
	timeout, err := time.ParseDuration(env("MODEL_TIMEOUT", "90s"))
	if err != nil {
		return fmt.Errorf("MODEL_TIMEOUT: %w", err)
	}

	// The adapters. Swap one by changing its line.
	db, err := sqlite.Open(ctx, env("INBOX_DB", filepath.Join(home, ".local/share/inbox/inbox.db")))
	if err != nil {
		return err
	}
	defer db.Close()
	c := core.Core{Memory: db, About: os.Getenv("MODEL_ABOUT")}
	if url := os.Getenv("MODEL_URL"); url != "" {
		c.Model = llm.Client{URL: url, Name: os.Getenv("MODEL_NAME"), Key: os.Getenv("MODEL_KEY"), Timeout: timeout}
	}

	switch {
	case command == "save":
		flags := flag.NewFlagSet("save", flag.ContinueOnError)
		pin := flags.Bool("pin", false, "send this note along with every question")
		if err := flags.Parse(args); err != nil {
			return errUsage
		}
		id, err := c.Save(ctx, strings.Join(flags.Args(), " "), *pin)
		if err != nil {
			return err
		}
		fmt.Println("saved", id)
	case command == "find" && text != "":
		notes, err := c.Find(ctx, text)
		if err != nil {
			return err
		}
		printNotes(notes)
	case command == "ask" && text != "":
		answer, err := c.Ask(ctx, text)
		if err != nil {
			return err
		}
		if answer.ModelErr != nil {
			fmt.Fprintf(os.Stderr, "no answer from the model (%v), here are the notes:\n", answer.ModelErr)
		} else {
			fmt.Println(answer.Text)
		}
		printNotes(answer.Notes)
	case command == "delete":
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return errUsage
		}
		return c.Delete(ctx, id)
	case command == "backup" && text != "":
		path, err := db.Backup(ctx, text, 7)
		if err != nil {
			return err
		}
		fmt.Println(path)
	case command == "serve" && text == "":
		token := os.Getenv("INBOX_TOKEN")
		if token == "" {
			return errors.New("serve needs INBOX_TOKEN")
		}
		stopBot, err := startBot(ctx, c)
		if err != nil {
			return err
		}
		defer stopBot()
		stopTitles := keepTitled(ctx, c, time.Minute)
		defer stopTitles()
		return serve(ctx, env("INBOX_ADDR", "127.0.0.1:8080"), handler(c, token, db.Ping), timeout)
	default:
		return errUsage
	}
	return nil
}

// keepTitled looks for notes without a title now and then: new ones, and those the model missed while
// it was down. Not at once after a save, because the next message should not have to wait for a title.
func keepTitled(ctx context.Context, c core.Core, every time.Duration) (stop func()) {
	if c.Model == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(every):
			}
			if err := c.WriteTitles(ctx); err != nil && ctx.Err() == nil {
				log.Print("titles: ", err)
			}
		}
	}()
	return func() { cancel(); <-done }
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func printNotes(notes []core.Note) {
	for _, n := range notes {
		fmt.Printf("[%d] %s  %s\n", n.ID, n.At.Format(time.DateOnly), n.Text)
	}
}

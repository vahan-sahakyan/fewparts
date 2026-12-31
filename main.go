// Fewparts is an assistant built from the parts in this repository.
// This file reads the settings and picks the parts. A swap is one line here.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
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
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/sqlite"
	"github.com/vahan-sahakyan/fewparts/systemd"
	"github.com/vahan-sahakyan/fewparts/tools"
)

const usage = `usage:
  fewparts chat         talk to it here
  fewparts say TEXT     say one thing and print the reply
  fewparts serve        the Telegram bot, if there is one, and HTTP on FEWPARTS_ADDR
  fewparts telegram     connect a Telegram bot that answers only you
  fewparts checks       run every check from FEWPARTS_CHECKS once and show what comes out
  fewparts backup DIR   write a checked copy of the memory into DIR and keep the newest 7
  fewparts back         make the memory fit the version before this one. Stop the service first

settings, from the environment:
  FEWPARTS_DB     ~/.local/share/fewparts/memory.db
  FEWPARTS_ADDR   127.0.0.1:8080
  FEWPARTS_TOKEN  required by serve
  MODEL_URL       for example http://127.0.0.1:8081/v1; empty means no model
  MODEL_NAME, MODEL_KEY, MODEL_TIMEOUT (90s)
  MODEL_CONTEXT   how many tokens the model can read at once (2048)
  MODEL_ABOUT     who the model is, for example: Your name is Ada. You run on a small server at home.
  EMBED_URL       a model that compares meanings, for example http://127.0.0.1:8082/v1; empty means words only
  EMBED_NAME, EMBED_QUESTION, EMBED_TEXT   its name, and what it wants in front of a question and of a text
  EMBED_LEAST     how near a meaning has to be, from 0 to 1 (0.4). go test ./measure shows a good number
  EMBED_LEAST_TOOL   the same for choosing a tool (EMBED_LEAST)
  EMBED_MARGIN    how much nearer than small talk a tool has to be to run at once (0.1)
  EMBED_UNSURE    how much farther it may be and still get a question like "Should I save that?" (0)
  TOOL_CALLS      on: the model chooses the tools. off, the default: the program does, and the model fills in the rest
  KEEP_SAID       off: keep only what you save, and say so. Otherwise what you tell the bot is kept, and a later conversation can find it
  REMIND_ALARM    systemd: the system wakes the program for the next reminder. Empty: the program does it itself
  FEWPARTS_CHECKS the looks at this machine that it may take, see recipes/checks.md (~/.config/fewparts-checks.json, if there is one)
  TZ              your time zone, for example Europe/Paris, if the server runs on another
  TELEGRAM_TOKEN, TELEGRAM_OWNER   written by "fewparts telegram"
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, context.Canceled) {
		if errors.Is(err, errUsage) {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "fewparts:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("usage")

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	command, text := args[0], strings.Join(args[1:], " ")

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if command == "telegram" && text == "" {
		return connectTelegram(ctx, filepath.Join(home, ".config/fewparts.env"))
	}

	path := env("FEWPARTS_DB", filepath.Join(home, ".local/share/fewparts/memory.db"))
	if command == "back" && text == "" {
		return sqlite.Back(ctx, path)
	}

	var checks []tools.Check
	if command != "backup" { // which has to work with a mistake in the list, too
		if checks, err = loadChecks(filepath.Join(home, ".config/fewparts-checks.json")); err != nil {
			return err
		}
	}

	if command == "checks" && text == "" { // it leaves the memory alone
		return tryChecks(ctx, os.Stdout, checks)
	}

	// The parts. Swap one by changing its line.
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	model, timeout, room, err := pickModel()
	if err != nil {
		return err
	}
	var pick *core.ByMeaning
	if url := os.Getenv("EMBED_URL"); url != "" {
		least, err := strconv.ParseFloat(env("EMBED_LEAST", "0.4"), 64)
		if err != nil {
			return fmt.Errorf("EMBED_LEAST: %w", err)
		}
		leastTool, err := strconv.ParseFloat(env("EMBED_LEAST_TOOL", fmt.Sprint(least)), 64)
		if err != nil {
			return fmt.Errorf("EMBED_LEAST_TOOL: %w", err)
		}
		db.Least, db.Meaning = least, &llm.Embedder{
			Client:   llm.Client{URL: url, Name: os.Getenv("EMBED_NAME"), Timeout: 20 * time.Second},
			Question: os.Getenv("EMBED_QUESTION"), Text: os.Getenv("EMBED_TEXT"),
		}
		margin, err := strconv.ParseFloat(env("EMBED_MARGIN", "0.1"), 64)
		if err != nil {
			return fmt.Errorf("EMBED_MARGIN: %w", err)
		}
		unsure, err := strconv.ParseFloat(env("EMBED_UNSURE", "0"), 64)
		if err != nil {
			return fmt.Errorf("EMBED_UNSURE: %w", err)
		}
		pick = &core.ByMeaning{Meaning: db.Meaning, Least: leastTool, Margin: margin, Unsure: unsure}
	}
	worker := remind.NewWorker(db, remind.NewTimer(), nil) // the bot gives it a voice
	// Every way in gets an agent of its own, which is a conversation of its own.
	newAgent := func() *core.Agent {
		a := &core.Agent{
			Memory: db,
			Model:  model,
			Room:   room,
			About:  os.Getenv("MODEL_ABOUT"),
			Keep:   os.Getenv("KEEP_SAID") != "off",
			Calls:  os.Getenv("TOOL_CALLS") == "on",
			Tools:  allTools(db, checks),
		}
		if pick != nil { // a nil pointer in an interface is not nil
			a.Pick = pick
		}
		if os.Getenv("TELEGRAM_TOKEN") != "" { // the only way in that can speak first
			a.Tools = append(a.Tools, reminders(db, worker.Changed)...)
		}
		return a
	}

	if err := clash(checks); err != nil {
		return err
	}

	switch {
	case command == "say" && text != "":
		reply, err := newAgent().Reply(ctx, core.Input{Text: text, At: time.Now()})
		if err != nil {
			return err
		}
		fmt.Println(reply)
	case command == "chat" && text == "":
		return chat(ctx, newAgent(), os.Stdin, os.Stdout)
	case command == "backup" && text != "":
		path, err := db.Backup(ctx, text, 7)
		if err != nil {
			return err
		}
		fmt.Println(path)
	case command == "serve" && text == "":
		token := os.Getenv("FEWPARTS_TOKEN")
		if token == "" {
			return errors.New("serve needs FEWPARTS_TOKEN")
		}
		if pick != nil {
			go func() {
				if err := pick.Warm(ctx, newAgent().Choices()); err != nil && ctx.Err() == nil {
					log.Print("examples for the tools: ", err)
				}
			}()
		}
		if os.Getenv("REMIND_ALARM") == "systemd" {
			if alarm, err := systemd.NewAlarm(ctx, "fewparts-alarm"); err != nil {
				log.Print("REMIND_ALARM: ", err, ". The program wakes itself")
			} else {
				worker.Alarm = alarm
			}
		}
		stopBot, err := startBot(ctx, newAgent(), worker)
		if err != nil {
			return err
		}
		defer stopBot()
		return serve(ctx, env("FEWPARTS_ADDR", "127.0.0.1:8080"), handler(newAgent(), token, db.Ping), timeout)
	default:
		return errUsage
	}
	return nil
}

func allTools(db *sqlite.DB, checks []tools.Check) []core.Tool {
	all := []core.Tool{
		tools.Remember{Memory: db},
		tools.Pin{Memory: db},
		tools.Find{Memory: db, Kinds: []string{core.Note, core.Pinned, core.Said}},
		tools.Forget{Memory: db},
		tools.Status{Checks: checks},
	}
	for _, c := range checks {
		all = append(all, c)
	}
	return all
}

func reminders(db *sqlite.DB, changed func()) []core.Tool {
	return []core.Tool{remind.Remind{Store: db, Changed: changed}, remind.List{Store: db}, remind.Cancel{Store: db}}
}

// loadChecks reads the list for this machine. Without a setting, there may be none.
func loadChecks(usual string) ([]tools.Check, error) {
	if path := os.Getenv("FEWPARTS_CHECKS"); path != "" {
		return tools.LoadChecks(path)
	}
	checks, err := tools.LoadChecks(usual)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return checks, err
}

// clash looks at all tools that there can be, also if the reminders are off.
func clash(checks []tools.Check) error {
	return (&core.Agent{Tools: append(allTools(nil, checks), reminders(nil, nil)...)}).Clash()
}

// tryChecks runs each check once, for the person who wrote the list.
func tryChecks(ctx context.Context, out io.Writer, checks []tools.Check) error {
	if err := clash(checks); err != nil {
		return err
	}
	if len(checks) == 0 {
		fmt.Fprintln(out, "There are no checks for this machine. See recipes/checks.md.")
	}
	for _, c := range checks {
		began := time.Now()
		o, err := c.Run(ctx, core.Call{})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "/%s - %s\n%q, %.1f s\n%s\n\n", c.Name, c.What, c.Argv, time.Since(began).Seconds(), o.Text)
	}
	return nil
}

func pickModel() (model core.Model, timeout time.Duration, room int, err error) {
	if timeout, err = time.ParseDuration(env("MODEL_TIMEOUT", "90s")); err != nil {
		return nil, 0, 0, fmt.Errorf("MODEL_TIMEOUT: %w", err)
	}
	tokens, err := strconv.Atoi(env("MODEL_CONTEXT", "2048"))
	if err != nil || tokens < 1024 {
		return nil, 0, 0, errors.New("MODEL_CONTEXT must be a number of tokens, at least 1024")
	}
	if url := os.Getenv("MODEL_URL"); url != "" {
		model = llm.Client{URL: url, Name: os.Getenv("MODEL_NAME"), Key: os.Getenv("MODEL_KEY"), Timeout: timeout}
	}
	return model, timeout, (tokens - 300) * 5 / 2, nil // 300 for the answer, and see core.Agent
}

// chat is the shortest way in: one line is one message.
func chat(ctx context.Context, a *core.Agent, in io.Reader, out io.Writer) error {
	lines := make(chan string)
	go func() {
		defer close(lines)
		for s := bufio.NewScanner(in); s.Scan(); {
			lines <- s.Text()
		}
	}()
	for {
		fmt.Fprint(out, "> ")
		select {
		case <-ctx.Done():
			return nil
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			reply, err := a.Reply(ctx, core.Input{Text: line, At: time.Now()})
			if err != nil {
				log.Print(err)
				reply = "That did not work. Try again."
			}
			fmt.Fprintf(out, "%s\n\n", reply)
		}
	}
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

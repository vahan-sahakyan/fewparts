// Fewparts is an assistant built from the parts in this repository.
// This file reads the settings and picks the parts. A swap is one line here.
package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/handbook"
	"github.com/vahan-sahakyan/fewparts/hands"
	"github.com/vahan-sahakyan/fewparts/jsonl"
	"github.com/vahan-sahakyan/fewparts/llm"
	"github.com/vahan-sahakyan/fewparts/pages"
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/sqlite"
	"github.com/vahan-sahakyan/fewparts/systemd"
	"github.com/vahan-sahakyan/fewparts/tools"
)

const usage = `usage:
  fewparts chat         talk to it here
  fewparts say TEXT     say one thing and print the reply
  fewparts serve        the bots, if there are some, and HTTP on FEWPARTS_ADDR
  fewparts telegram     connect a Telegram bot that answers only you
  fewparts slack        connect a Slack app that answers only you
  fewparts hands        show who runs the commands, and what that one may do
  fewparts handbook [DIR]   look for what is too long, stands there twice or looks like a secret in the handbook
  fewparts checks       run every check from FEWPARTS_CHECKS once and show what comes out
  fewparts backup DIR   write a checked copy of the memory into DIR and keep the newest 7
  fewparts back         make the memory fit the version before this one. Stop the service first

settings, from the environment:
  FEWPARTS_DB     ~/.local/share/fewparts/memory.db
  FEWPARTS_ADDR   127.0.0.1:8080
  FEWPARTS_TOKEN  required by serve
  DRIVER_URL      a strong model that calls the tools itself, for example on another computer. If it is out of reach, MODEL_URL takes over
  DRIVER_NAME, DRIVER_KEY, DRIVER_TIMEOUT (60s), DRIVER_CONTEXT (8192, of which a quarter stays free for thinking and the answer)
  MODEL_URL       for example http://127.0.0.1:8081/v1; empty means no model
  MODEL_NAME, MODEL_KEY, MODEL_TIMEOUT (90s)
  MODEL_CONTEXT   how many tokens the model can read at once (2048)
  MODEL_ABOUT     who it is, for example: Your name is Ada. You run on a small server at home. Every model reads it, so don't name one
  EMBED_URL       a model that compares meanings, for example http://127.0.0.1:8082/v1; empty means words only
  EMBED_NAME, EMBED_QUESTION, EMBED_TEXT   its name, and what it wants in front of a question and of a text
  EMBED_LEAST     how near a meaning has to be, from 0 to 1 (0.4). go test ./measure shows a good number
  EMBED_LEAST_TOOL   the same for choosing a tool (EMBED_LEAST)
  EMBED_MARGIN    how much nearer than small talk a tool has to be to run at once (0.1)
  EMBED_UNSURE    how much farther it may be and still get a question like "Should I save that?" (0)
  TOOL_CALLS      on: the model at MODEL_URL calls the tools itself, too. off, the default: the program picks them
  KEEP_SAID       off: keep only what you save, and say so. Otherwise what you tell the bot is kept, and a later conversation can find it
  LOG_DAYS        keep whole conversations for so many days, or forever, to look up why an answer was bad, see recipes/conversations.md. Empty: keep none
  REMIND_ALARM    systemd: the system wakes the program for the next reminder. Empty: the program does it itself
  FEWPARTS_CHECKS the looks at this machine that it may take, see recipes/checks.md (~/.config/fewparts-checks.json, if there is one)
  COMMANDS        on: it may run any command there, after your yes to each, see recipes/commands.md. Empty: none. It needs HANDS
  READ_FREELY     on: a command that only looks needs no yes. It runs where the system forbids everything else, which needs bubblewrap. Empty: each one needs a yes
  HANDS           who runs them. lab@127.0.0.1: another user, over SSH
  HANDS_KEY       the private key for that SSH (~/.config/fewparts-hands)
  HANDS_ONLINE    the socket for commands that need the internet, each after its own yes, like /run/lab-online.sock, see recipes/commands.md. Empty: no command gets there
  HANDBOOK        a folder of short pages about this machine and its projects, whose lines go beside the questions that they fit, for a strong model, see recipes/handbook.md. Empty: none
  READ_WEB        on: it may read pages of the public web, see recipes/web.md. Empty: it may not
  CHROMIUM        the program for pages that need JavaScript. Empty: the one in PATH, if there is one
  TZ              your time zone, for example Europe/Paris, if the server runs on another
  TELEGRAM_TOKEN, TELEGRAM_OWNER   written by "fewparts telegram"
  SLACK_APP_TOKEN, SLACK_BOT_TOKEN, SLACK_OWNER   written by "fewparts slack"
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

	if command == "slack" && text == "" {
		return connectSlack(ctx, filepath.Join(home, ".config/fewparts.env"))
	}

	if command == "handbook" {
		return handbook.Check(os.Stdout, cmp.Or(text, os.Getenv("HANDBOOK")), time.Now())
	}

	path := env("FEWPARTS_DB", filepath.Join(home, ".local/share/fewparts/memory.db"))
	if command == "back" && text == "" {
		return sqlite.Back(ctx, path)
	}

	var checks []tools.Check
	var commands *tools.Run
	if command != "backup" { // which has to work with a mistake in the settings, too
		if commands, err = pickCommands(filepath.Join(home, ".config/fewparts-hands")); err != nil {
			return err
		}
		if checks, err = loadChecks(filepath.Join(home, ".config/fewparts-checks.json")); err != nil {
			return err
		}
	}

	if command == "hands" && text == "" {
		return tryHands(ctx, os.Stdout, commands, home)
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
	models, timeout, err := pickModels()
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
		pick = &core.ByMeaning{Meaning: db.Meaning, Examples: db.Keeping(db.Meaning), Least: leastTool, Margin: margin, Unsure: unsure}
	}
	conversations, err := keepConversations(filepath.Join(filepath.Dir(path), "conversations"))
	if err != nil {
		return err
	}
	book := handbook.Handbook{Dir: os.Getenv("HANDBOOK")}
	worker := remind.NewWorker(db, remind.NewTimer(), nil) // the bots give it a voice
	// Every way in gets an agent of its own. Those that serve keep their conversations over a restart.
	newAgent := func() *core.Agent {
		a := &core.Agent{
			Memory:  db,
			Log:     conversations,
			Version: version(),
			Self:    self(),
			About:   os.Getenv("MODEL_ABOUT"),
			Keep:    os.Getenv("KEEP_SAID") != "off",
			Tools:   allTools(db, conversations, checks, nil),
		}
		if len(models.Servers) > 0 {
			a.Model, a.Tools = models, allTools(db, conversations, checks, models.Lines)
		}
		if commands != nil {
			commands.Memory = db
			a.Tools = append(a.Tools, *commands, tools.Disallow{Memory: db})
		}
		if os.Getenv("READ_WEB") == "on" {
			a.Tools = append(a.Tools, tools.Read{Pages: &pages.Reader{Chromium: os.Getenv("CHROMIUM")}})
		}
		if pick != nil { // a nil pointer in an interface is not nil
			a.Pick = pick
		}
		if book.Dir != "" {
			a.Tools = append(a.Tools, book)
		}
		if speaks() {
			a.Tools = append(a.Tools, reminders(db, worker.Changed)...)
		}
		return a
	}

	if err := clash(checks); err != nil {
		return err
	}
	if book.Dir != "" && command == "serve" {
		log.Print(book.Introduce())
	}
	if commands != nil && command != "backup" {
		why := know(ctx, commands, home)
		for try := 1; command == "serve" && commands.User.Name == "" && try < 10 && ctx.Err() == nil; try++ { // after a boot, SSH may come later
			time.Sleep(3 * time.Second)
			why = know(ctx, commands, home)
		}
		if why != nil {
			log.Print("COMMANDS: ", why)
		}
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
		lasting := func() *core.Agent {
			a := newAgent()
			a.Talks = db
			return a
		}
		api := lasting()
		stopBots, err := startBots(ctx, lasting, worker)
		if err != nil {
			return err
		}
		defer stopBots()
		return serve(ctx, env("FEWPARTS_ADDR", "127.0.0.1:8080"), handler(api, token, db.Ping), timeout)
	default:
		return errUsage
	}
	return nil
}

func allTools(db *sqlite.DB, conversations core.Log, checks []tools.Check, models func(context.Context) []string) []core.Tool {
	all := []core.Tool{
		tools.Remember{Memory: db},
		tools.Pin{Memory: db},
		tools.Find{Memory: db, Kinds: []string{core.Note, core.Pinned, core.Said}},
		tools.Forget{Memory: db, Log: conversations, Talks: db},
		tools.Status{Checks: checks, Models: models},
		tools.Chart{},
	}
	for _, c := range checks {
		all = append(all, c)
	}
	return all
}

func reminders(db *sqlite.DB, changed func()) []core.Tool {
	return []core.Tool{remind.Remind{Store: db, Changed: changed}, remind.List{Store: db}, remind.Cancel{Store: db}}
}

// keepConversations returns nil if there is nothing to keep. If there are some from before, they still have to
// forget what the person forgets.
func keepConversations(dir string) (core.Log, error) {
	days := 0
	if text := os.Getenv("LOG_DAYS"); text == "forever" {
		days = jsonl.Forever
	} else if text != "" {
		var err error
		if days, err = strconv.Atoi(text); err != nil || days < 0 {
			return nil, errors.New("LOG_DAYS must be a number of days, or forever")
		}
	}
	if _, err := os.Stat(dir); days == 0 && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return &jsonl.Files{Dir: dir, Days: days}, nil
}

// pickCommands returns the tool for commands, or nil if nobody switched it on.
func pickCommands(key string) (*tools.Run, error) {
	if os.Getenv("COMMANDS") != "on" {
		return nil, nil
	}
	me, err := user.Current()
	if err != nil {
		return nil, fmt.Errorf("COMMANDS: whose program is this? %w", err)
	}
	to := os.Getenv("HANDS")
	// As the user of this program, a command could read its token and its memory, and as root everything. So there is
	// no way to ask for that, also not on another machine, where the same name mostly is the same person.
	if name, _, ok := strings.Cut(to, "@"); !ok || name == "" || strings.HasPrefix(to, "-") || name == me.Username || name == "root" {
		return nil, errors.New("COMMANDS needs HANDS, another user without rights, like lab@127.0.0.1, see recipes/commands.md")
	}
	return &tools.Run{As: to, Hands: hands.SSH{To: to, Key: env("HANDS_KEY", key), Time: time.Minute, Whole: true}}, nil
}

// know lets the tool for commands find out from the system who it is and what it may do. What doesn't work is no
// reason to stop: then every command needs a yes.
func know(ctx context.Context, r *tools.Run, home string) error {
	me, err := user.Current()
	if err != nil {
		return err
	}
	// The bot waits for this, so both look at the same time.
	var reading, online hands.Hands
	var why, whyNot error
	var both sync.WaitGroup
	if os.Getenv("READ_FREELY") == "on" {
		both.Go(func() { reading, why = hands.FindReading(ctx, r.Hands) })
	}
	if path := os.Getenv("HANDS_ONLINE"); path != "" {
		both.Go(func() {
			online, whyNot = hands.FindOnline(ctx, hands.Socket{Path: path, Time: time.Minute, Whole: true})
		})
	}
	r.User = tools.FindUser(ctx, r.Hands, me.Username, home)
	both.Wait()
	if r.User.Name == "" {
		return fmt.Errorf("no answer from %s", r.As)
	}
	r.Reading, r.Online = reading, online
	if why != nil {
		why = fmt.Errorf("READ_FREELY: there is no safe way for it here, so every command needs a yes: %w", why)
	}
	if whyNot != nil {
		whyNot = fmt.Errorf("HANDS_ONLINE: there is no safe way for it here, so no command gets to the internet: %w", whyNot)
	}
	return errors.Join(why, whyNot)
}

// tryHands shows what the tool for commands knows about itself, for the person who sets it up.
func tryHands(ctx context.Context, out io.Writer, r *tools.Run, home string) error {
	if r == nil {
		return errors.New("COMMANDS is off")
	}
	err := know(ctx, r, home)
	fmt.Fprintln(out, r.Introduce())
	return err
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
	return (&core.Agent{Tools: append(allTools(nil, nil, checks, nil), append(reminders(nil, nil), tools.Run{}, tools.Disallow{}, handbook.Handbook{}, tools.Read{})...)}).Clash()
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

// pickModels makes the line of models, the strong one first. slowest is how long one message can take.
func pickModels() (line *llm.Line, slowest time.Duration, err error) {
	line = &llm.Line{}
	slowest = 3 * time.Minute // see core.Agent: a model that drives stops after that
	for _, m := range []struct {
		name, timeout, context string
		drives                 bool
	}{{"DRIVER", "60s", "8192", true}, {"MODEL", "90s", "2048", os.Getenv("TOOL_CALLS") == "on"}} {
		url := os.Getenv(m.name + "_URL")
		if url == "" {
			continue
		}
		timeout, err := time.ParseDuration(env(m.name+"_TIMEOUT", m.timeout))
		if err != nil {
			return nil, 0, fmt.Errorf("%s_TIMEOUT: %w", m.name, err)
		}
		tokens, err := strconv.Atoi(env(m.name+"_CONTEXT", m.context))
		if err != nil || tokens < 1024 {
			return nil, 0, fmt.Errorf("%s_CONTEXT must be a number of tokens, at least 1024", m.name)
		}
		slowest += timeout
		line.Servers = append(line.Servers, llm.Server{Drives: m.drives, Room: llm.Room(tokens, m.drives),
			Client: llm.Client{URL: url, Name: os.Getenv(m.name + "_NAME"), Key: os.Getenv(m.name + "_KEY"), Timeout: timeout}})
	}
	return line, slowest, nil
}

// version is the first part of the commit that this program was built from. If the build didn't know that,
// it is a number that no other build has.
var version = sync.OnceValue(func() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value[:min(7, len(s.Value))]
			}
		}
	}
	hash := sha256.New()
	if path, err := os.Executable(); err == nil {
		if f, err := os.Open(path); err == nil {
			defer f.Close()
			if _, err := io.Copy(hash, f); err == nil {
				return fmt.Sprintf("build-%x", hash.Sum(nil)[:4])
			}
		}
	}
	return "unknown"
})

// self says what runs here, from what the program finds out about itself.
func self() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("fewparts, a harness for language models, version %s, on the computer %s (%s)", version(), cmp.Or(host, "without a name"), runtime.GOOS)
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

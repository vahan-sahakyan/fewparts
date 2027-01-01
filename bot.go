package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/draw"
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/slack"
	"github.com/vahan-sahakyan/fewparts/telegram"
)

// speaks says whether there is a way in that can speak first. Without one, there are no reminders.
func speaks() bool { return os.Getenv("TELEGRAM_TOKEN") != "" || os.Getenv("SLACK_BOT_TOKEN") != "" }

// startBots starts the messengers that there is a token for. stop waits until they let go of the memory.
func startBots(ctx context.Context, newAgent func() *core.Agent, reminders *remind.Worker) (stop func(), err error) {
	if !speaks() {
		return func() {}, nil
	}
	var phone, desk remind.Say
	var all []func(context.Context)
	if os.Getenv("TELEGRAM_TOKEN") != "" {
		bot, err := telegramBot(newAgent())
		if err != nil {
			return nil, err
		}
		phone, all = bot.Say, append(all, bot.Run)
	}
	if os.Getenv("SLACK_BOT_TOKEN") != "" {
		bot, err := slackBot(newAgent())
		if err != nil {
			return nil, err
		}
		desk, all = bot.Say, append(all, bot.Run)
	}
	// A reminder goes back to where it was set. If that messenger is gone, it goes to the other one.
	reminders.Say = func(ctx context.Context, talk, text string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, time.Minute) // while one is out of reach, the other one's reminders go on
		defer cancel()
		if desk != nil && (phone == nil || slack.Here(talk)) {
			return desk(ctx, talk, text)
		}
		return phone(ctx, talk, text)
	}
	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	for _, run := range append(all, reminders.Run) {
		running.Go(func() { run(ctx) })
	}
	return func() { cancel(); running.Wait() }, nil
}

func slackBot(a *core.Agent) (b slack.Bot, err error) {
	client, err := slack.NewClient(env("SLACK_URL", slack.API), os.Getenv("SLACK_APP_TOKEN"), os.Getenv("SLACK_BOT_TOKEN"))
	if err != nil {
		return b, fmt.Errorf("SLACK_APP_TOKEN and SLACK_BOT_TOKEN: %w", err)
	}
	owner := os.Getenv("SLACK_OWNER")
	if owner == "" {
		return b, errors.New("SLACK_OWNER must be your user in Slack, run: fewparts slack")
	}
	return slack.Bot{Client: client, Agent: a, Owner: owner}, nil
}

func telegramBot(a *core.Agent) (b telegram.Bot, err error) {
	token := os.Getenv("TELEGRAM_TOKEN")
	client, err := telegram.NewClient(env("TELEGRAM_URL", telegram.API), token)
	if err != nil {
		return b, fmt.Errorf("TELEGRAM_TOKEN: %w", err)
	}
	owner, err := strconv.ParseInt(os.Getenv("TELEGRAM_OWNER"), 10, 64)
	if err != nil || owner <= 0 {
		return b, errors.New("TELEGRAM_OWNER must be the number of your account, run: fewparts telegram")
	}
	return telegram.Bot{Client: client, Agent: a, Owner: owner, Draw: draw.PNG}, nil
}

// connectSlack asks for both tokens here, like connectTelegram.
func connectSlack(ctx context.Context, settings string) error {
	if _, err := os.Stat(settings); err != nil {
		return fmt.Errorf("deploy first, that makes the settings file: %w", err)
	}
	in := bufio.NewReader(os.Stdin)
	app, err := askSecret(ctx, in, "App-level token, which begins with xapp- (it stays invisible): ")
	if err != nil {
		return err
	}
	bot, err := askSecret(ctx, in, "Bot token, which begins with xoxb- (it stays invisible): ")
	if err != nil {
		return err
	}
	client, err := slack.NewClient(env("SLACK_URL", slack.API), app, bot)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	owner, err := slack.Pair(ctx, client, os.Stdout)
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("nobody sent the code within 10 minutes")
	}
	if err != nil {
		return err
	}
	if err := setLines(settings, "SLACK_APP_TOKEN="+app, "SLACK_BOT_TOKEN="+bot, "SLACK_OWNER="+owner); err != nil {
		return err
	}
	fmt.Println("Saved. It starts with: systemctl --user restart fewparts")
	return nil
}

// connectTelegram asks for the token here, so that it is in no command, no history and no chat.
func connectTelegram(ctx context.Context, settings string) error {
	if _, err := os.Stat(settings); err != nil {
		return fmt.Errorf("deploy first, that makes the settings file: %w", err)
	}
	token, err := askSecret(ctx, bufio.NewReader(os.Stdin), "Bot token from @BotFather (it stays invisible): ")
	if err != nil {
		return err
	}
	client, err := telegram.NewClient(env("TELEGRAM_URL", telegram.API), token)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	owner, err := telegram.Pair(ctx, client, os.Stdout)
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("nobody sent the code within 10 minutes")
	}
	if err != nil {
		return err
	}
	if err := setLines(settings, "TELEGRAM_TOKEN="+token, fmt.Sprint("TELEGRAM_OWNER=", owner)); err != nil {
		return err
	}
	fmt.Println("Saved. It starts with: systemctl --user restart fewparts")
	return nil
}

func askSecret(ctx context.Context, in *bufio.Reader, prompt string) (string, error) {
	fmt.Print(prompt)
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		if err := stty("-echo"); err != nil {
			return "", fmt.Errorf("cannot hide what you type: %w", err)
		}
		defer fmt.Println()
		defer stty("echo")
	}
	type line struct {
		text string
		err  error
	}
	read := make(chan line, 1)
	go func() {
		text, err := in.ReadString('\n')
		read <- line{strings.TrimSpace(text), err}
	}()
	select {
	case <-ctx.Done(): // Ctrl-C
		return "", ctx.Err()
	case l := <-read:
		if l.text == "" {
			return "", errors.Join(errors.New("no token"), l.err)
		}
		return l.text, nil
	}
}

func stty(mode string) error {
	cmd := exec.Command("stty", mode)
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

// setLines puts NAME=value lines into the file in place of the old ones, all at once or not at all.
func setLines(path string, lines ...string) error {
	old, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var text strings.Builder
	for line := range strings.Lines(string(old)) {
		replaced := false
		for _, l := range lines {
			name, _, _ := strings.Cut(l, "=")
			replaced = replaced || strings.HasPrefix(line, name+"=")
		}
		if !replaced {
			text.WriteString(strings.TrimRight(line, "\n") + "\n")
		}
	}
	text.WriteString(strings.Join(lines, "\n") + "\n")

	tmp, err := os.CreateTemp(filepath.Dir(path), ".fewparts.env-*") // only you can read it
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(text.String())
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

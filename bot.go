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
	"github.com/vahan-sahakyan/fewparts/remind"
	"github.com/vahan-sahakyan/fewparts/telegram"
)

// startBot starts the way in for a phone, if there is a token for it. stop waits until the bot let go of the memory.
func startBot(ctx context.Context, a *core.Agent, reminders *remind.Worker) (stop func(), err error) {
	token := os.Getenv("TELEGRAM_TOKEN")
	if token == "" {
		return func() {}, nil
	}
	client, err := telegram.NewClient(env("TELEGRAM_URL", telegram.API), token)
	if err != nil {
		return nil, fmt.Errorf("TELEGRAM_TOKEN: %w", err)
	}
	owner, err := strconv.ParseInt(os.Getenv("TELEGRAM_OWNER"), 10, 64)
	if err != nil || owner <= 0 {
		return nil, errors.New("TELEGRAM_OWNER must be the number of your account, run: fewparts telegram")
	}
	ctx, cancel := context.WithCancel(ctx)
	bot := telegram.Bot{Client: client, Agent: a, Owner: owner}
	var running sync.WaitGroup
	running.Go(func() { bot.Run(ctx) })
	reminders.Say = bot.Say
	running.Go(func() { reminders.Run(ctx) })
	return func() { cancel(); running.Wait() }, nil
}

// connectTelegram asks for the token here, so that it is in no command, no history and no chat.
func connectTelegram(ctx context.Context, settings string) error {
	if _, err := os.Stat(settings); err != nil {
		return fmt.Errorf("deploy first, that makes the settings file: %w", err)
	}
	token, err := askSecret(ctx, "Bot token from @BotFather (it stays invisible): ")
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

func askSecret(ctx context.Context, prompt string) (string, error) {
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
		text, err := bufio.NewReader(os.Stdin).ReadString('\n')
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

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Check is a look at this machine that its owner has written down: a fixed command, and when to run it.
// Nobody else adds a word to the command, neither the model nor the person who asks. What it prints is the answer.
//
// The program can't tell whether a command only looks. That is up to whoever writes the list.
type Check struct {
	Name     string   // also its command, like /updates
	What     string   // "List the updates that are waiting." The question "Should I list ...?" is made from it
	Argv     []string `json:"run"` // the program and its arguments. There is no shell in between
	None     string   // what it means if nothing is printed. Such a check lists things, one on a line, and is part of /status
	Examples []string // messages for it. Without any, it runs only by its name and with /status
	Others   []string // messages that sound like it and are not for it

	Command Command `json:"-"` // nil, except in tests
}

// Command runs a program and returns what it prints.
type Command func(ctx context.Context, name string, args ...string) (string, error)

// LoadChecks reads the list of a machine. A mistake in it is an error, because a check that is
// silently missing looks the same as one that found nothing.
func LoadChecks(path string) ([]Check, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var all []Check
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&all); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s: there is something after the end of the list", path)
	}
	for i, c := range all {
		if err := c.valid(); err != nil {
			return nil, fmt.Errorf("%s: check %d, %q: %w", path, i+1, c.Name, err)
		}
	}
	return all, nil
}

var oneWord = regexp.MustCompile(`^[a-z]+$`)

func (c Check) valid() error {
	switch {
	case !oneWord.MatchString(c.Name):
		return errors.New("the name has to be one word in small letters")
	case c.What == "" || len(c.What) > 100 || strings.Contains(c.What, "\n"):
		return errors.New("\"what\" has to be one line of at most 100 characters")
	case len(c.Argv) == 0 || c.Argv[0] == "":
		return errors.New("\"run\" is missing. It is a list, like [\"df\", \"-h\"]")
	case len(c.Examples) == 1 || len(c.Examples) == 2:
		return errors.New("it needs at least 3 examples, or none")
	}
	return nil
}

func (c Check) About() core.About {
	return core.About{Name: c.Name, What: c.What, Examples: c.Examples, Others: c.Others,
		Offer: "Should I " + strings.ToLower(c.What[:1]) + strings.TrimRight(c.What[1:], ".") + "?"}
}

func (c Check) Check(context.Context, core.Call) (string, error) {
	return strings.TrimRight(c.What, "."), nil
}

// look runs the command. The lines are there also if it failed, because it may have said why.
func (c Check) look(ctx context.Context) (lines []string, err error) {
	run := c.Command
	if run == nil {
		run = command
	}
	out, err := run(ctx, c.Argv[0], c.Argv[1:]...)
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(plain(line)); line != "" {
			lines = append(lines, line)
		}
	}
	return lines, err
}

const maxLines = 30 // more is no answer any more

func (c Check) Run(ctx context.Context, _ core.Call) (core.Outcome, error) {
	lines, err := c.look(ctx)
	if ctx.Err() != nil {
		return core.Outcome{}, ctx.Err()
	}
	if more := len(lines) - maxLines; more > 0 {
		lines = append(lines[:maxLines], fmt.Sprintf("... and %d more.", more))
	}
	text := strings.Join(lines, "\n")
	switch {
	case err != nil: // no news is not good news here
		text = strings.TrimSpace(fmt.Sprintf("I couldn't look: %s didn't work, %v.\n%s", c.Argv[0], err, text))
	case text == "" && c.None != "":
		text = c.None
	case text == "":
		text = c.Argv[0] + " printed nothing."
	}
	return core.Outcome{Text: text, Final: true}, nil
}

// brief is the line about it in /status.
func (c Check) brief(ctx context.Context) string {
	lines, err := c.look(ctx)
	switch {
	case err != nil:
		return "/" + c.Name + " didn't work, so I don't know about that."
	case len(lines) == 0:
		return c.None
	}
	return fmt.Sprintf("%s%s: %d. /%s shows them.", strings.ToUpper(c.Name[:1]), c.Name[1:], len(lines), c.Name)
}

// passed is what a command gets to know from this program. The rest stays here, above all the tokens.
var passed = []string{"PATH", "HOME", "USER", "LOGNAME", "TZ", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"}

// command runs a program that only looks. It has 20 seconds, and nobody to answer its questions.
func command(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second // it may have started others, which keep the output open
	cmd.Env = []string{"LC_ALL=C.UTF-8"}
	for _, name := range passed {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	var out, wrong start
	cmd.Stdout, cmd.Stderr = &out, &wrong
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), errors.New("it took too long")
	}
	if err != nil {
		return out.String() + wrong.String(), err
	}
	return out.String(), nil
}

// start keeps the first part of what is written, so that a talkative command doesn't fill the memory.
// The Buffer has a name, because io.Copy would find its ReadFrom otherwise, and never call Write.
type start struct{ kept bytes.Buffer }

func (s *start) Write(p []byte) (int, error) {
	s.kept.Write(p[:min(len(p), max(0, 64<<10-s.kept.Len()))])
	return len(p), nil
}

func (s *start) String() string { return s.kept.String() }

var escapes = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// plain takes out colours and whatever else is no text.
func plain(line string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, escapes.ReplaceAllString(line, ""))
}

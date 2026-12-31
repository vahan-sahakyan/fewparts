package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/hands"
)

// Check is a look at this machine that its owner has written down: a fixed command with a name.
// Nobody else adds a word to the command, neither the model nor the person who asks. What it prints is the answer.
//
// The program can't tell whether a command only looks. That is up to whoever writes the list.
type Check struct {
	Name    string   // also its command, like /updates
	What    string   // one sentence, like "List the updates that are waiting." A model chooses by it
	Argv    []string `json:"run"` // the program and its arguments. There is no shell in between
	None    string   // what it means if nothing is printed. Such a check lists things, one on a line, and is part of /status
	Command Command  `json:"-"` // nil, except in tests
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
	}
	return nil
}

// About has no examples. klab tried that, and picking one of several looks at the same machine by meaning
// wasn't good enough. So a model that calls tools finds a check by What, and everybody else by its name.
func (c Check) About() core.About {
	return core.About{Name: c.Name, What: c.What, Does: core.Looks, Outside: true}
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

// command runs a program here. The lines of a failure go along, because they may say why.
func command(ctx context.Context, name string, args ...string) (string, error) {
	r, err := hands.Local{}.Run(ctx, append([]string{name}, args...)...)
	if err == nil && r.Code != 0 {
		err = fmt.Errorf("exit status %d", r.Code)
	}
	if err != nil {
		return r.Out + r.Err, err
	}
	return r.Out, nil
}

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

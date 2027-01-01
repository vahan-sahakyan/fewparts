package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/vahan-sahakyan/fewparts/core"
	"github.com/vahan-sahakyan/fewparts/hands"
)

// Run runs any command line, with everything that the user behind the Hands may do. So the wall is that user, and
// not this file: nobody can tell from a command what it does. What this file cares for is that the person sees
// exactly what would run, and that nothing runs without a yes to it.
type Run struct {
	Hands  hands.Hands
	As     string      // who that is, for the question
	Memory core.Memory // keeps what is allowed for good. Not for the model: only the person can put something there
}

const (
	allowed    = "allowed" // the kind of these items
	maxCommand = 1500      // more doesn't fit into one message with the question
	maxShown   = 25        // of the output, for the person
)

func (Run) About() core.About {
	return core.About{Name: "run", What: "Run a command line on this computer, and read what it prints. Only if no other tool can do it.",
		Args: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string","description":"For bash. It begins in the home folder of a user without rights, has 60 seconds, and nobody can type into it. Start nothing in the background"}},"required":["command"]}`),
		Does: core.Changes, Outside: true}
}

func (Run) command(c core.Call) string {
	if c.By != core.ByModel {
		return strings.TrimSpace(c.Text)
	}
	var args struct{ Command string }
	json.Unmarshal(c.Args, &args)
	return strings.TrimSpace(args.Command)
}

func (r Run) Check(_ context.Context, c core.Call) (string, error) {
	line := r.command(c)
	switch {
	case line == "":
		return "", errors.New("the command is missing")
	case len(line) > maxCommand:
		return "", fmt.Errorf("the command is longer than %d bytes, so the person couldn't read all of it. Make it shorter", maxCommand)
	}
	for _, c := range line { // such a sign could show another command than the one that runs
		if c != '\n' && c != '\t' && !unicode.IsPrint(c) {
			return "", fmt.Errorf("there is a sign in it that nobody can see, %U", c)
		}
	}
	return "This would run as " + r.As + ":\n\n" + line + "\n", nil
}

func (r Run) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	got, err := r.Hands.Run(ctx, "bash", "-c", r.command(c))
	if ctx.Err() != nil {
		return core.Outcome{}, ctx.Err()
	}
	text := strings.TrimRight(eachPlain(got.Out), "\n")
	if wrong := strings.TrimSpace(eachPlain(got.Err)); wrong != "" && !strings.Contains(fmt.Sprint(err), wrong) {
		text += "\n(errors)\n" + wrong
	}
	end := ""
	switch {
	case errors.Is(err, hands.ErrSlow):
		end = "It was stopped, because it took too long. Some of it may have happened."
	case err != nil:
		end = "It didn't end well: " + err.Error() + "."
	case got.Code != 0:
		end = fmt.Sprintf("It ended with the error code %d.", got.Code)
	case strings.TrimSpace(text) == "":
		end = "It ran, and printed nothing."
	}
	o := core.Outcome{Text: strings.TrimSpace(text + "\n" + end), Final: true}
	if short := ends(o.Text); short != o.Text {
		if o.Brief = short; c.By != core.ByModel {
			o.Text, o.Brief = short, ""
		}
	}
	return o, nil
}

func eachPlain(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n")
	for i, l := range lines {
		lines[i] = plain(l)
	}
	return strings.Join(lines, "\n")
}

// ends leaves out the middle of a long output. The end says how it went.
func ends(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if r := []rune(l); len(r) > 200 {
			lines[i] = string(r[:200]) + " ..."
		}
	}
	if left := len(lines) - maxShown; left > 0 {
		lines = append(append(lines[:5:5], fmt.Sprintf("(%d lines are left out here)", left)), lines[left+5:]...)
	}
	return strings.Join(lines, "\n")
}

// Allowed says whether the person has allowed exactly this command for good, letter by letter. If memory can't say it, nobody has.
func (r Run) Allowed(ctx context.Context, c core.Call) bool {
	all, err := r.Memory.List(ctx, allowed)
	if err != nil {
		return false
	}
	for _, i := range all {
		if i.Text == r.command(c) {
			return true
		}
	}
	return false
}

func (r Run) Allow(ctx context.Context, c core.Call) error {
	if r.Allowed(ctx, c) {
		return nil
	}
	_, err := r.Memory.Save(ctx, core.Item{Kind: allowed, Text: r.command(c), At: c.At})
	return err
}

// Disallow shows what runs without a yes, and takes one of them back. Only the person can call it.
type Disallow struct{ Memory core.Memory }

func (Disallow) About() core.About {
	return core.About{Name: "disallow", What: "List the commands that run without a yes, or take one back, like /disallow 12.", Does: core.Changes, ByHand: true}
}

func (Disallow) Check(context.Context, core.Call) (string, error) {
	return "Look at what is allowed", nil
}

func (d Disallow) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	all, err := d.Memory.List(ctx, allowed)
	if err != nil {
		return core.Outcome{}, err
	}
	text := "Every command needs a yes."
	if len(all) > 0 {
		text = "These run without a yes:"
	}
	for _, i := range all {
		if want := strings.TrimSpace(c.Text); want == fmt.Sprint(i.ID) {
			return core.Outcome{Text: "From now on this needs a yes again:\n\n" + i.Text, Final: true}, d.Memory.Delete(ctx, i.ID)
		}
		text += fmt.Sprintf("\n\n%s\n/disallow_%d", i.Text, i.ID)
	}
	return core.Outcome{Text: text, Final: true}, nil
}

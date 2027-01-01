package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Status looks at the Linux machine that this runs on. It only reads, and it runs two fixed commands,
// and then the checks that say something with their silence, one line for each.
// The person gets the numbers as they are, because a small model would change some.
type Status struct {
	Checks  []Check
	Models  func(ctx context.Context) []string // see core.Switch. It may be nil
	Root    string                             // where /proc and /sys are. Empty, except in tests
	Command Command                            // nil, except in tests
}

func (Status) About() core.About {
	return core.About{
		Name: "status",
		Does: core.Looks,
		What: "Look at how this server is doing: disk, memory, temperature, services.",
		Examples: []string{"how is the server doing?", "is the machine running low on space?", "what's the temperature of the computer?",
			"did any service crash?", "how long has the server been on?", "how much memory is free?", "check the server",
			"is everything all right with the computer at home?", "how busy is the processor?", "how full is the hard disk?", "is anything broken on the server?"},
		Others: []string{"it is really hot outside", "my phone is slow", "the fridge is full", "my car broke down", "how do servers work?",
			"what should I call my new computer?", "the phone line is dead"},
		Offer: "Should I look at how the server is doing?",
		Verbs: []string{"check the server", "checked the server", "checked on the server", "looked at the server"},
	}
}

func (Status) Check(context.Context, core.Call) (string, error) { return "Look at the server", nil }

func (s Status) Run(ctx context.Context, _ core.Call) (core.Outcome, error) {
	var lines []string
	add := func(line string, err error) {
		if err == nil {
			lines = append(lines, line)
		}
	}
	add(s.uptime())
	add(s.processor())
	add(s.memory())
	add(s.disk(ctx))
	add(s.failed(ctx))
	lines = append(lines, s.checks(ctx)...)
	if s.Models != nil {
		lines = append(lines, s.Models(ctx)...)
	}
	if err := ctx.Err(); err != nil {
		return core.Outcome{}, err
	}
	if len(lines) == 0 {
		return core.Outcome{Text: "I can't see how this machine is doing. I only know my way around on Linux.", Final: true}, nil
	}
	return core.Outcome{Text: strings.Join(lines, "\n"), Final: true}, nil
}

// checks runs them side by side, because some take a second or two.
func (s Status) checks(ctx context.Context) []string {
	lines := make([]string, len(s.Checks))
	var wait sync.WaitGroup
	for i, c := range s.Checks {
		if c.None != "" {
			wait.Go(func() { lines[i] = c.brief(ctx) })
		}
	}
	wait.Wait()
	return slices.DeleteFunc(lines, func(line string) bool { return line == "" })
}

var errNothing = errors.New("nothing to read")

// numbers reads a file and returns the numbers in it.
func (s Status) numbers(path string) ([]float64, error) {
	raw, err := os.ReadFile(filepath.Join("/", s.Root, path))
	if err != nil {
		return nil, err
	}
	var all []float64
	for _, f := range strings.Fields(string(raw)) {
		if n, err := strconv.ParseFloat(f, 64); err == nil {
			all = append(all, n)
		}
	}
	if len(all) == 0 {
		return nil, errNothing
	}
	return all, nil
}

func (s Status) uptime() (string, error) {
	n, err := s.numbers("proc/uptime")
	if err != nil {
		return "", err
	}
	up := time.Duration(n[0]) * time.Second
	if up < 48*time.Hour {
		return fmt.Sprintf("On for %d hours and %d minutes.", int(up.Hours()), int(up.Minutes())%60), nil
	}
	return fmt.Sprintf("On for %d days, since %s.", int(up.Hours()/24), time.Now().Add(-up).Format("Monday, 2 January 2006")), nil
}

func (s Status) processor() (string, error) {
	n, err := s.numbers("proc/loadavg")
	if err != nil || len(n) < 2 {
		return "", errors.Join(errNothing, err)
	}
	text := fmt.Sprintf("Processor: %.1f tasks at a time over the last 5 minutes", n[1])
	zones, _ := filepath.Glob(filepath.Join("/", s.Root, "sys/class/thermal/thermal_zone*/temp"))
	hottest := 0.0
	for _, zone := range zones {
		rel, _ := filepath.Rel(filepath.Join("/", s.Root), zone)
		if t, err := s.numbers(rel); err == nil {
			hottest = max(hottest, t[0]/1000)
		}
	}
	if hottest > 0 {
		text += fmt.Sprintf(", %.0f °C", hottest)
	}
	return text + ".", nil
}

func (s Status) memory() (string, error) {
	raw, err := os.ReadFile(filepath.Join("/", s.Root, "proc/meminfo"))
	if err != nil {
		return "", err
	}
	kb := map[string]float64{}
	for line := range strings.Lines(string(raw)) {
		if f := strings.Fields(line); len(f) > 1 {
			kb[f[0]], _ = strconv.ParseFloat(f[1], 64)
		}
	}
	if kb["MemTotal:"] == 0 {
		return "", errNothing
	}
	return fmt.Sprintf("Memory: %.1f of %.1f GB free.", kb["MemAvailable:"]/1e6, kb["MemTotal:"]/1e6), nil
}

func (s Status) disk(ctx context.Context) (string, error) {
	out, err := s.command(ctx, "df", "-Pk", "/")
	f := strings.Fields(out)
	if err != nil || len(f) < 6 {
		return "", errors.Join(errNothing, err)
	}
	total, _ := strconv.ParseFloat(f[len(f)-5], 64)
	free, _ := strconv.ParseFloat(f[len(f)-3], 64)
	return fmt.Sprintf("Disk: %.0f of %.0f GB free.", free/1e6, total/1e6), nil
}

func (s Status) failed(ctx context.Context) (string, error) {
	out, err := s.command(ctx, "systemctl", "--user", "list-units", "--failed", "--plain", "--no-legend")
	if err != nil {
		return "", err
	}
	var names []string
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) > 0 {
			names = append(names, f[0])
		}
	}
	if len(names) == 0 {
		return "Services: none has failed.", nil
	}
	return "Services that failed: " + strings.Join(names, ", ") + ".", nil
}

func (s Status) command(ctx context.Context, name string, args ...string) (string, error) {
	if s.Command != nil {
		return s.Command(ctx, name, args...)
	}
	return command(ctx, name, args...)
}

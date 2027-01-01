package handbook

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Problem is something that whoever writes the handbook has to repair.
type Problem struct {
	File string
	Line int // 0 if it is about the whole file
	What string
}

func (p Problem) String() string {
	if p.Line > 0 {
		return fmt.Sprintf("%s, line %d: %s", p.File, p.Line, p.What)
	}
	return p.File + ": " + p.What
}

// Check looks at the whole handbook and writes what it sees to out. Its error says that something has to be repaired,
// so that a script stops there. It needs no model. It can't tell whether what a page says is true.
func Check(out io.Writer, dir string, now time.Time) error {
	pages, problems, err := read(dir)
	if err != nil {
		return err
	}
	size := 0
	for _, p := range pages {
		size += len(p.line()) + 1
	}
	_, known := standing(pages)
	fmt.Fprintf(out, "Pages: %d. The model always reads the list, %d of %d bytes. For a question about the whole place it gets the lines that begin with %q, %d of %d bytes.\n\n", len(pages), size, maxList, always, known, maxKnown)
	for _, p := range pages {
		day := "no day"
		if !p.True.IsZero() {
			day = "true on " + p.True.Format(time.DateOnly)
		}
		fmt.Fprintf(out, "%-20s %5d of %d bytes, %s\n", p.Name, len(p.Text), maxPage, day)
		problems = append(problems, p.problems(now)...)
	}
	if size > maxList {
		problems = append(problems, Problem{File: "The list", What: fmt.Sprintf("it is longer than %d bytes, so the model doesn't see the last pages. Make first lines shorter, or put pages together", maxList)})
	}
	if known > maxKnown {
		problems = append(problems, Problem{File: "The lines that begin with " + strings.TrimSpace(always), What: fmt.Sprintf("together they are longer than %d bytes, so the model doesn't get the last ones. Begin some with - instead", maxKnown)})
	}
	problems = append(problems, twice(pages)...)
	if len(problems) == 0 {
		fmt.Fprintln(out, "\nNothing to repair.")
		return nil
	}
	fmt.Fprintln(out)
	for _, p := range problems {
		fmt.Fprintln(out, p)
	}
	if len(problems) == 1 {
		return errors.New("there is 1 thing to repair in the handbook")
	}
	return fmt.Errorf("there are %d things to repair in the handbook", len(problems))
}

func (p Page) problems(now time.Time) (all []Problem) {
	add := func(line int, format string, args ...any) {
		all = append(all, Problem{File: p.Name + suffix, Line: line, What: fmt.Sprintf(format, args...)})
	}
	switch {
	case p.Use == "":
		add(1, "the first line has to begin with %q and say for which questions the page is", use)
	case len(p.Use) > maxUse:
		add(1, "it has %d bytes, and at most %d fit into the list", len(p.Use), maxUse)
	}
	switch {
	case p.True.IsZero():
		add(2, "the second line has to say from what day the page is, like this: True on %s.", now.Format(time.DateOnly))
	case p.True.After(now):
		add(2, "this day is still to come")
	}
	if len(p.Text) > maxPage {
		add(0, "it has %d bytes, and a page may have %d. Take out what nobody asks for, or make two topics of it", len(p.Text), maxPage)
	}
	lines := strings.Split(p.Text, "\n")
	if !slices.ContainsFunc(lines[min(2, len(lines)):], func(l string) bool { return strings.TrimSpace(l) != "" }) {
		add(0, "nothing stands below the first two lines")
	}
	for i, l := range lines {
		if strings.HasPrefix(l, always) && len(l) > maxFact {
			add(i+1, "it is about the place as a whole, has %d bytes, and may have %d. Put the rest into a line of its own", len(l), maxFact)
		}
	}
	for i, why := range secrets(lines) {
		if why != "" {
			add(i+1, "this looks like %s. Write where it is kept, and not what it is", why) // without the line itself, because this is printed
		}
	}
	return all
}

// twice finds what stands in two places. One of them gets old, and then nobody knows which one is right.
func twice(pages []Page) (all []Problem) {
	type place struct {
		file string
		line int
	}
	seen := map[string]place{}
	for i, p := range pages {
		for _, earlier := range pages[:i] {
			a, b := topic(p), topic(earlier)
			same := len(slices.DeleteFunc(slices.Clone(a), func(w string) bool { return !slices.Contains(b, w) }))
			if short := min(len(a), len(b)); short > 2 && 3*same > 2*short {
				all = append(all, Problem{File: p.Name + suffix, Line: 1, What: "it is for the same questions as " + earlier.Name + suffix + ". Put them together, or say what sets them apart"})
			}
		}
		for n, l := range strings.Split(p.Text, "\n") {
			words := core.Words(l)
			if n < 2 || len(words) < 5 { // a heading or a short line may be the same
				continue
			}
			key := strings.Join(words, " ")
			if first, ok := seen[key]; ok {
				all = append(all, Problem{File: p.Name + suffix, Line: n + 1, What: fmt.Sprintf("the same stands in %s, line %d. Keep one, and name its page in the other", first.file, first.line)})
				continue
			}
			seen[key] = place{p.Name + suffix, n + 1}
		}
	}
	return all
}

// topic is what the first line of a page says, without the words that are the same in all of them.
func topic(p Page) []string {
	words := slices.DeleteFunc(core.Words(strings.TrimPrefix(p.Use, use)), func(w string) bool {
		return slices.Contains([]string{"question", "questions", "person", "asks", "wants", "know"}, w)
	})
	slices.Sort(words)
	return slices.Compact(words)
}

const hidden = "(This line is left out, because it looks like a secret.)"

// safe is the text without lines that look like a secret. What a model reads also stands in the log and maybe in a chat,
// so the program doesn't count on it that somebody has run Check.
func (p Page) safe() string {
	lines := strings.Split(p.Text, "\n")
	for i, why := range secrets(lines) {
		if why != "" {
			lines[i] = hidden
		}
	}
	return strings.Join(lines, "\n")
}

// These say how a secret looks. Nobody can find all of them like that, and a harmless line that looks like one has to be
// written in another way.
var (
	keyBegins = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY`)
	keyEnds   = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY`)
	inAddress = regexp.MustCompile(`://[^/\s:@]*:([^/\s@]+)@`)
	named     = regexp.MustCompile(`(?i)(?:pass(?:word|wd|phrase|code)|secret|token|credentials?|private[ _-]?key|(?:api|access|secret|auth)[ _-]?key|\b(?:pin|pwd|pass))["'` + "`" + `*]*\s*(?:[:=]|\bis\b)[\s*]*(.*)`)
	known     = regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-|xox[a-z]-|xapp-|sk-[A-Za-z]*-?|AKIA|AIza|eyJ[A-Za-z0-9_-]+\.)[A-Za-z0-9_-]{8,}`)
	run       = regexp.MustCompile(`[A-Za-z0-9]{20,}`)
	noValue   = regexp.MustCompile(`^(?:<.*>|\$.*|\{.*\}|\.\.\.|…|\*+)$`)
)

// secrets says for each line what it looks like, or nothing.
func secrets(lines []string) []string {
	all := make([]string, len(lines))
	inside := false // of a key that goes over several lines
	for i, l := range lines {
		switch {
		case inside || keyBegins.MatchString(l):
			all[i] = "a private key"
			inside = !keyEnds.MatchString(l)
		case known.MatchString(l):
			all[i] = "a token"
		case slices.ContainsFunc(run.FindAllString(l, -1), random):
			all[i] = "a key, a token or a long checksum"
		case address(l):
			all[i] = "a password in an address"
		case value(l):
			all[i] = "a password or a token"
		}
	}
	return all
}

func address(line string) bool {
	return slices.ContainsFunc(inAddress.FindAllStringSubmatch(line, -1), func(m []string) bool { return !noValue.MatchString(m[1]) })
}

// value says whether a line gives a password or the like its value: "password: hunter2", and not "the password is in the safe".
func value(line string) bool {
	for m := named.FindStringSubmatch(line); m != nil; m = named.FindStringSubmatch(m[1]) {
		quoted := strings.HasPrefix(m[1], "`") || strings.HasPrefix(m[1], `"`) || strings.HasPrefix(m[1], "'")
		words := strings.Fields(m[1])
		if len(words) == 0 {
			return false
		}
		word := strings.Trim(words[0], "`\"'.,;:)|*")
		switch {
		case word == "" || noValue.MatchString(word):
		case strings.ContainsAny(word, "/~"): // where it is kept
		case quoted || len(words) == 1 || words[1] == "|", strings.ContainsAny(word, "0123456789!@#$%^&"):
			return true
		}
	}
	return false
}

// random says whether letters and digits change places too often for a word or a name.
func random(text string) bool {
	changes := 0
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	for i := 1; i < len(text); i++ {
		if digit(text[i]) != digit(text[i-1]) {
			changes++
		}
	}
	return changes > 2
}

// Package handbook lets a model look up what is known about a place and its projects: a folder of short Markdown pages,
// one for each topic. Somebody else writes them, by hand or with another program. Nothing here ever does.
//
// The model always sees only the list, which is the first line of each page. What a page says costs room only when the
// model opens it. So there can be a lot in it, and a small context still has space for the conversation.
package handbook

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Handbook is the tool that opens a page. It reads the folder every time, so a page that somebody has just changed is
// there with the next message, and nobody has to restart anything.
//
// Its pages are not from Outside, see core.About: they are as much the owner's as the settings are. That holds because
// nobody else can write them, so a folder or a page that everybody may write to stays closed. And whatever a page says,
// a tool that changes something still asks the person.
type Handbook struct{ Dir string }

// Page is one topic.
type Page struct {
	Name string    // of the file, without .md
	Use  string    // the first line: "Use when ..."
	True time.Time // the day that the second line names: "True on 2026-12-31." It is zero if there is none
	Text string    // all of it
}

const (
	maxPage  = 4000       // bytes. With a context of 16,384 tokens, a page is there in one piece
	maxUse   = 160        // bytes of a first line
	maxList  = 3000       // bytes of all of them, which the model reads with every conversation
	maxBytes = 64 << 10   // more of a file is not even read
	suffix   = ".md"      // other files may lie there too
	maxKnown = 3000       // bytes of the lines that go along with every conversation
	maxFact  = 240        // bytes of one of them
	always   = "+ "       // how such a line begins. It is as good a list in Markdown as "- "
	use      = "Use when" // how a page begins
)

var (
	goodName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	trueOn   = regexp.MustCompile(`^True on (\d{4}-\d{2}-\d{2})\.?$`)
)

// read returns the pages that can be opened, sorted by their names, and what is wrong with the other files.
func read(dir string) (pages []Page, wrong []Problem, err error) {
	if dir == "" {
		return nil, nil, errors.New("there is no folder for it")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, nil, err
	}
	if info.Mode().Perm()&0o002 != 0 {
		return nil, nil, fmt.Errorf("everybody can write to %s, so nobody can tell whose words stand there", dir)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), suffix)
		if !ok || strings.HasPrefix(name, ".") {
			continue
		}
		p, err := open(filepath.Join(dir, f.Name()), name)
		if err != nil {
			wrong = append(wrong, Problem{File: f.Name(), What: err.Error()})
			continue
		}
		pages = append(pages, p)
	}
	return pages, wrong, nil
}

func open(path, name string) (Page, error) {
	info, err := os.Lstat(path)
	switch {
	case err != nil:
		return Page{}, err
	case !goodName.MatchString(name):
		return Page{}, errors.New("the name has to be small letters and digits, with a hyphen between words")
	case !info.Mode().IsRegular(): // a link could lead to any file
		return Page{}, errors.New("it is no plain file")
	case info.Mode().Perm()&0o002 != 0:
		return Page{}, errors.New("everybody can write to it, so nobody can tell whose words stand there")
	}
	f, err := os.Open(path)
	if err != nil {
		return Page{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return Page{}, err
	}
	p := Page{Name: name, Text: strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(string(raw), ""), "\r\n", "\n"))}
	first, rest, _ := strings.Cut(p.Text, "\n")
	if strings.HasPrefix(first, use+" ") {
		p.Use = strings.TrimSpace(first)
	}
	second, _, _ := strings.Cut(rest, "\n")
	if m := trueOn.FindStringSubmatch(strings.TrimSpace(second)); m != nil {
		p.True, _ = time.ParseInLocation(time.DateOnly, m[1], time.Local)
	}
	return p, nil
}

// line is what the list says about a page.
func (p Page) line() string {
	what := p.Use
	if what == "" {
		what = "(its first line doesn't say when to use it)"
	}
	if len(what) > maxUse {
		n := maxUse
		for !utf8.RuneStart(what[n]) {
			n--
		}
		what = what[:n] + "..."
	}
	return p.Name + ": " + what
}

// list is for the model. left is how many pages didn't fit.
func list(pages []Page) (text string, left int) {
	for i, p := range pages {
		if len(text)+len(p.line()) > maxList {
			return text, len(pages) - i
		}
		text += "\n" + p.line()
	}
	return text, 0
}

func (h Handbook) About() core.About {
	about := core.About{Name: "handbook", What: "Look up what is written down about this place: how, where, why. Not for how something is now.", Does: core.Looks}
	pages, _, _ := read(h.Dir)
	if about.ByHand = len(pages) == 0; about.ByHand { // nothing in there for a model
		return about
	}
	all, left := list(pages)
	if left > 0 {
		all += fmt.Sprintf("\nThere are %d more. If none of these fits, take the nearest one: all of them are searched", left)
	}
	describes, _ := json.Marshal("The name of one of these pages:" + all)
	about.Args = json.RawMessage(`{"type":"object","properties":{"page":{"type":"string","description":` + string(describes) + `},"question":{"type":"string","description":"What you want to know, as one whole sentence that somebody understands without this conversation, in the language of the pages. It also finds lines on other pages"}},"required":["page","question"]}`)
	return about
}

func name(c core.Call) string {
	text := c.Text
	if c.By == core.ByModel {
		text = filled(c).Page
	}
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(text)), suffix)
}

type args struct{ Page, Question string }

func filled(c core.Call) (a args) {
	json.Unmarshal(c.Args, &a)
	return a
}

// page returns the one that is meant, and all of them.
func (h Handbook) page(c core.Call) (Page, []Page, error) {
	pages, _, err := read(h.Dir)
	if err != nil {
		return Page{}, nil, err
	}
	var names []string
	for _, p := range pages {
		if p.Name == name(c) {
			return p, pages, nil
		}
		names = append(names, p.Name)
	}
	if len(names) == 0 {
		return Page{}, nil, errors.New("the handbook has no pages yet")
	}
	return Page{}, nil, fmt.Errorf("the handbook has no page %q, only these: %s", name(c), strings.Join(names, ", "))
}

func (h Handbook) Check(_ context.Context, c core.Call) (string, error) {
	if name(c) == "" {
		return "List the pages of the handbook", nil
	}
	p, _, err := h.page(c)
	return "Open the page " + p.Name + " of the handbook", err
}

func (h Handbook) Run(_ context.Context, c core.Call) (core.Outcome, error) {
	if name(c) == "" {
		return h.list(), nil
	}
	p, pages, err := h.page(c)
	if err != nil { // somebody took it away since Check
		return core.Outcome{Text: "I can't open that page: " + err.Error() + "."}, nil
	}
	// It only says where the model has looked. Whether the answer really stands there, no program can tell.
	o := core.Outcome{Text: p.facts(), Source: core.Source{In: "the handbook", What: []string{p.Name + p.day(", ")}}}
	if c.By != core.ByModel {
		o.Text = p.Name + p.day(", true on ") + "\n\n" + o.Text
		return o, nil
	}
	head := "From the page " + p.Name + ":\n"
	if !p.True.IsZero() {
		head = "How it was" + p.day(" on ") + ", " + ago(p.True, time.Now()) + ", from the page " + p.Name + ":\n"
	}
	o.Text = head + o.Text
	others, nowhere := search(p, pages, filled(c).Question, c.Text)
	for i, l := range others {
		if i == 0 {
			o.Text += "\n\nAnd from other pages:"
		}
		o.Text += "\n- " + l.text + " (" + l.page.Name + l.page.day(", ") + ")"
		if from := l.page.Name + l.page.day(", "); !slices.Contains(o.Source.What, from) {
			o.Source.What = append(o.Source.What, from)
		}
	}
	o.Text += "\n\nAll pages were searched for the question."
	if len(nowhere) > 0 {
		o.Text += " None of them has: " + strings.Join(nowhere, ", ") + "."
	}
	o.Aside = "If the answer isn't in here, it isn't written down. Say so, and don't guess."
	if also := nearby(p, pages, filled(c).Question); len(also) > 0 {
		o.Text += " These pages may fit as well: " + strings.Join(also, ", ") + "."
		o.Aside = "If the answer isn't in here, open a page that may fit as well. If it isn't there either, say that it isn't written down, and don't guess."
	}
	o.Aside += " How something is now, only another tool can tell."
	return o, nil
}

const about = `What you know about this place. It is from the handbook, with the page and the day on which it was true. If the person asks what you know, tell them this. Otherwise it is only for messages about this place. How something is now, only a tool can tell.`

// Known returns the lines that the writer wants every conversation to begin with.
func (h Handbook) Known() (string, []core.Fact) {
	pages, _, _ := read(h.Dir)
	facts, _ := standing(pages)
	if len(facts) == 0 {
		return "", nil
	}
	var names []string
	for _, p := range pages {
		names = append(names, p.Name)
	}
	return about + " There is a page about each of these: " + strings.Join(names, ", ") + ".", facts
}

// standing returns as many whole lines as fit, and how many bytes all of them have.
func standing(pages []Page) (facts []core.Fact, size int) {
	for _, p := range pages {
		for _, text := range p.always() {
			f := core.Fact{Text: p.Name + p.day(", ") + ": " + text, Source: core.Source{In: "the handbook", What: []string{p.Name + p.day(", ")}}}
			if size += len(f.Text) + 3; size <= maxKnown {
				facts = append(facts, f)
			}
		}
	}
	return facts, size
}

func (p Page) always() (all []string) {
	for i, l := range strings.Split(p.safe(), "\n") {
		if text, ok := strings.CutPrefix(l, always); ok && i > 1 && strings.TrimSpace(text) != "" {
			all = append(all, strings.TrimSpace(text))
		}
	}
	return all
}

func (p Page) day(before string) string {
	if p.True.IsZero() {
		return ""
	}
	return before + p.True.Format("2 January 2006")
}

const (
	maxElsewhere = 3 // lines
	maxNearby    = 2 // pages
)

// found is a line that has words of a question.
type found struct {
	page   Page
	text   string
	fits   int     // so many of the words
	weight float64 // a word counts for less the more lines have it
}

// search returns lines of the other pages that fit the question at least as well as the best one on this page. A model
// chooses a page by its first line, and that can't name everything. So this finds the reason for a thing that stands
// with other reasons, and not with the thing. It goes by words, and a line with only one of them is no find.
//
// nowhere are the words of the question that no page has, so that nobody goes on looking for them.
func search(opened Page, pages []Page, question, said string) (all []found, nowhere []string) {
	wanted := words(question + " " + said)
	has := map[string]int{} // in how many lines a word is
	here := 2
	var of [][]string
	for _, p := range pages {
		for i, l := range strings.Split(p.safe(), "\n") {
			if i < 2 || strings.HasPrefix(l, "#") {
				continue
			}
			in := slices.DeleteFunc(words(l), func(w string) bool { return !slices.Contains(wanted, w) })
			for _, w := range in {
				has[w]++
			}
			if p.Name == opened.Name {
				here = max(here, len(in))
				continue
			}
			all, of = append(all, found{page: p, text: strings.TrimLeft(l, "-*+ "), fits: len(in)}), append(of, in)
		}
	}
	for i := range all {
		for _, w := range of[i] {
			all[i].weight += 1 / float64(has[w])
		}
	}
	all = slices.DeleteFunc(all, func(f found) bool { return f.fits < here })
	slices.SortStableFunc(all, func(a, b found) int { return cmp.Compare(b.weight, a.weight) })
	for _, w := range words(question) {
		if !slices.ContainsFunc(pages, func(p Page) bool { return slices.Contains(words(p.Name+" "+p.safe()), w) }) {
			nowhere = append(nowhere, w)
		}
	}
	return all[:min(len(all), maxElsewhere)], nowhere
}

// nearby returns the other pages that say of themselves that they are for words of the question, if the opened one doesn't.
func nearby(opened Page, pages []Page, question string) (names []string) {
	wanted := words(question)
	here := words(opened.Name + " " + opened.Use)
	wanted = slices.DeleteFunc(wanted, func(w string) bool { return slices.Contains(here, w) })
	has := map[string]int{} // in how many such lines a word is
	for _, p := range pages {
		for _, w := range words(p.Name + " " + p.Use) {
			has[w]++
		}
	}
	best := 0.0
	for _, p := range pages {
		weight := 0.0
		for _, w := range words(p.Name + " " + p.Use) {
			if slices.Contains(wanted, w) {
				weight += 1 / float64(has[w])
			}
		}
		switch {
		case weight == 0 || weight < best:
		case weight > best:
			names, best = []string{p.Name}, weight
		default:
			names = append(names, p.Name)
		}
	}
	return names[:min(len(names), maxNearby)]
}

var hyphen = regexp.MustCompile(`([\pL\d])-([\pL\d])`)

// words are those worth looking for, each one once. One thing and several are the same, and so are "Wi-Fi" and "wifi".
func words(text string) (all []string) {
	for _, w := range core.Words(text + " " + hyphen.ReplaceAllString(text, "$1$2")) {
		if len(w) > 3 {
			w = strings.TrimSuffix(w, "s")
		}
		if !slices.Contains(all, w) {
			all = append(all, w)
		}
	}
	return all
}

// facts is the text without the first two lines, which the program says in its own words.
func (p Page) facts() string {
	text := p.safe()
	if p.Use != "" {
		_, text, _ = strings.Cut(text, "\n")
	}
	if !p.True.IsZero() {
		_, text, _ = strings.Cut(text, "\n")
	}
	return strings.TrimSpace(text)
}

func (h Handbook) list() core.Outcome {
	pages, _, err := read(h.Dir)
	switch {
	case err != nil:
		return core.Outcome{Text: "I can't read the handbook: " + err.Error() + ".", Final: true}
	case len(pages) == 0:
		return core.Outcome{Text: "The handbook has no pages yet.", Final: true}
	}
	text := "These topics have a page in the handbook. /handbook " + pages[0].Name + " opens one.\n"
	for _, p := range pages {
		about := strings.TrimPrefix(p.Use, use+" ")
		text += "\n" + p.Name + ": " + strings.TrimPrefix(about, "the person asks ")
	}
	return core.Outcome{Text: text, Final: true}
}

// Introduce says what is in it, for the person who asks and for a model that wants to know itself.
func (h Handbook) Introduce() string {
	pages, _, err := read(h.Dir)
	if err != nil {
		return "I can't read the handbook: " + err.Error() + "."
	}
	var names []string
	for _, p := range pages {
		names = append(names, p.Name)
	}
	if len(names) == 0 {
		return "The handbook has no pages yet."
	}
	return fmt.Sprintf("Pages in the handbook: %d. They are about %s.", len(names), strings.Join(names, ", "))
}

func ago(day, now time.Time) string {
	from, to := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.UTC), time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC)
	switch days := int(to.Sub(from).Hours() / 24); {
	case days <= 0:
		return "today"
	case days == 1:
		return "yesterday"
	default:
		return fmt.Sprintf("%d days ago", days)
	}
}

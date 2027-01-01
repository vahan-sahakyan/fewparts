// Package tools holds what the assistant can do. Every tool is one small type, and passes coretest.Tool.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Remember keeps the person's own words. The model doesn't rewrite them, because it might change a number.
type Remember struct{ Memory core.Memory }

func (Remember) About() core.About {
	return core.About{
		Name:   "remember",
		Does:   core.Adds,
		What:   "Keep something that the person wants to find again later.",
		Args:   json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"Something from earlier in this conversation, word for word. Leave it out to keep the person's last message"},"asked":{"type":"boolean","description":"true if the person wants it kept, in whatever words. Then every conversation has it"}}}`),
		Starts: []string{"remember that", "remember to", "remember", "հիշիր, որ", "հիշիր որ", "հիշիր", "запомни, что", "запомни что", "запомни"},
		Examples: []string{"don't let me forget that the lamp is in the attic", "note this down: the code is on the box",
			"write down that I paid the plumber", "keep in mind that they close early", "save this for later", "add this to my notes",
			"please keep this: the wifi name is on the router", "here is something to look up later: the shop moved to the main street",
			"for my records: the roof was repaired in May", "store this fact, my passport number ends with 44"},
		Others: []string{"what do you do with my notes?", "is your memory any good?", "I can't remember his name", "I lost my notebook",
			"can you delete things that you know?", "can you store pictures?"},
		Offer: "Should I save that?",
		Keeps: true,
		Verbs: []string{"note", "noted", "save", "saved", "store", "stored", "record", "recorded", "log", "logged", "remember", "keep that in mind",
			"keep it in mind", "keep this in mind", "write it down", "write that down", "written it down", "added it", "added that", "added this", "make a note", "jotted"},
	}
}

// Fits is about messages that nobody asked a tool for by name: a question is nothing to keep,
// unless it is a polite way to ask for it.
func (Remember) Fits(text string) bool { return !core.IsQuestion(text) || core.Polite(text) }

func (r Remember) Check(ctx context.Context, c core.Call) (string, error) {
	text := r.text(c)
	if text == "" {
		return "", core.ErrEmpty
	}
	if utf8.RuneCountInString(text) > core.MaxText {
		return "", core.ErrTooLong
	}
	if c.By == core.ByModel { // which may have it from there
		for _, kind := range kinds {
			all, err := r.Memory.List(ctx, kind)
			if err != nil {
				return "", err
			}
			for _, i := range all {
				if i.Talk == "" && strings.EqualFold(strings.TrimSpace(i.Text), text) { // one conversation alone is not enough
					return "", fmt.Errorf("it is in memory already, as %d", i.ID)
				}
			}
		}
	}
	return "Remember: " + text, nil
}

func (r Remember) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	text := r.text(c)
	o, err := keep(ctx, r.Memory, core.Item{Kind: core.Note, Text: text, At: c.At, Key: c.Key})
	if c.By == core.ByModel { // which may have changed the words
		o.Text = "\"" + text + "\"\n" + o.Text
	}
	return o, err
}

func (r Remember) text(c core.Call) string {
	text := strings.TrimSpace(c.Text)
	if rest, ok := core.After(text, r.About().Starts); ok {
		first, size := utf8.DecodeRuneInString(rest)
		text = string(unicode.ToUpper(first)) + rest[size:]
	}
	return text
}

func keep(ctx context.Context, m core.Memory, i core.Item) (core.Outcome, error) {
	id, err := m.Save(ctx, i)
	undo := fmt.Sprintf("/forget_%d", id)
	return core.Outcome{Text: fmt.Sprintf("Saved as %d. Undo: %s", id, undo), Final: true, Saved: id, Undo: undo}, err
}

// Pin keeps a text that goes along with every message.
type Pin struct{ Memory core.Memory }

func (Pin) About() core.About {
	return core.About{Name: "pin", What: "Keep something, and let the model read it with every message.", ByHand: true, Does: core.Adds}
}

func (p Pin) Check(ctx context.Context, c core.Call) (string, error) {
	return Remember{p.Memory}.Check(ctx, c)
}

func (p Pin) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	return keep(ctx, p.Memory, core.Item{Kind: core.Pinned, Text: strings.TrimSpace(c.Text), At: c.At, Key: c.Key})
}

// Find looks into memory, and never changes it: all of it, or what fits some words, a kind or a time.
// The person gets the entries as they are, because the program writes them and not the model.
//
// It has no examples. klab tried some, and then "what is my shoe size?" listed the memory in place of an answer:
// by meaning, a question about the memory and one for the memory are too close. A model that drives needs none.
type Find struct {
	Memory core.Memory
	Kinds  []string
}

func (Find) About() core.About {
	return core.About{
		Name: "find",
		Does: core.Looks,
		What: "Look into memory, from all conversations: count and list it, or search, like /find lamp.",
		Args: json.RawMessage(`{"type":"object","properties":{
			"words":{"type":"string","description":"What to search for. Leave it out to list everything"},
			"pinned":{"type":"boolean","description":"true: only what goes along with every conversation"},
			"since":{"type":"string","pattern":"^\\d{4}-\\d{2}-\\d{2}$","description":"First day, like 2026-12-31"},
			"until":{"type":"string","pattern":"^\\d{4}-\\d{2}-\\d{2}$","description":"Last day"},
			"page":{"type":"integer","description":"2 for the next entries, and so on"}}}`),
	}
}

const page = 15 // entries at once, which still fit on a phone

type query struct {
	Words, Since, Until string
	Pinned              bool
	Page                int
}

var kinds = []string{core.Note, core.Pinned, core.Said}

var nextPage = regexp.MustCompile(`(?:^| )p(\d{1,4})$`)

func (f Find) query(c core.Call) (q query, err error) {
	switch c.By {
	case core.ByModel:
		if len(c.Args) > 0 {
			err = json.Unmarshal(c.Args, &q)
		}
	case core.ByName: // somebody whose message only sounded like it wants to see everything
		q.Words = strings.TrimSpace(c.Text)
		if m := nextPage.FindStringSubmatch(q.Words); m != nil {
			q.Page, _ = strconv.Atoi(m[1])
			q.Words = strings.TrimSpace(strings.TrimSuffix(q.Words, m[0]))
		}
	}
	for _, day := range []string{q.Since, q.Until} {
		if _, wrong := time.Parse(time.DateOnly, day); day != "" && wrong != nil {
			err = fmt.Errorf("there is no day %s", day)
		}
	}
	if q.Words != "" && len(core.Words(q.Words)) == 0 {
		err = errors.New("these words are in nearly every sentence. Take others, like this: /find lamp")
	}
	q.Page = max(1, q.Page)
	return q, err
}

func (f Find) Check(_ context.Context, c core.Call) (string, error) {
	_, err := f.query(c)
	return "Look into memory", err
}

func (f Find) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	q, _ := f.query(c)
	look := f.Kinds
	if q.Pinned {
		look = []string{core.Pinned}
	}
	var found []core.Item
	if q.Words != "" {
		var err error
		if found, err = f.Memory.Search(ctx, q.Words, 200, look...); err != nil {
			return core.Outcome{}, err
		}
	} else {
		for _, kind := range look {
			some, err := f.Memory.List(ctx, kind)
			if err != nil {
				return core.Outcome{}, err
			}
			found = append(found, some...)
		}
		slices.SortStableFunc(found, func(a, b core.Item) int { return b.At.Compare(a.At) }) // newest first
	}
	found = slices.DeleteFunc(found, func(i core.Item) bool {
		day := i.At.Local().Format(time.DateOnly)
		return q.Since != "" && day < q.Since || q.Until != "" && day > q.Until
	})
	if len(found) == 0 {
		return core.Outcome{Text: "Nothing in memory about that.", Final: true}, nil
	}
	for n, i := range found {
		if i.Kind == core.Said && i.Elsewhere(c.Talk) {
			found[n].Kind, found[n].Text = "", "You said in another conversation: "+i.Text
		}
	}
	from, to := min(len(found), (q.Page-1)*page), min(len(found), q.Page*page)
	text := ""
	if q == (query{Page: q.Page}) {
		text = core.Count(ctx, f.Memory) + "\n"
	} else if len(found) > page {
		text = fmt.Sprintf("%d entries fit.\n", len(found))
	}
	text += lines(found[from:to], "There is no page "+strconv.Itoa(q.Page)+".")
	if to < len(found) {
		text += fmt.Sprintf("\n%d of %d. ", to, len(found))
		switch {
		case q == (query{Page: q.Page}):
			text += fmt.Sprintf("More: /find_p%d", q.Page+1)
		case q == (query{Page: q.Page, Words: q.Words}):
			text += fmt.Sprintf("More: /find %s p%d", q.Words, q.Page+1)
		default:
			text += "Ask for more."
		}
	}
	return core.Outcome{Text: strings.TrimSpace(text), Final: true}, nil
}

// Forget deletes one item. The person has to name it by its number, or say yes.
type Forget struct {
	Memory core.Memory
	Log    core.Log   // the conversations that are kept have to forget it too. Both may be nil
	Talks  core.Talks // and so do the ones that go on
}

func (Forget) About() core.About {
	return core.About{Name: "forget", What: "Delete something from memory by its number, like /forget 12.",
		Args:  json.RawMessage(`{"type":"object","properties":{"number":{"type":"integer","description":"The number of the entry, from find"}},"required":["number"]}`),
		Verbs: []string{"deleted", "forgotten", "removed"}}
}

func (f Forget) Check(ctx context.Context, c core.Call) (string, error) {
	id, err := number(c)
	if err != nil {
		return "", errors.New("put the number after it, like this: /forget 12")
	}
	if c.By == core.ByName {
		return fmt.Sprintf("Forget %d", id), nil
	}
	i, err := f.item(ctx, id)
	if err != nil {
		return "", err
	}
	if i.ID == 0 {
		return "", fmt.Errorf("there is no %d in memory. Look with find", id)
	}
	where := "from memory"
	if f.Log != nil || f.Talks != nil {
		where += " and from the kept conversations"
	}
	return "This would be deleted " + where + ":\n" + i.String(), nil
}

func (f Forget) item(ctx context.Context, id int64) (core.Item, error) {
	for _, kind := range kinds {
		all, err := f.Memory.List(ctx, kind)
		if err != nil {
			return core.Item{}, err
		}
		for _, i := range all {
			if i.ID == id {
				return i, nil
			}
		}
	}
	return core.Item{}, nil
}

// number reads which entry is meant, from the model or from behind the slash.
func number(c core.Call) (int64, error) {
	if c.By == core.ByModel {
		var args struct{ Number int64 }
		err := json.Unmarshal(c.Args, &args)
		return args.Number, err
	}
	return strconv.ParseInt(c.Text, 10, 64)
}

func (f Forget) Run(ctx context.Context, c core.Call) (core.Outcome, error) {
	id, _ := number(c)
	i, err := f.item(ctx, id)
	if err != nil {
		return core.Outcome{}, err
	}
	i.ID = id // also if it is of a kind that only another tool knows
	gone := 0
	if f.Log != nil { // first, because without the item nobody could try it again
		if gone, err = f.Log.Forget(i); err != nil {
			return core.Outcome{}, err
		}
	}
	if f.Talks != nil {
		n, err := core.Forget(ctx, f.Talks, i)
		if err != nil {
			return core.Outcome{}, err
		}
		gone = max(gone, n) // mostly the same messages, in two places
	}
	err = f.Memory.Delete(ctx, id)
	if errors.Is(err, core.ErrNotFound) {
		return core.Outcome{Text: fmt.Sprintf("There is no %d in memory.", id), Final: true}, nil
	}
	text := fmt.Sprintf("Forgotten: %d.", id)
	if gone > 0 {
		text += fmt.Sprintf(" The kept conversations lost %d of their messages with it.", gone)
	}
	return core.Outcome{Text: text, Final: true, Gone: i}, err
}

func lines(items []core.Item, none string) string {
	if len(items) == 0 {
		return none
	}
	var all []string
	for _, i := range items {
		all = append(all, i.String())
	}
	return strings.Join(all, "\n")
}

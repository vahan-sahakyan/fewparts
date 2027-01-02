// Package core is the harness: one loop around a model, and the interfaces of the parts it needs.
// It knows no model, database, tool or messenger by name.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// MaxText is the longest text, in characters, that goes into memory.
const MaxText = 2000

var (
	ErrEmpty    = errors.New("the text is empty")
	ErrTooLong  = fmt.Errorf("the text is longer than %d characters", MaxText)
	ErrNotFound = errors.New("it is not in memory")
	ErrChanged  = errors.New("somebody else has changed it")
	ErrNoAnswer = errors.New("the model wrote no answer") // it is there, but has nothing to say, for example
	ErrNoRoom   = fmt.Errorf("%w: it used up its room with thinking", ErrNoAnswer)
)

// Item is one thing in memory.
type Item struct {
	ID   int64
	Kind string // what it is for: a Note, or a kind that a tool of yours made up
	Text string
	At   time.Time
	Key  string // optional. The same Key again saves nothing new, so a caller may repeat itself after a crash

	// Talk is the conversation that it belongs to: only there it comes up by itself, and elsewhere somebody has to search
	// for it. It is for what was only Said. An item without one is for every conversation.
	Talk string

	Near float64 // only from Search: how near it is to the question, see core.Near. 0 if nobody knows
}

const (
	Note   = "note"
	Pinned = "pinned" // goes along with every message
	Said   = "said"   // what the person said in a conversation, see Agent.Keep
)

// Memory is where items live. Every implementation must pass coretest.Memory.
type Memory interface {
	Save(ctx context.Context, i Item) (int64, error) // a known Key: the ID it already has
	Search(ctx context.Context, question string, limit int, kinds ...string) ([]Item, error)
	List(ctx context.Context, kind string) ([]Item, error) // oldest first
	Delete(ctx context.Context, id int64) error            // ErrNotFound if it is not there
}

// Message is one step of a conversation.
type Message struct {
	Role  Role
	Text  string
	Calls []Call // FromModel: the tools it wants to run
	ID    string // FromTool: the Call.ID that this is the result of
}

type Role string

const (
	FromPerson Role = "person"
	FromModel  Role = "model"
	FromTool   Role = "tool"
)

// Prompt is all that a model gets to see.
type Prompt struct {
	System   string
	Messages []Message
	Tools    []About // the model may call these
	Answer   bool    // but not now: it has to answer with what it has
}

// Model writes the next message. Every implementation must pass coretest.Model.
type Model interface {
	Next(ctx context.Context, p Prompt) (Message, error)
}

// Traits is what the harness has to know about a model.
type Traits struct {
	Name   string // for the person, who wants to know which one answers
	Drives bool   // it is good at tool calls, so it gets the tools and decides. Otherwise the program picks one
	Room   int    // see Agent.Room
}

// Switch is a Model that stands for several, of which some can be out of reach. Every message asks for one.
type Switch interface {
	Model
	Now(ctx context.Context) (Model, Traits) // the best one that is there
	Lines(ctx context.Context) []string      // all of them, one line each, for the person
}

// Introducer may be a Tool that has more to say about itself than what it does, such as its rights. It says what is
// true right now.
type Introducer interface{ Introduce() string }

// Knowing may be a Tool that finds by itself what it has about a message, so that a model doesn't have to decide to look.
// That stands beside the message, and not in front of the conversation: what comes before a new message stays the same, and
// a model server reads only what is new. before is what was said just before: by the person, and then the answer.
type Knowing interface {
	Beside(ctx context.Context, text string, before ...string) Beside
}

// Beside is what goes along with a message. Without a Lead, nothing does.
type Beside struct {
	Lead  string // for the model: what the facts are, or that there are none
	Facts []Fact // the best one first
	Tail  string // and what to do if they don't help
}

// Fact is a line from a place where somebody wrote it down.
type Fact struct {
	Text string    // word for word
	In   string    // like "the handbook"
	Page string    // where in there
	Day  time.Time // on which it was true. It is zero if nobody knows
}

// Resting may be a Model that a Switch gives. If nothing comes from it, whoever asked says so, and the next one takes
// over for a while. Writing nothing is no fault by itself: there may be nothing to add to what a tool has said.
type Resting interface{ Rest(why error) }

// Tool is something the harness can do. Every implementation must pass coretest.Tool.
type Tool interface {
	About() About
	// Check looks at a call before it runs, and changes nothing. It says what would happen, in words
	// for the person. Its error is what is wrong with the call, in words that also help the model.
	Check(ctx context.Context, c Call) (string, error)
	// Run does it. The same Call.Key again must not do it twice.
	// An error means that it has to be tried again later, not that the call was wrong.
	Run(ctx context.Context, c Call) (Outcome, error)
}

// About is what the person and the model get to know about a tool.
type About struct {
	Name    string          // one word. The person can always run it with a slash in front
	What    string          // one short sentence. The model reads it with every tool call, so every word costs
	Args    json.RawMessage // a JSON schema for what a model that calls it may fill in. "text" takes the place of the person's words
	Does    Effect          // what it does to the world. The program asks the person by this, and never by what a model thinks
	Outside bool            // what it says was written by others, or by who knows whom: a file, a page, the output of a command
	ByHand  bool            // only the person can call it

	// For choosing the tool without the model. A tool that has neither only runs with its slash.
	Starts   []string // how a message for it can begin
	Examples []string // messages for it. Others are recognised by their meaning
	Others   []string // messages that sound like it and are not for it

	Offer string   // a question like "Should I save that?", for when it is not clear that a message is for it. Empty: never ask
	Keeps bool     // it keeps the person's own words. If they are kept already, there is nothing to offer, see Agent.Keep
	Verbs []string // what a model says that only pretends to have used it, like "saved". Then it gets offered
}

// Effect is what a tool does to the world. A tool that says nothing about it counts as one that Changes.
type Effect int

const (
	Changes Effect = iota // it takes something away or changes it. The person has to say yes, unless they named the tool themselves
	Adds                  // it adds something that is easy to undo. If a model calls it after it read text from Outside, the person has to say yes
	Looks                 // it only looks, so nobody has to ask
)

// Fitter is a Tool that can tell from the message alone that it is not meant, when nobody named it.
type Fitter interface{ Fits(text string) bool }

// Allower is a Tool whose exact call the person can allow for good, with "always" in place of "yes".
type Allower interface {
	Allowed(context.Context, Call) bool
	Allow(context.Context, Call) error
	Allowable(Call) bool // whether "always" is an answer to this one
}

// Retrier is a Tool that can tell whether a call makes up for failed ones. While it waits for a yes, the person sees only
// Outcome.Why of the newest one.
type Retrier interface{ Retries(Call) bool }

// Wanter is a Tool that can tell from the person's own words, in Call.Text or Call.Earlier, that they want exactly this call.
// Then nobody has to ask them again, also if the model has read text from Outside before.
type Wanter interface{ Wanted(Call) bool }

// Call is one use of a tool.
type Call struct {
	ID   string // from the model, if it asked for the call
	Tool string
	By   By
	Args json.RawMessage // only from a model. They fit About.Args
	Text string          // what the person wrote, after the slash if there was one
	More []string        // what they answered when Check found it Unclear
	At   time.Time
	Key  string
	Talk string // the conversation that it came from, see Input.Talk

	// Earlier is what the person wrote before in this conversation, word for word, and nothing that anybody else wrote.
	// It is only there if a model made the call.
	Earlier []string

	// Seen is for a tool that must not take the model's word for something. It is only there if a model made the call.
	Seen []Seen
}

// By says who chose a tool.
type By int

const (
	ByName    By = iota // the person, with a slash
	ByProgram           // the program found that a message is for it
	ByModel             // the model called it
)

// Unclear is an error from Check that only the person can clear up. It is a question for them.
// Their next message goes to Check again, in Call.More.
type Unclear string

func (u Unclear) Error() string { return string(u) }

// Outcome is what a tool has to say. If it is Final, the person gets it as it is.
// Otherwise the model gets it, and answers with it.
type Outcome struct {
	Text   string
	Final  bool
	Brief  string // what the person gets in place of a long Text, if a model called the tool and read all of it
	Saved  int64  // the ID of an item that this put into memory, if any
	Gone   Item   // what this took out of memory, if anything
	Quiet  bool   // the person gets the Text only if nothing else comes, like an answer. For a look that found nothing
	Failed bool   // the try failed
	Why    string // what is left of the Text then, while the next try waits for a yes, see Retrier. Empty: nothing
	Enough bool   // the Text answers the whole message, if nothing else came up. So the model that called the tool writes nothing below it
	Aside  string // a word about it for the model alone, which the person doesn't see

	// Facts are the lines in a Text that the person doesn't get to see. If the answer uses one, it stands below it.
	Facts []Fact

	Undo string // the command that takes this back, like "/forget_3". Text says it too, as "Undo: /forget_3"

	Unclear bool // nothing was done, and Text is a question. The answer goes to Check again, in Call.More

	Chart *Chart // the person sees it behind the answer. A model that called the tool gets only the Text
}

// Words splits a text into the words worth searching for.
func Words(text string) []string {
	split := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	var words []string
	for _, w := range strings.FieldsFunc(strings.ToLower(text), split) {
		if !small[w] {
			words = append(words, w)
		}
	}
	return words
}

// Words that appear in most English sentences. Without this list,
// "what is my ..." would match nearly everything.
var small = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or not of to in on at by for from with about
		i me my you your he she it its we our they their this that these those
		is am are was were be been do does did have has had can could will would should
		what when where which who whom whose why how s t m re ve ll d`) {
		small[w] = true
	}
}

var (
	hyphened = regexp.MustCompile(`[\pL\d]+(?:-[\pL\d]+)+`)
	vowel    = regexp.MustCompile(`[aeiouy]`)
)

// Stems are the words that say what a text is about, each one once and without its ending: "copied" and "copies" are the
// same, and so are "Wi-Fi" and "wifi". It is for English. Words of other languages stay as they are.
func Stems(text string) (all []string) {
	joined := hyphened.ReplaceAllStringFunc(text, func(w string) string { return w + " " + strings.ReplaceAll(w, "-", "") })
	for _, w := range Words(joined) {
		if s := stem(w); !pale[w] && !slices.Contains(all, s) {
			all = append(all, s)
		}
	}
	return all
}

func stem(w string) string {
	if len(w) < 4 || strings.ContainsAny(w, "0123456789") {
		return w
	}
	cut := func(end string) bool { // only if a word is left
		rest, ok := strings.CutSuffix(w, end)
		if ok = ok && len(rest) > 2 && vowel.MatchString(rest); ok {
			w = rest
		}
		return ok
	}
	switch {
	case strings.HasSuffix(w, "ss"), strings.HasSuffix(w, "us"), strings.HasSuffix(w, "is"), strings.HasSuffix(w, "eed"):
	case cut("ies"), cut("ied"):
		w += "y"
	case cut("ing"), cut("ed"):
		if n := len(w); w[n-1] == w[n-2] && !strings.ContainsRune("lsz", rune(w[n-1])) { // "stopped"
			w = w[:n-1]
		}
	default:
		cut("s")
	}
	if len(w) > 3 {
		w = strings.TrimSuffix(w, "e")
	}
	return w
}

// pale are words that don't say what a text is about, next to the small ones. They are only for comparing texts: somebody
// who searches for one of them still finds it.
var pale = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`get gets got getting go goes going went gone doing come comes came take takes took taken make makes made
		put give gives gave use uses used using need needs want wants know knows known knew tell tells told say says said show shows
		see seen look looks looked find found ask asks asked think mean means work works working happen happens happened run runs running ran keep keeps kept let lets
		try please explain describe write writes written wrote call called name names named person question questions thing things something anything nothing everything
		somebody someone anybody anyone nobody everybody everyone somewhere anywhere all any some none no nor cannot isn aren wasn don doesn didn won
		yes ok okay more most much many few lot other another else one two first last next good best better right sure just also only even
		still already again ever never always now today currently moment here there then than so too very really quite maybe up down out off over under into back away
		if because but like as per way kind sort time times own same every each such while until since before after during without
		monday tuesday wednesday thursday friday saturday sunday mondays tuesdays wednesdays thursdays fridays saturdays sundays
		january february march april june july august september october november december`) {
		pale[w] = true
	}
}

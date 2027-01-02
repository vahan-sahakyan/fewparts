package tools

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vahan-sahakyan/fewparts/core"
)

// Chart shows numbers as bars or lines. A model that draws makes up what it doesn't know, and nobody sees that in a
// picture. So every number has to stand in the conversation already, where the model didn't write it: in a message of
// the person, in memory, or in what a tool printed. See vouch.
type Chart struct{}

const (
	maxRows   = 20 // more is too small on a phone, and Slack takes no more
	maxSeries = 4
	maxBars   = 30 // all together
	maxTitle  = 50
	maxLabel  = 60
)

func (Chart) About() core.About {
	return core.About{Name: "chart", What: "Show the person a chart of numbers that they wrote or that a tool printed.",
		Args: json.RawMessage(`{"type":"object","properties":{` +
			`"kind":{"type":"string","enum":["bars","line"],"description":"line only for steps in time"},` +
			`"title":{"type":"string","description":"At most 50 characters"},` +
			`"data":{"type":"string","description":"CSV with a header, one row for each bar or point, at most 20, like:\nfolder,size\nmusic,1.2G\nphotos,800M\nCopy each number with its unit as it stands there, also if the units differ. Never convert: the program turns miles into km by itself. Let a command add up, count and sort"},` +
			`"unit":{"type":"string","description":"Only if the numbers have none, or km to get miles as km"}},"required":["kind","title","data"]}`),
		Does: core.Looks, Verbs: []string{"drawn", "drew", "plotted", "charted"}}
}

func (t Chart) Check(_ context.Context, c core.Call) (string, error) {
	_, err := t.chart(c)
	return "Show a chart", err
}

func (t Chart) Run(_ context.Context, c core.Call) (core.Outcome, error) {
	chart, err := t.chart(c)
	if err != nil {
		return core.Outcome{Text: err.Error()}, nil // Check has said it before
	}
	if c.By != core.ByModel {
		return core.Outcome{Text: chart.Words(), Final: true, Chart: &chart}, nil
	}
	return core.Outcome{Text: "It is done. The person sees the chart below your answer. Say in a sentence what it is about. Don't list the numbers again, and don't compare them: below the chart, the program has written this for the person: " + chart.Note, Chart: &chart}, nil
}

// outermost says which value is the highest and which the lowest, for each column. A model that compares gets that wrong, also
// if it was told. So it stands below the chart, from the program.
func outermost(c core.Chart) string {
	var lines []string
	for i, name := range c.Names {
		most, least := c.Rows[0].Values[i], c.Rows[0].Values[i]
		for _, r := range c.Rows {
			most, least = max(most, r.Values[i]), min(least, r.Values[i])
		}
		number := func(value float64) string { return strings.TrimSpace(core.Number(value) + " " + c.Unit) }
		with := func(value float64) string {
			var all []string
			for _, r := range c.Rows {
				if r.Values[i] == value {
					all = append(all, r.Label)
				}
			}
			return some(all) + " (" + number(value) + ")"
		}
		line := "Highest: " + with(most) + ". Lowest: " + with(least) + "."
		if most == least {
			line = "All are the same: " + number(most) + "."
		}
		if len(c.Names) > 1 {
			line = name + " - " + line
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// chart reads a call. What the person types behind the slash is only the data.
func (Chart) chart(c core.Call) (chart core.Chart, err error) {
	args := struct{ Kind, Title, Data, Unit string }{Title: "Chart", Data: c.Text}
	if c.By == core.ByModel {
		args.Title, args.Data = "", ""
		json.Unmarshal(c.Args, &args)
	}
	chart = core.Chart{Title: strings.Join(strings.Fields(args.Title), " "), Line: args.Kind == "line"}
	if chart.Title == "" || utf8.RuneCountInString(chart.Title) > maxTitle {
		return chart, fmt.Errorf("the title needs 1 to %d characters", maxTitle)
	}
	names, rows, err := table(args.Data)
	if form := (misshapen{}); errors.As(err, &form) && c.By == core.ByModel { // "4,guess,14700" has a worse fault than its form
		if err := vouch(rows, c.Seen); err != nil {
			return chart, err
		}
	}
	if err != nil {
		return chart, err
	}
	chart.Names = names
	switch n := len(names); {
	case len(rows) < 2:
		return chart, errors.New("a chart needs at least 2 rows. Say a single number in words")
	case len(rows) > maxRows:
		return chart, fmt.Errorf("these are %d rows, and only %d fit. Take the largest, or let a command put them together", len(rows), maxRows)
	case n > maxSeries:
		return chart, fmt.Errorf("these are %d values in a row, and only %d fit", n, maxSeries)
	case !chart.Line && n*len(rows) > maxBars:
		return chart, fmt.Errorf("these are %d bars, and only %d fit", n*len(rows), maxBars)
	}
	if c.By == core.ByModel {
		if err := vouch(rows, c.Seen); err != nil {
			return chart, err
		}
	}
	miles, before := "", make([][]amount, len(rows))
	for i, r := range rows {
		before[i] = append(before[i], r.values...)
	}
	if chart.Unit, err = oneUnit(rows, unitName(strings.TrimSpace(args.Unit))); err == nil && chart.Unit == "km" {
		miles = fromMiles(before)
	}
	for _, r := range rows {
		row := core.Row{Label: r.label}
		for _, v := range r.values {
			row.Values = append(row.Values, v.value)
		}
		chart.Rows = append(chart.Rows, row)
	}
	chart.Note = strings.TrimSpace(outermost(chart) + "\n" + miles)
	return chart, err
}

type tableRow struct {
	label  string
	values []amount
}

// misshapen is a table with a row that has too many words. Its numbers are clear all the same, so they come along.
type misshapen struct{ error }

// loose reads such a row.
func loose(cells []string, width int) (one tableRow, ok bool) {
	var numbers []string
	label := cells[0]
	for _, cell := range cells[1:] {
		if _, ok := readAmount(cell); !ok && !strings.ContainsAny(cell, "0123456789") {
			label += " " + cell
			continue
		}
		numbers = append(numbers, cell)
	}
	if all := strings.Join(numbers, ","); width == 2 && len(numbers) > 1 && thousands.MatchString(all) {
		numbers = []string{all}
	}
	for _, cell := range numbers {
		v, ok := readAmount(cell)
		if all := amounts(cell); !ok && len(all) == 1 { // "14700 (guess)"
			v, ok = all[0], true
		}
		if !ok {
			return one, false
		}
		one.values = append(one.values, v)
	}
	one.label = shown(label)
	return one, len(numbers) == width-1
}

// table reads CSV. The first row is a header if no number stands in it behind the first column.
func table(text string) (names []string, rows []tableRow, err error) {
	text = strings.TrimSpace(text)
	if !strings.Contains(text, "\n") {
		text = strings.ReplaceAll(text, `\n`, "\n") // some models write it twice as careful
	}
	r := csv.NewReader(strings.NewReader(text))
	r.TrimLeadingSpace, r.LazyQuotes, r.FieldsPerRecord = true, true, -1
	if first, _, _ := strings.Cut(text, "\n"); !strings.Contains(first, ",") {
		for _, other := range "\t;|" {
			if strings.ContainsRune(first, other) {
				r.Comma = other
				break
			}
		}
	}
	all, err := r.ReadAll()
	if err != nil {
		return nil, nil, fmt.Errorf("the data is not CSV: %w", err)
	}
	if len(all) == 0 || len(all[0]) < 2 {
		return nil, nil, errors.New("the data has to be CSV with a name and a number in each row")
	}
	for i, cells := range all {
		if len(cells) > 2 && (i == 0 || len(all[0]) == 2) { // a,1,234 has only one meaning where each row has one number
			if number := strings.Join(cells[1:], ","); thousands.MatchString(number) {
				all[i] = []string{cells[0], number}
			}
		}
	}
	width, header := len(all[0]), true
	for _, cell := range all[0][1:] {
		_, ok := readAmount(cell)
		header = header && !ok
	}
	if header {
		for i, name := range all[0][1:] {
			if names = append(names, shown(name)); names[i] == "" {
				names[i] = fmt.Sprint("column ", i+2)
			}
		}
		all = all[1:]
	} else if names = []string{""}; width > 2 {
		return nil, nil, errors.New("with several numbers in a row, the first row has to say what they are")
	}
	labels := map[string]bool{}
	for _, name := range names {
		if labels[name] {
			return nil, nil, fmt.Errorf("two columns have the name %q", name)
		}
		labels[name] = true
	}
	clear(labels)
	var form error
	for _, cells := range all {
		one := tableRow{label: shown(cells[0])}
		if len(cells) != width || slices.ContainsFunc(cells[1:], func(c string) bool { _, ok := readAmount(c); return !ok }) {
			if clear, ok := loose(cells, width); ok {
				if rows = append(rows, clear); form == nil {
					form = misshapen{fmt.Errorf("the row %q has more than a name and its numbers. Put all words into the name, without a comma", strings.Join(cells, ","))}
				}
				continue
			}
		}
		switch {
		case len(cells) != width:
			return nil, nil, fmt.Errorf("the row %q has %d cells in place of %d. Write numbers without commas, and a value in every cell", strings.Join(cells, ","), len(cells), width)
		case one.label == "" || utf8.RuneCountInString(one.label) > maxLabel:
			return nil, nil, fmt.Errorf("the name %q needs 1 to %d characters", one.label, maxLabel)
		case labels[one.label]:
			return nil, nil, fmt.Errorf("two rows have the name %q", one.label)
		}
		labels[one.label] = true
		for _, cell := range cells[1:] {
			v, ok := readAmount(cell)
			if !ok {
				return nil, nil, fmt.Errorf("%q in the row %q is not a number", cell, one.label)
			}
			one.values = append(one.values, v)
		}
		rows = append(rows, one)
	}
	return names, rows, form
}

var thousands = regexp.MustCompile(`^\s*\p{Sc}?\s*[-−]?[0-9]{1,3}(?:,[0-9]{3})+(?:\.[0-9]+)?\s*(?:\p{Sc}|\pL+)?\s*$`)

// shown takes out what nobody can see, such as colors of a terminal.
func shown(text string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, text))
}

// vouch looks for every number in what the model didn't write, and takes over the unit that it has there. It says what
// is not there. Two mistakes that a model makes while it copies are caught as well: a number beside the wrong name, if
// both stand in lines of their own, and 300M that lost its M beside 1.2G.
// It can't tell whether a number means what the title says.
func vouch(rows []tableRow, seen []core.Seen) error {
	var texts []seenText
	for _, s := range seen {
		// A command like printf "a 5" prints what the model made up. If all numbers stand in the command, it is no source.
		wrote := unglued(breaks.Replace(s.Asked))
		if asked := append(amounts(wrote), whole(wrote, false)...); !every(rows, func(a amount) bool { return a.in(asked) != nil }) {
			texts = append(texts, readSeen(s.Text, s.Tool != "" && s.Tool != Read{}.About().Name))
		}
	}
	var missing, swapped []string
	converted := ""
	for i := range rows {
		for j := range rows[i].values {
			v := &rows[i].values[j]
			found, elsewhere := lookUp(*v, rows[i].label, others(rows, i), texts)
			switch {
			case found != nil:
				v.unit = found.unit
			case elsewhere:
				swapped = append(swapped, v.text+" for "+rows[i].label)
			default:
				missing = append(missing, v.text)
				if miles := inMiles(*v, texts); miles != "" && converted == "" {
					converted = fmt.Sprintf(". %s comes from %s there. Don't convert: write %s in that row, and km as the unit. The program converts it, and says so below the chart", v.text, miles, miles)
				}
			}
		}
	}
	switch {
	case len(missing) > 0:
		return fmt.Errorf("a chart takes no guesses, and nobody wrote or printed these numbers here: %s. Look them up with a tool first, then copy them as they stand there, without adding up or converting. If no tool has them, say in words that you don't know them. If the person wants a guess, give it in words, and call it one%s", some(missing), converted)
	case len(swapped) > 0:
		return fmt.Errorf("these stand there beside another name or with another unit: %s. Copy each number from the line with its name", some(swapped))
	}
	return nil
}

// inMiles finds the miles that a model made its km from. It may have rounded, or taken 1.6.
func inMiles(km amount, texts []seenText) string {
	for _, text := range texts {
		for _, line := range text {
			for _, a := range line.numbers {
				if is := a.value * kmInMile; a.unit == "mi" && is > 0 && km.unit != "mi" && math.Abs(km.value-is) <= is/100 {
					return core.Number(a.value) + " mi"
				}
			}
		}
	}
	return ""
}

// fromMiles is the note for a chart in km. Each value is there as it was, so that the person can find it again.
func fromMiles(rows [][]amount) string {
	var all []string
	for _, values := range rows {
		for _, v := range values {
			if v.unit == "mi" {
				all = append(all, core.Number(v.value)+" mi = "+core.Number(rounded(v.value*kmInMile))+" km")
			}
		}
	}
	if len(all) == 0 {
		return ""
	}
	return "Converted from miles: " + some(all) + "."
}

// breaks is for what stands in a command as a line break or a tab, and is a letter in front of the next number.
var breaks = strings.NewReplacer(`\\n`, " ", `\\t`, " ", `\n`, " ", `\t`, " ")

func every(rows []tableRow, ok func(amount) bool) bool {
	for _, r := range rows {
		for _, v := range r.values {
			if !ok(v) {
				return false
			}
		}
	}
	return true
}

func some(all []string) string {
	if more := len(all) - 5; more > 0 {
		return strings.Join(all[:5], ", ") + fmt.Sprintf(" and %d more", more)
	}
	return strings.Join(all, ", ")
}

// seenText is a text with its numbers, line by line.
type seenText []seenLine

type seenLine struct {
	words    map[string]bool
	numbers  []amount
	count    int  // of the numbers, each one with spaces as several
	page     bool // no command printed it
	nameless bool // it has nothing but numbers, so they don't belong to another name
}

// readSeen takes the numbers out of a text. In what a command printed, two numbers beside each other stay two. Where a
// link leads says nothing about what stands in front of it.
func readSeen(text string, printed bool) (all seenText) {
	for line := range strings.Lines(text) {
		if line = address.ReplaceAllString(line, ""); !printed {
			line = unglued(line)
		}
		one := seenLine{words: map[string]bool{}, numbers: amounts(line), page: !printed, nameless: !strings.ContainsFunc(line, unicode.IsLetter)}
		one.count = len(one.numbers)
		one.numbers = append(whole(line, printed), one.numbers...)
		for _, w := range parts(line) {
			one.words[w] = true
		}
		all = append(all, one)
	}
	return all
}

func parts(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// others are the words of all names but one.
func others(rows []tableRow, but int) (all [][]string) {
	for i, r := range rows {
		if words := parts(r.label); i != but && len(words) > 0 {
			all = append(all, words)
		}
	}
	return all
}

func (l seenLine) has(words []string) bool {
	return !slices.ContainsFunc(words, func(w string) bool { return !l.words[w] })
}

// lookUp finds a number. Where its name stands in lines with numbers, it has to be in one of those. elsewhere says that
// it is only in another one. But a page about one thing has "Mileage 76,000 km" in a line without the name of the thing.
// That counts if it has no other name of the chart, and if no line with the name has a number in this unit.
func lookUp(v amount, label string, others [][]string, texts []seenText) (found *amount, elsewhere bool) {
	words := parts(label)
	for _, text := range texts {
		var here, there *amount
		own := false   // the number is there, and with no name at all
		named := false // the name has a line with a number of its own
		kinds := map[string]bool{}
		var apart *amount // the number in such a line of a page
		for _, line := range text {
			has := len(words) > 0 && line.has(words)
			match := v.in(line.numbers)
			if has && line.count > len(amounts(label)) {
				for _, n := range line.numbers {
					kinds[n.unit] = true
				}
				if named = true; match != nil && here == nil {
					here = match
				}
				continue
			}
			if match != nil && line.page && apart == nil && !slices.ContainsFunc(others, line.has) &&
				slices.ContainsFunc(line.numbers, func(n amount) bool { return n.unit != "" && n.unit == match.unit && n.value == match.value }) {
				apart = match
			}
			if match != nil && (there == nil || line.nameless && !own) {
				there, own = match, line.nameless
			}
		}
		switch {
		case here != nil:
			return here, false
		case apart != nil && !kinds[apart.unit]:
			if found == nil {
				found = apart
			}
		case there != nil && (!named || own) && found == nil:
			found = there
		case there != nil:
			elsewhere = true
		}
	}
	return found, elsewhere && found == nil
}

// oneUnit brings all values to the same unit, and returns that. Sizes get one that is easy to read.
func oneUnit(rows []tableRow, otherwise string) (string, error) {
	units, most, family, bare := map[string]bool{}, 0.0, "", ""
	for _, r := range rows {
		for i := range r.values {
			v := &r.values[i]
			if v.unit == "" && v.value != 0 { // nothing is nothing in every unit
				v.unit = otherwise
			}
			if v.unit == "" && v.value != 0 {
				bare = v.text
			} else if v.unit != "" {
				units[v.unit] = true
				if s, ok := scales[v.unit]; ok {
					family, most = s.family, max(most, math.Abs(v.value)*s.factor)
				}
			}
		}
	}
	if bare != "" && len(units) > 0 {
		return "", fmt.Errorf("%s has no unit, and others have one. Copy each number with its unit", bare)
	}
	if family != "size" && len(units) < 2 && !(units["mi"] && otherwise == "km") {
		for u := range units {
			return u, nil
		}
		return otherwise, nil
	}
	for u := range units {
		if scales[u].family == "" || scales[u].family != family {
			return "", fmt.Errorf("the numbers have different units, like %q. A chart has one", u)
		}
	}
	best := ladder[family][0]
	for _, u := range ladder[family] {
		if scales[u].factor <= most {
			best = u
		}
	}
	for _, r := range rows {
		for i := range r.values {
			v := &r.values[i]
			if v.unit != "" && v.unit != best {
				v.value = rounded(v.value * scales[v.unit].factor / scales[best].factor)
			}
		}
	}
	return best, nil
}

// rounded keeps what can be seen in a chart. But something never becomes nothing.
func rounded(v float64) float64 {
	digits := 2
	switch size := math.Abs(v); {
	case size >= 100:
		digits = 0
	case size >= 10:
		digits = 1
	case size > 0 && size < 0.01:
		digits = int(math.Ceil(-math.Log10(size)))
	}
	by := math.Pow10(digits)
	return math.Round(v*by) / by
}

package remind

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vahan-sahakyan/fewparts/core"
)

// When reads the time that a person asks for from their own words, and how often. A small model gets this
// wrong, and code either knows it or says so: every error is a core.Unclear, a question for the person.
// What they answer comes in more, and counts more than what was said before.
func When(now time.Time, text string, more ...string) (time.Time, Repeat, error) {
	w := gather(scan(text, false))
	for _, m := range more {
		w = w.with(gather(scan(m, true)))
	}
	if w.every != nil {
		return w.often(now)
	}
	at, err := w.at(now)
	return at, "", err
}

// What is what a message with a time is about: the same words, without the time and the way to ask.
func What(text string) string {
	s := scan(text, false)
	parts, start := s.found, 0
	if _, ok := join(parts); !ok {
		if n := s.lead(); n > 0 {
			parts = parts[:n]
		}
	}
	var left []string // what stands before, between and after the parts of the time
	add := func(from, to int) {
		if from < to {
			left = append(left, text[s.at[from][0]:s.at[to-1][1]])
		}
	}
	for _, f := range parts {
		if f.part == "wake" && f.day == nil {
			continue // it is how they ask, and no time
		}
		from, to := f.from, f.to
		for from > start && small[s.tokens[from-1]] {
			from--
		}
		if s.token(to) == "-" && (s.token(to+1) == "ին" || s.token(to+1) == "ից") {
			to += 2
		}
		for s.token(to) == "օրը" || s.token(to) == "sharp" {
			to++
		}
		add(start, max(from, start))
		start = to
	}
	add(start, len(s.tokens))
	starts := Remind{}.About().Starts
	asked := func(text string) (string, bool) {
		for _, s := range starts { // and nothing behind it
			if strings.EqualFold(glue(text), s) {
				return "", true
			}
		}
		if rest, ok := core.After(text+" ", starts); ok {
			return rest, true
		}
		return text, false
	}
	// "ping me in an hour about the cake": what stands after the time is what it is about.
	whole := strings.ReplaceAll(strings.Join(left, " "), " ,", ",")
	if rest, ok := asked(whole); ok {
		whole = rest
	} else if n := len(left); n > 1 && glued.FindString(left[n-1]) != "" && left[n-1][0] != ',' {
		whole = left[n-1]
		if rest, ok := asked(glue(whole)); ok {
			whole = rest
		}
	}
	if whole = glue(whole); whole == "" {
		return "it's time"
	}
	return whole
}

// These stand in front of a time and belong to it.
var small = words(map[string]bool{"at on in the for by around this next of from starting , в на к с": true})

// These connect a time or the way to ask with what it is about.
var glued = regexp.MustCompile(`^(?i:(?:to|about|that|so that|so|for|because|որ|что|чтобы|о|про|[,.:;-])(?:\s+|$)|[,.:;-]+)`)

func glue(text string) string {
	for {
		text = strings.Trim(text, " \t\n,;:-")
		rest := glued.ReplaceAllString(text, "")
		if rest == text {
			return strings.TrimRight(text, ".")
		}
		text = rest
	}
}

// Timed says whether a text names any time at all.
func Timed(text string) bool { return len(scan(text, false).found) > 0 }

// moment is what a text says about a time. Fields that are nil were not named.
type moment struct {
	in    *time.Duration // from now
	day   *date
	clock *clock
	part  string // of the day: am, pm, morning, noon, evening, night or wake
	odd   string // a question for the person, if something can't be understood
	oddly bool   // odd is about the clock, and not about the day
	every *rule  // it comes again and again
	nth   int    // the day of a month that nobody named
}

// rule is one way to repeat. The clock and the day are in the moment.
type rule struct {
	step            time.Duration // since the last time
	days            string        // of the week, as in a crontab
	monthly, yearly bool
}

type date struct {
	days       int           // from today
	week       *time.Weekday // the next one
	date, year int           // with month; the year may be 0
	month      time.Month
}

type clock struct {
	hour, minute int
	exact        bool // 18:30, 9:00 or 03:00, but not "at 9" or 3:00, which can be in the other half of the day too
}

// found is one part of a time in a text, from one token up to another.
type found struct {
	from, to int
	moment
}

type scanned struct {
	tokens []string
	at     [][]int // where each one stands in the text
	found  []found
}

var token = regexp.MustCompile(`\d{4}-\d{2}-\d{2}|\d{1,2}\.\d{1,2}\.\d{4}|\d+[:.]\d+|\d+|\p{L}+|\S`)

// words turns lists of words into one table. Words are in English, Armenian and Russian.
func words[T any](lists map[string]T) map[string]T {
	table := map[string]T{}
	for list, v := range lists {
		for _, w := range strings.Fields(list) {
			table[w] = v
		}
	}
	return table
}

var (
	numbers = words(map[string]int{
		"one մեկ մեկին один одну одна": 1, "two երկու երկուսին два две": 2, "three երեք երեքին три": 3, "four չորս չորսին четыре": 4,
		"five հինգ հինգին пять": 5, "six վեց վեցին шесть": 6, "seven յոթ յոթին семь": 7, "eight ութ ութին восемь": 8, "nine ինը իննին девять": 9,
		"ten տաս տասը տասին десять": 10, "eleven տասնմեկ տասնմեկին одиннадцать": 11, "twelve տասներկու տասներկուսին двенадцать": 12,
		"fifteen տասնհինգ пятнадцать": 15, "twenty քսան двадцать": 20, "thirty երեսուն тридцать": 30, "forty քառասուն сорок": 40,
		"fifty հիսուն пятьдесят": 50, "ninety девяносто": 90,
	})
	units = words(map[string]time.Duration{
		"second seconds sec secs վայրկյանից секунду секунды секунд":               time.Second,
		"minute minutes min mins րոպեից минуту минуты минут мин":                  time.Minute,
		"hour hours hr hrs h ժամից час часа часов":                                time.Hour,
		"day days օրից день дня дней":                                             24 * time.Hour,
		"week weeks շաբաթից շաբաթվա неделю недели недель":                         7 * 24 * time.Hour,
		"month months year years ամսից ամիս տարուց месяц месяца месяцев год года": 0, // too far away for a guess
	})
	weekdays = words(map[string]time.Weekday{
		"sunday sundays կիրակի воскресенье": time.Sunday, "monday mondays երկուշաբթի понедельник": time.Monday,
		"tuesday tuesdays երեքշաբթի вторник": time.Tuesday, "wednesday wednesdays չորեքշաբթի среду среда": time.Wednesday,
		"thursday thursdays հինգշաբթի четверг": time.Thursday, "friday fridays ուրբաթ пятницу пятница": time.Friday,
		"saturday saturdays շաբաթ субботу суббота": time.Saturday,
	})
	shortDays = words(map[string]time.Weekday{"sun": 0, "mon": 1, "tue tues": 2, "wed": 3, "thu thur thurs": 4, "fri": 5, "sat": 6})
	monthOf   = words(map[string]time.Month{
		"january jan հունվարի января": 1, "february feb փետրվարի февраля": 2, "march mar մարտի марта": 3, "april apr ապրիլի апреля": 4,
		"may մայիսի мая": 5, "june jun հունիսի июня": 6, "july jul հուլիսի июля": 7, "august aug օգոստոսի августа": 8,
		"september sep sept սեպտեմբերի сентября": 9, "october oct հոկտեմբերի октября": 10, "november nov նոյեմբերի ноября": 11,
		"december dec դեկտեմբերի декабря": 12,
	})
	dayparts = words(map[string]string{
		"morning առավոտյան առավոտ утра утром": "morning", "afternoon ցերեկը ցերեկվա дня днём днем": "noon",
		"evening երեկոյան вечера вечером": "evening", "night գիշերը գիշերվա ночи ночью": "night",
	})
	calls = words(map[string]bool{"wake alarm bed արթնացրու разбуди будильник": true}) // nobody gets up at 19:00
	every = words(map[string]bool{"every each ամեն каждый каждую каждое каждые": true})
	ats   = words(map[string]bool{"at @ by around ժամը в к": true})
	leads = words(map[string]bool{"in after within через": true})
	links = words(map[string]bool{"at @ on in the of for , this next - օրը ին в на remind me set a reminder հիշեցրու ինձ напомни мне": true}) // may stand before a time or inside it
)

// scan finds everything in a text that belongs to a time. If the text is an answer to "when?", a bare number is a time too.
func scan(text string, answer bool) scanned {
	s := scanned{at: token.FindAllStringIndex(text, -1)}
	for _, at := range s.at {
		s.tokens = append(s.tokens, strings.ToLower(text[at[0]:at[1]]))
	}
	for i := 0; i < len(s.tokens); {
		m, n := s.read(i, answer)
		if n == 0 {
			i++
			continue
		}
		s.found = append(s.found, found{from: i, to: i + n, moment: m})
		i += n
	}
	return s
}

func (s scanned) token(i int) string {
	if i < 0 || i >= len(s.tokens) {
		return ""
	}
	return s.tokens[i]
}

// phrase says whether these words stand at i.
func (s scanned) phrase(i int, words string) int {
	all := strings.Fields(words)
	for n, w := range all {
		if s.token(i+n) != w {
			return 0
		}
	}
	return len(all)
}

// first is the length of the first of these phrases that stands at i.
func (s scanned) first(i int, phrases ...string) int {
	for _, p := range phrases {
		if n := s.phrase(i, p); n > 0 {
			return n
		}
	}
	return 0
}

func (s scanned) number(i int) (int, int) {
	if n, err := strconv.Atoi(s.token(i)); err == nil {
		return n, 1
	}
	n, ok := numbers[s.token(i)]
	if !ok {
		return 0, 0
	}
	if n >= 20 { // twenty five
		size := 1
		if s.token(i+1) == "-" {
			size = 2
		}
		if m, ok := numbers[s.token(i+size)]; ok && m < 10 {
			return n + m, size + 1
		}
	}
	return n, 1
}

// read reads the part of a time that starts at i, and tells how many tokens it has.
func (s scanned) read(i int, answer bool) (moment, int) {
	for _, try := range []func(int, bool) (moment, int){s.repeated, s.vague, s.relative, s.date, s.clock, s.partOfDay} {
		if m, n := try(i, answer); n > 0 {
			return m, n
		}
	}
	return moment{}, 0
}

const (
	often   = "How often should I remind you? For example every day at 9:00, every monday at 18:30 or every 2 hours."
	endless = "I can't stop by myself on some day. How often should I remind you, without an end? For example every day at 9:00."
	months  = "I can do every month or every year, and nothing in between. How often should I remind you?"
	seconds = "Once a minute is the most that I can do. How often should I remind you?"
)

func (s scanned) repeated(i int, _ bool) (moment, int) {
	if s.token(i) == "daily" && (ats[s.token(i+1)] || s.token(i-1) == "me") {
		return moment{every: &rule{days: "*"}}, 1
	}
	if days, n := s.weekdays(i, true); n > 0 { // on mondays
		return moment{every: &rule{days: days}}, n
	}
	if !every[s.token(i)] {
		return moment{}, 0
	}
	next := i + 1
	if n := s.first(next, "now and then", "now and again", "so often", "once in a while"); n > 0 {
		return moment{odd: often}, n + 1
	}
	if days, n := s.weekdays(next, false); n > 0 {
		return moment{every: &rule{days: days}}, n + 1
	}
	if part := cmp.Or(dayparts[s.token(next)], map[string]string{"утро": "morning", "вечер": "evening"}[s.token(next)]); part != "" {
		return moment{every: &rule{days: "*"}, part: part}, 2
	}
	if day, n := s.date(next, false); n > 0 && day.day.month != 0 && day.day.year == 0 { // every 14 march
		day.every = &rule{yearly: true}
		return day, n + 1
	}
	times, size := time.Duration(1), 0
	if s.token(next) == "other" {
		times, size = 2, 1
	}
	switch s.token(next + size) {
	case "day", "օր", "день":
		if times == 1 {
			return moment{every: &rule{days: "*"}}, 2
		}
	case "month", "ամիս", "месяц", "year", "տարի", "год":
		if times > 1 {
			return moment{odd: months}, 3
		}
		yearly := slices.Contains([]string{"year", "տարի", "год"}, s.token(next))
		return moment{every: &rule{monthly: !yearly, yearly: yearly}}, 2
	}
	step, far := units[s.token(next+size)], false
	if step == 0 {
		step, size, far = s.amount(next)
		size--
	}
	switch {
	case far:
		return moment{odd: months}, size + 2
	case step == 0:
		return moment{}, 0 // every customer
	case step*times < time.Minute:
		return moment{odd: seconds}, size + 2
	}
	return moment{every: &rule{step: step * times}}, size + 2
}

// weekdays reads "monday, wednesday and friday" or "weekday". With several, only "mondays" and "weekdays".
func (s scanned) weekdays(i int, several bool) (days string, n int) {
	t := s.token(i)
	if several != strings.HasSuffix(t, "days") && t != "weekends" {
		return "", 0
	}
	switch strings.TrimSuffix(t, "s") {
	case "weekday", "workday":
		return "1-5", 1
	case "weekend":
		return "0,6", 1
	}
	var on [7]bool
	for at := i; ; {
		day, ok := weekdays[s.token(at)]
		if !ok {
			break
		}
		on[day], n = true, at+1-i
		at++
		for slices.Contains([]string{",", "and", "&", "և", "и"}, s.token(at)) {
			at++
		}
	}
	var all []string
	for day, yes := range on {
		if yes {
			all = append(all, strconv.Itoa(day))
		}
	}
	return strings.Join(all, ","), n
}

// ends says whether a text wants the repeating to stop some day.
func (s scanned) ends() bool {
	for i, t := range s.tokens {
		if t == "until" || t == "till" || t == "до" || t == "մինչև" {
			return true
		}
		if d, n, far := s.amount(i + 1); t == "for" && n > 0 && (far || d >= 24*time.Hour) {
			return true
		}
	}
	return false
}

const which = "Which day do you mean? Say it like \"friday\" or \"14 march\"."

func (s scanned) vague(i int, answer bool) (moment, int) {
	if n := s.first(i, "next week", "next month", "next year", "this week", "this month", "this weekend", "next weekend", "the weekend",
		"հաջորդ շաբաթ", "на следующей неделе", "в следующем месяце", "на выходных"); n > 0 {
		return moment{odd: which}, n
	}
	if n := s.first(i, "a few", "few", "several", "some"); n > 0 {
		if _, unit := units[s.token(i+n)]; unit {
			return moment{odd: when, oddly: true}, n + 1
		}
	}
	// "on the 14th", with no month next to it
	if nth, n := s.number(i); n > 0 && s.token(i-1) == "the" && slices.Contains([]string{"st", "nd", "rd", "th"}, s.token(i+n)) &&
		monthOf[s.token(i+n+1)] == 0 && !(s.token(i+n+1) == "of" && monthOf[s.token(i+n+2)] != 0) && monthOf[s.token(i-2)] == 0 && (s.token(i-2) == "on" || answer) {
		if next := s.token(i + n + 1); next != "" && !links[next] && next != "to" && next != "about" && next != "that" {
			return moment{}, 0 // on the 5th floor
		}
		return moment{odd: which, nth: nth}, n + 1
	}
	return moment{}, 0
}

// amount reads "20 minutes", "an hour and a half", "2.5 hours" or "a couple of days".
func (s scanned) amount(i int) (d time.Duration, n int, far bool) {
	from := i
	times, half := 1.0, false
	switch n, size := s.number(i); {
	case s.first(i, "полчаса", "կես ժամից") > 0:
		return 30 * time.Minute, s.first(i, "полчаса", "կես ժամից"), false
	case s.first(i, "полтора часа") > 0:
		return 90 * time.Minute, 2, false
	case s.first(i, "a couple of", "couple of", "a couple", "пару") > 0:
		times, i = 2, i+s.first(i, "a couple of", "couple of", "a couple", "пару")
	case s.first(i, "a quarter of an", "quarter of an") > 0:
		times, i = 0.25, i+s.first(i, "a quarter of an", "quarter of an")
	case s.first(i, "half an", "half a", "a half", "half") > 0:
		times, i = 0.5, i+s.first(i, "half an", "half a", "a half", "half")
	case size > 0:
		times, i = float64(n), i+size
		if n := s.first(i, "and a half", "ու կես", "с половиной"); n > 0 {
			half, i = true, i+n
		}
	case s.first(i, "an", "a", "another") > 0:
		i++
	default:
		if f, err := strconv.ParseFloat(s.token(i), 64); err == nil { // 2.5
			times, i = f, i+1
		} else if s.token(i) != "час" && s.token(i) != "минуту" && s.token(i) != "неделю" && s.token(i) != "ժամից" {
			return 0, 0, false
		}
	}
	unit, ok := units[s.token(i)]
	if !ok || times > 1000 {
		return 0, 0, false
	}
	i++
	if n := s.first(i, "and a half"); n > 0 && !half {
		half, i = true, i+n
	}
	if half {
		times += 0.5
	}
	return time.Duration(times * float64(unit)), i - from, unit == 0
}

func (s scanned) relative(i int, answer bool) (moment, int) {
	from := i
	led := leads[s.token(i)]
	timer := s.token(i) == "for" && s.start(i) // "set a timer for 10 minutes", but not "to walk for 10 minutes"
	if led || timer {
		i++
	}
	d, n, far := s.amount(i)
	if n == 0 {
		return moment{}, 0
	}
	i += n
	for { // 1 hour and 20 minutes
		skip := 0
		if s.token(i) == "and" {
			skip = 1
		}
		more, n, _ := s.amount(i + skip)
		if n == 0 || more >= d || more == 0 {
			break
		}
		d, i = d+more, i+skip+n
	}
	if s.token(i) == "before" { // before what?
		return moment{odd: when, oddly: true}, i + 1 - from
	}
	after := s.first(i, "from now", "later")
	armenian := strings.HasSuffix(s.token(i-1), "ից")
	if !led && !timer && after == 0 && !armenian && !(answer && from == 0 && i == len(s.tokens)) {
		return moment{}, 0 // it takes 20 minutes
	}
	if far {
		return moment{odd: which}, i + after - from
	}
	if d >= 24*time.Hour && d%(24*time.Hour) == 0 {
		return moment{day: &date{days: int(d / (24 * time.Hour))}, in: &d}, i + after - from
	}
	return moment{in: &d}, i + after - from
}

// start says whether nothing but the way to ask stands before i.
func (s scanned) start(i int) bool {
	before := strings.Join(s.tokens[:i], " ")
	return before == "" || strings.HasSuffix(before, "timer") || strings.HasSuffix(before, "alarm")
}

func (s scanned) date(i int, _ bool) (moment, int) {
	t := s.token(i)
	on := func(d date, n int) (moment, int) { return moment{day: &d}, n }
	if at, err := time.Parse("2006-01-02", t); err == nil {
		return on(date{date: at.Day(), month: at.Month(), year: at.Year()}, 1)
	}
	if at, err := time.Parse("2.1.2006", t); err == nil {
		return on(date{date: at.Day(), month: at.Month(), year: at.Year()}, 1)
	}
	if day, month, ok := strings.Cut(t, "."); ok && len(month) == 2 && !ats[s.token(i-1)] {
		d, _ := strconv.Atoi(day)
		if m, _ := strconv.Atoi(month); d >= 1 && d <= 31 && m >= 1 && m <= 12 && units[s.token(i+1)] == 0 {
			return on(date{date: d, month: time.Month(m)}, 1)
		}
	}
	if n := s.first(i, "day after tomorrow", "վաղը չէ մյուս օրը", "послезавтра"); n > 0 {
		return on(date{days: 2}, n)
	}
	switch t {
	case "today", "այսօր", "сегодня":
		return on(date{}, 1)
	case "tonight":
		return moment{day: &date{}, part: "night"}, 1
	case "tomorrow", "tmrw", "վաղը", "завтра":
		return on(date{days: 1}, 1)
	}
	if day, ok := weekdays[t]; ok {
		return on(date{week: &day}, 1)
	}
	if day, ok := shortDays[t]; ok { // "sat" and "sun" are words too
		_, number := s.number(i + 1)
		if before := s.token(i - 1); number > 0 || before == "on" || before == "next" || before == "this" || strings.Contains(s.token(i+1), ":") {
			return on(date{week: &day}, 1)
		}
	}
	ordinal := func(i int) int { return min(1, s.first(i, "st", "nd", "rd", "th")) }
	year := func(i int) (int, int) {
		if y, err := strconv.Atoi(s.token(i)); err == nil && y >= 2000 && y < 2200 {
			return y, 1
		}
		return 0, 0
	}
	if d, n := s.number(i); n > 0 && d >= 1 && d <= 31 { // 14 march, 5th of january
		n += ordinal(i + n)
		if s.token(i+n) == "of" {
			n++
		}
		if m := monthOf[s.token(i+n)]; m != 0 {
			y, more := year(i + n + 1)
			return on(date{date: d, month: m, year: y}, n+1+more)
		}
	}
	if m := monthOf[t]; m != 0 { // march 14
		n := 1
		if s.token(i+n) == "the" {
			n++
		}
		if d, size := s.number(i + n); size > 0 && d >= 1 && d <= 31 {
			n += size
			n += ordinal(i + n)
			y, more := year(i + n)
			return on(date{date: d, month: m, year: y}, n+more)
		}
	}
	return moment{}, 0
}

func (s scanned) clock(i int, answer bool) (moment, int) {
	if before := s.token(i - 1); before == "before" || before == "until" || before == "till" || before == "after" { // no exact time
		if _, n := s.timeOfDay(i, answer); n > 0 {
			return moment{odd: when, oddly: true}, n
		}
		return moment{}, 0
	}
	return s.timeOfDay(i, answer)
}

func (s scanned) timeOfDay(i int, answer bool) (moment, int) {
	from := i
	led := ats[s.token(i)] || s.token(i) == "for" && s.start(i)
	if led {
		i++
	} else {
		led = s.first(i+1, "- ին") > 0 && dayparts[s.token(i-1)] != "" // երեկոյան 7-ին
	}
	if n := s.first(i, "noon", "midday", "կեսօրին", "полдень"); n > 0 {
		return moment{clock: &clock{hour: 12, exact: true}}, i + n - from
	}
	if n := s.first(i, "midnight", "կեսգիշերին", "полночь"); n > 0 {
		return moment{clock: &clock{hour: 24, exact: true}}, i + n - from
	}
	c := clock{hour: -1}
	bad := moment{odd: "I can't read that as a time of the day. Say it like 9:00 or 18:30.", oddly: true}

	// half past six, quarter to eight, ten past nine
	minutes, n := s.number(i)
	if size := s.first(i, "a half", "half"); size > 0 {
		minutes, n = 30, size
	} else if size := s.first(i, "a quarter", "quarter"); size > 0 {
		minutes, n = 15, size
	}
	if n > 0 {
		j := i + n
		if s.token(j) == "minutes" {
			j++
		}
		way := s.token(j)
		if hour, size := s.number(j + 1); size > 0 && hour >= 1 && hour <= 12 && minutes < 60 && slices.Contains([]string{"past", "to", "till"}, way) {
			if way != "past" {
				hour, minutes = (hour+10)%12+1, 60-minutes
			}
			c, i = clock{hour: hour, minute: minutes}, j+1+size
		}
	}
	marked := c.hour >= 0
	if !marked {
		t := s.token(i)
		h, m, split := strings.Cut(strings.Replace(t, ".", ":", 1), ":")
		hour, size := s.number(i)
		switch {
		case split && (led || strings.Contains(t, ":")):
			hour, _ := strconv.Atoi(h)
			minute, _ := strconv.Atoi(m)
			if hour > 24 || minute > 59 || len(m) != 2 {
				return bad, i + 1 - from
			}
			c, i, marked = clock{hour: hour, minute: minute, exact: h[0] == '0' || hour >= 7}, i+1, true
		case size > 0:
			c, i = clock{hour: hour}, i+size
			if minute, more := s.number(i); led && more > 0 && numbers[s.token(i)] >= 10 { // at six thirty
				c.minute, i = minute, i+more
			}
		default:
			return moment{}, 0
		}
	}
	part := ""
	if n := s.first(i, "am", "a . m ."); n > 0 {
		part, i, marked = "am", i+n, true
	} else if n := s.first(i, "pm", "p . m ."); n > 0 {
		part, i, marked = "pm", i+n, true
	} else if n := s.first(i, "o'clock", "o ' clock", "o ’ clock", "oclock", "часов", "часа", "час"); n > 0 {
		i, marked = i+n, true
	} else if dayparts[s.token(i)] != "" { // 8 вечера
		marked = true
	}
	if !led && !marked && !(answer && s.bare(from)) {
		return moment{}, 0 // buy 2 lamps
	}
	if _, unit := units[s.token(i)]; unit && !marked {
		return moment{}, 0
	}
	if c.hour > 24 || part != "" && (c.hour > 12 || c.hour == 0) {
		return bad, i - from
	}
	c.exact = c.exact || c.hour == 0 || c.hour > 12
	return moment{clock: &c, part: part}, i - from
}

// bare says whether a number at i is likely a time in an answer, like "9" or "tomorrow 9".
func (s scanned) bare(i int) bool {
	_, day := weekdays[s.token(i-1)]
	return i == 0 && len(s.tokens) <= 2 || day || i > 0 && s.tokens[i-1] == "tomorrow" || i > 0 && s.tokens[i-1] == "today"
}

func (s scanned) partOfDay(i int, answer bool) (moment, int) {
	t := s.token(i)
	if calls[t] {
		return moment{part: "wake"}, 1
	}
	if answer && i == 0 && (t == "am" || t == "pm") {
		return moment{part: t}, 1
	}
	part := dayparts[t]
	if part == "" {
		return moment{}, 0
	}
	// "tomorrow morning", "in the evening" or "at night", but not "an evening dress"
	before := s.token(i - 1)
	_, day := weekdays[before]
	if t[0] >= 0x80 || answer || day || slices.Contains([]string{"the", "this", "at", "tomorrow", "today"}, before) {
		m := moment{part: part}
		if before == "this" {
			m.day = &date{}
		}
		return m, 1
	}
	return moment{}, 0
}

const when = "When should I remind you? For example in 20 minutes, tomorrow at 9:00 or friday at 18:30."

// gather puts the parts of a text together. If they contradict each other, the time that the text
// begins with counts: "at 8 about the meeting at 10".
func gather(s scanned) moment {
	all, ok := join(s.found)
	if all.every != nil && s.ends() {
		return moment{odd: endless}
	}
	if ok {
		return all
	}
	if n := s.lead(); n > 0 {
		first, _ := join(s.found[:n])
		return first
	}
	return moment{odd: "I see more than one time in that. When should I remind you?", oddly: true, day: all.day}
}

// lead is how many parts of a time stand at the beginning of a text, if they are enough for a time.
func (s scanned) lead() int {
	next, n := 0, 0
	for _, f := range s.found {
		for next < f.from && links[s.tokens[next]] {
			next++
		}
		if next != f.from {
			break
		}
		next, n = f.to, n+1
	}
	if first, ok := join(s.found[:n]); ok && (first.in != nil || first.clock != nil || first.every != nil && first.every.step != 0) {
		return n
	}
	return 0
}

func join(parts []found) (m moment, ok bool) {
	ok = true
	for _, f := range parts {
		p := f.moment
		if p.in != nil && (m.in != nil && *m.in != *p.in) || p.clock != nil && m.clock != nil && *p.clock != *m.clock ||
			p.day != nil && m.day != nil && !p.day.same(*m.day) ||
			p.every != nil && m.every != nil && *p.every != *m.every || p.nth != 0 && m.nth != 0 && p.nth != m.nth ||
			p.part != "" && m.part != "" && p.part != m.part && p.part != "wake" && m.part != "wake" && !(m.part == "night" && p.part == "evening") {
			ok = false
			continue
		}
		if p.part != "" && (m.part == "" || m.part == "wake") {
			m.part = p.part
		}
		if m.in == nil {
			m.in = p.in
		}
		if m.day == nil {
			m.day = p.day
		}
		if m.clock == nil {
			m.clock = p.clock
		}
		if m.every == nil {
			m.every = p.every
		}
		if m.nth == 0 {
			m.nth = p.nth
		}
		if m.odd == "" {
			m.odd, m.oddly = p.odd, p.oddly
		}
	}
	if m.every != nil && m.every.monthly && m.nth != 0 && m.odd == which { // now somebody named the month
		m.odd = ""
	}
	if m.in != nil && *m.in%(24*time.Hour) != 0 && (m.clock != nil || m.day != nil && !m.day.same(date{})) { // in 20 minutes, and on friday
		ok = false
	}
	return m, ok
}

func (d date) same(e date) bool {
	if d.week != nil && e.week != nil {
		return *d.week == *e.week
	}
	return d.week == nil && e.week == nil && d == e
}

// with changes what an answer names, and keeps the rest.
func (m moment) with(a moment) moment {
	if a.in != nil {
		return a
	}
	if a.every != nil {
		return a
	}
	if m.every != nil && a.nth != 0 {
		m.nth, a.odd = a.nth, ""
	}
	if a.odd != "" && a.day == nil && a.clock == nil {
		m.odd, m.oddly = a.odd, a.oddly
		return m
	}
	if a.day != nil {
		m.day, m.in = a.day, nil
		if !m.oddly {
			m.odd = ""
		}
	}
	if a.clock != nil {
		m.clock, m.part = a.clock, a.part
		if m.day == nil {
			m.in = nil
		}
		if m.oddly {
			m.odd = ""
		}
	} else if a.part != "" {
		m.part = a.part
	}
	return m
}

func ask(format string, a ...any) error { return core.Unclear(fmt.Sprintf(format, a...)) }

// often works out how often, and the first time. A day that was named is where it starts.
func (m moment) often(now time.Time) (at time.Time, r Repeat, err error) {
	now = now.In(time.Local)
	rule, once := *m.every, m
	once.every = nil
	switch {
	case m.odd != "":
		return at, "", ask("%s", m.odd)
	case m.clock == nil && rule.step != 0 && rule.step%(24*time.Hour) != 0:
		return now.Add(rule.step), Repeat("@every " + rule.step.String()), nil
	case rule.monthly && m.nth == 0:
		return at, "", ask("On which day of the month, and at what time? For example on the 5th at 10:00.")
	case rule.yearly && (m.day == nil || m.day.month == 0):
		return at, "", ask("On which day of the year, and at what time? For example 14 march at 10:00.")
	case m.clock == nil:
		return at, "", ask("At what time? For example 9:00 or 18:30.")
	}
	if m.day == nil { // the clock has to be clear for any day, and tomorrow is one
		once.day = &date{days: 1}
	}
	if at, err = once.at(now); err != nil {
		return at, "", err
	}
	if rule.step != 0 {
		if today := at.AddDate(0, 0, -1); m.day == nil && today.After(now) {
			at = today
		}
		return at, Repeat("@every " + rule.step.String()), nil
	}
	day, month := "*", "*"
	switch {
	case rule.monthly:
		day = strconv.Itoa(m.nth)
	case rule.yearly:
		day, month = strconv.Itoa(at.Day()), strconv.Itoa(int(at.Month()))
	}
	r = Repeat(fmt.Sprintf("%d %d %s %s %s", at.Minute(), at.Hour(), day, month, cmp.Or(rule.days, "*")))
	from := now
	if m.day != nil {
		from = at.Add(-time.Minute)
	}
	if at = r.Next(at, from); at.IsZero() {
		return at, "", ask("There is no such day. Which one do you mean?")
	}
	return at, r, nil
}

// at works out the time, or asks.
func (m moment) at(now time.Time) (time.Time, error) {
	now = now.In(time.Local)
	if m.odd != "" {
		return time.Time{}, ask("%s", m.odd)
	}
	today := func(plus int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+plus, 0, 0, 0, 0, time.Local)
	}
	if m.in != nil && m.clock == nil {
		if *m.in <= 0 {
			return now, ask(when)
		}
		if m.day != nil && m.day.days > 0 {
			return now.AddDate(0, 0, m.day.days), nil // at the same time of the day, also if the clocks change
		}
		return now.Add(*m.in), nil
	}
	day := today(0)
	if d := m.day; d != nil {
		switch {
		case d.week != nil:
			day = today((int(*d.week) - int(now.Weekday()) + 7) % 7)
		case d.month != 0:
			year := d.year
			if year == 0 {
				year = now.Year()
			}
			day = time.Date(year, d.month, d.date, 0, 0, 0, 0, time.Local)
			if d.year == 0 && day.Before(today(0)) {
				day = time.Date(year+1, d.month, d.date, 0, 0, 0, 0, time.Local)
			}
			if day.Day() != d.date {
				return day, ask("There is no %d %s. Which day do you mean?", d.date, d.month)
			}
		default:
			day = today(d.days)
		}
	}
	if m.clock == nil {
		if m.day != nil {
			return day, ask("At what time on %s? For example 9:00 or 18:30.", day.Format("Monday, 2 January"))
		}
		return day, ask(when)
	}

	c := *m.clock
	on := func(day time.Time, hour int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), hour, c.minute, 0, 0, time.Local)
	}
	either := func() (time.Time, error) {
		early, late := fmt.Sprintf("%02d:%02d", c.hour%12, c.minute), fmt.Sprintf("%02d:%02d", c.hour%12+12, c.minute)
		return day, core.OneOf{Unclear: core.Unclear("Do you mean " + early + " or " + late + "?"), Answers: []string{early, late}}
	}
	isToday := day.Equal(today(0))
	hour := c.hour
	if !c.exact || c.hour <= 12 && (m.part == "pm" || m.part == "evening" || m.part == "night") {
		switch m.part {
		case "am":
			hour = c.hour % 12
		case "pm":
			hour = c.hour%12 + 12
		case "morning", "wake":
			if hour == 12 || m.part == "wake" && hour < 4 {
				return either()
			}
		case "noon":
			hour = c.hour%12 + 12
		case "evening":
			if hour == 12 || hour < 4 {
				return either()
			}
			hour += 12
		case "night":
			switch {
			case hour == 12:
				hour = 24
			case hour >= 6:
				hour += 12
			case !isToday:
				return either()
			case m.day != nil: // tonight at 1
				hour += 24
			}
		default:
			if !isToday {
				if hour < 7 {
					return either()
				}
				break
			}
			// The next time that a clock shows it, unless that is at night.
			at := on(day, hour)
			for !at.After(now) {
				hour += 12
				at = on(day, hour)
			}
			if at.Hour() < 7 || m.day != nil && hour >= 24 {
				return either()
			}
		}
	}
	at := on(day, hour)
	if !at.After(now) {
		switch {
		case m.day == nil:
			at = on(today(1), hour)
		case m.day.week != nil:
			at = on(today(7), hour)
		default:
			return at, ask("%s is already over. When should I remind you?", at.Format("15:04 on Monday, 2 January"))
		}
	}
	return at, nil
}

package tools

import (
	"cmp"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// amount is a number as it stands in a text, with its unit if it has one.
type amount struct {
	text     string
	value    float64
	decimals int
	unit     string
}

const kmInMile = 1.609344

type scale struct {
	family string
	factor float64
}

// scales are the units that can stand in one list next to each other. Programs mean 1024 with K and KiB. With KB, some
// mean 1000, and next to each other in one list that is a difference that nobody can see.
var (
	scales = map[string]scale{"ms": {"time", 1e-3}, "s": {"time", 1}, "min": {"time", 60}, "h": {"time", 3600},
		"km": {"length", 1}, "mi": {"length", kmInMile}}
	ladder = map[string][]string{"size": {"B", "KB", "MB", "GB", "TB"}, "time": {"ms", "s", "min", "h"}, "length": {"km"}} // miles become km, and never the other way
	spoken = map[string]float64{}
)

func init() {
	for i, u := range ladder["size"] {
		scales[u] = scale{"size", math.Pow(1024, float64(i))}
	}
	for i, w := range strings.Fields("zero one two three four five six seven eight nine ten eleven twelve") {
		spoken[w] = float64(i) // whoever dictates gets these as words
	}
}

var (
	numberIn = regexp.MustCompile(`[-−]?(?:[0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(?:\.[0-9]+)?|\b(?i:zero|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\b`)
	sizeUnit = regexp.MustCompile(`^(?:([kKMGT])i?[bB]?|[bB]|[bB]ytes)$`)
	unitHere = regexp.MustCompile(`^(?:%|\p{Sc}|°?\pL+)`)
	// 15 500 is one number in many languages. In a table it can be two, see amounts and whole.
	spacedIn = regexp.MustCompile(`[-−]?\b[0-9]{1,3}(?:[ \x{a0}\x{2009}\x{202f}][0-9]{3})+\b(?:\.[0-9]+)?`)
	gap      = regexp.MustCompile(`[ \x{a0}\x{2009}\x{202f}]`)
)

// amounts finds all numbers in a text. Not the 1 in sda1, and not what comes after the second point of a version.
func amounts(text string) (all []amount) {
	for _, at := range numberIn.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:at[0]])
		found := text[at[0]:at[1]]
		if unicode.IsLetter(before) || unicode.IsDigit(before) || before == '_' || before == '.' {
			if found[0] != '-' { // in 2026-12 it is no sign
				continue
			}
			found = found[1:]
		}
		v, ok := spoken[strings.ToLower(found)]
		a := amount{text: found, value: v}
		if !ok {
			plain := strings.NewReplacer(",", "", "−", "-").Replace(found)
			a.value, _ = strconv.ParseFloat(plain, 64)
			if _, rest, ok := strings.Cut(plain, "."); ok {
				a.decimals = len(rest)
			}
			if a.unit = unitAt(text[at[1]:]); a.unit == "" && unicode.Is(unicode.Sc, before) {
				a.unit = string(before)
			}
		}
		all = append(all, a)
	}
	return all
}

// glued is a word with its number right behind it, as in "Mileage76,000 km". Pages have that where two things stand beside
// each other on the screen. The number needs a unit, because in sda1,100 and SHA256 it belongs to the name.
var glued = regexp.MustCompile(`(\pL{3})([0-9]{1,3}(?:[, \x{a0}\x{2009}\x{202f}]?[0-9]{3})*(?:\.[0-9]+)? ?(?:\p{Sc}|%|(?i:km|mi|miles?)\b))`)

func unglued(text string) string { return glued.ReplaceAllString(text, "$1 $2") }

// whole finds the numbers with spaces between their thousands. With signed, only those with a currency beside them, which
// two numbers of a table don't have.
func whole(text string, signed bool) (all []amount) {
	for _, at := range spacedIn.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:at[0]])
		if before == '.' || before == ',' || before == '_' {
			continue
		}
		sign := ""
		if unicode.Is(unicode.Sc, before) {
			sign = string(before)
		}
		for _, a := range amounts(sign + gap.ReplaceAllString(text[at[0]:at[1]], "") + text[at[1]:]) {
			if !signed || unicode.Is(unicode.Sc, first(a.unit)) {
				all = append(all, a)
			}
			break // the others come by themselves
		}
	}
	return all
}

// unitAt reads a unit right behind a number. After a space, only one that can't be anything else.
func unitAt(rest string) string {
	after, apart := strings.CutPrefix(rest, " ")
	u := unitHere.FindString(after)
	if next, _ := utf8.DecodeRuneInString(after[len(u):]); unicode.IsDigit(next) { // 2m30s, and other codes
		return ""
	}
	if name := unitName(u); !apart || u == "%" || unicode.Is(unicode.Sc, first(u)) || scales[name].family != "" && len(u) > 1 {
		return name
	}
	return ""
}

func first(text string) rune {
	r, _ := utf8.DecodeRuneInString(text)
	return r
}

func unitName(u string) string {
	if m := sizeUnit.FindStringSubmatch(u); m != nil {
		if m[1] == "" {
			return "B"
		}
		return strings.ToUpper(m[1]) + "B"
	}
	switch strings.ToLower(u) {
	case "km", "kms", "kilometer", "kilometers", "kilometre", "kilometres":
		return "km"
	case "mi", "mile", "miles":
		return "mi"
	}
	return u
}

// readAmount reads a cell that has nothing but a number and maybe its unit.
func readAmount(cell string) (amount, bool) {
	cell = strings.TrimSpace(cell)
	bare, sign := cell, ""
	if r := first(cell); unicode.Is(unicode.Sc, r) {
		sign, bare = string(r), strings.TrimSpace(cell[utf8.RuneLen(r):])
	}
	if at := spacedIn.FindStringIndex(bare); at != nil && at[0] == 0 { // a cell has one number, so this can't be two
		bare = gap.ReplaceAllString(bare[:at[1]], "") + bare[at[1]:]
	}
	all := amounts(bare)
	if len(all) != 1 || !strings.HasPrefix(bare, all[0].text) {
		return amount{}, false
	}
	a, rest := all[0], strings.TrimSpace(bare[len(all[0].text):])
	if sign != "" && rest != "" && rest != sign {
		return amount{}, false
	}
	if rest != "" && (rest != unitHere.FindString(rest) || a.text == "") {
		return amount{}, false
	}
	a.text, a.unit = cell, cmp.Or(unitName(rest), sign)
	return a, true
}

// in finds an amount among others. 12.8 stands for 12.83 as well. A unit that both have must be the same.
func (a amount) in(all []amount) *amount {
	for i, b := range all {
		value := b.value
		if b.decimals > a.decimals {
			by := math.Pow10(a.decimals)
			value = math.Round(value*by) / by
		}
		if value == a.value && (a.unit == "" || b.unit == "" || a.unit == b.unit) {
			if found := all[i]; found.unit == "" {
				found.unit = a.unit
				return &found
			}
			return &all[i]
		}
	}
	return nil
}

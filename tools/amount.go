package tools

import (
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

type scale struct {
	family string
	factor float64
}

// scales are the units that can stand in one list next to each other. Programs mean 1024 with K and KiB. With KB, some
// mean 1000, and next to each other in one list that is a difference that nobody can see.
var (
	scales = map[string]scale{"ms": {"time", 1e-3}, "s": {"time", 1}, "min": {"time", 60}, "h": {"time", 3600}}
	ladder = map[string][]string{"size": {"B", "KB", "MB", "GB", "TB"}, "time": {"ms", "s", "min", "h"}}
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
	unitHere = regexp.MustCompile(`^(?:%|°?\pL+)`)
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
			a.unit = unitAt(text[at[1]:])
		}
		all = append(all, a)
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
	if name := unitName(u); !apart || u == "%" || scales[name].family != "" && len(u) > 1 {
		return name
	}
	return ""
}

func unitName(u string) string {
	if m := sizeUnit.FindStringSubmatch(u); m != nil {
		if m[1] == "" {
			return "B"
		}
		return strings.ToUpper(m[1]) + "B"
	}
	return u
}

// readAmount reads a cell that has nothing but a number and maybe its unit.
func readAmount(cell string) (amount, bool) {
	cell = strings.TrimSpace(cell)
	all := amounts(cell)
	if len(all) != 1 || !strings.HasPrefix(cell, all[0].text) {
		return amount{}, false
	}
	a, rest := all[0], strings.TrimSpace(cell[len(all[0].text):])
	if rest != "" && (rest != unitHere.FindString(rest) || a.text == "") {
		return amount{}, false
	}
	a.text, a.unit = cell, unitName(rest)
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

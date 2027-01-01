// Package pieces cuts a text for a messenger that takes only so much at once.
package pieces

import (
	"strings"
	"unicode"
)

// Of says where to cut, so that no piece is larger than most: at the end of a line if it can, then at a space, then
// anywhere. size is how much the messenger counts for a character.
func Of(text string, most int, size func(rune) int) (all [][2]int) {
	from := 0
	for {
		from = len(text) - len(strings.TrimLeftFunc(text[from:], unicode.IsSpace))
		if from == len(text) {
			return all
		}
		rest := text[from:]
		end, sum := len(rest), 0
		for i, r := range rest {
			if sum += size(r); sum > most {
				end = i
				break
			}
		}
		if end < len(rest) {
			if i := strings.LastIndexByte(rest[:end], '\n'); i > end/2 {
				end = i
			} else if i := strings.LastIndexByte(rest[:end], ' '); i > end/2 {
				end = i
			}
		}
		if piece := strings.TrimSpace(rest[:end]); piece != "" {
			all = append(all, [2]int{from, from + len(piece)})
		}
		from += end
	}
}

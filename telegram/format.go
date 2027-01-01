package telegram

import (
	"regexp"
	"strings"

	"github.com/vahan-sahakyan/fewparts/core"
)

// mark is a part of a text that Telegram shows in another way.
type mark struct {
	kind     string
	from, to int // bytes
}

// entity is a mark as Telegram wants it, counted in units of UTF-16.
type entity struct {
	Kind   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
}

// format puts an answer together. What a command said is folded up below the words of the model, because
// those tell the same. If there are no words, it is the answer. Only the words are read as Markdown: in everything
// else, a star is a star.
func format(parts []core.Part) (string, []mark) {
	var b page
	words := false
	for _, p := range parts {
		words = words || p.Kind == core.Written
	}
	for _, p := range parts {
		switch {
		case p.Kind == core.Written:
			b.markdown(p.Text)
		case p.Kind == core.Printed && words:
			b.add("expandable_blockquote", p.Text)
		case p.Kind == core.Printed:
			b.add("pre", p.Text)
		default:
			b.add("", p.Text)
		}
	}
	return b.text.String(), b.marks
}

type page struct {
	text  strings.Builder
	marks []mark
}

func (b *page) add(kind, text string) {
	from := b.text.Len()
	b.text.WriteString(text)
	if kind != "" && strings.TrimSpace(text) != "" {
		b.marks = append(b.marks, mark{kind, from, b.text.Len()})
	}
}

var (
	fence   = regexp.MustCompile("^ {0,3}```")
	heading = regexp.MustCompile(`^#{1,6} +`)
	inline  = regexp.MustCompile("`[^`\n]+`|\\*\\*[^*\\s](?:[^\n]*?[^\\s])??\\*\\*")
)

// markdown takes what models write most: code, bold and headings. Everything else stays as they wrote it.
func (b *page) markdown(text string) {
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		if i > 0 {
			b.add("", "\n")
		}
		if fence.MatchString(lines[i]) {
			end := i + 1
			for end < len(lines) && !fence.MatchString(lines[end]) {
				end++
			}
			if end < len(lines) { // without an end, it is no block
				b.add("pre", strings.Join(lines[i+1:end], "\n"))
				i = end
				continue
			}
		}
		if head := heading.FindString(lines[i]); head != "" {
			b.line(lines[i][len(head):], "bold")
			continue
		}
		b.line(lines[i], "")
	}
}

// line is one line, or what is bold in one. Code can't be bold.
func (b *page) line(text, kind string) {
	for {
		at := inline.FindStringIndex(text)
		if at == nil {
			b.add(kind, text)
			return
		}
		b.add(kind, text[:at[0]])
		if found := text[at[0]:at[1]]; found[0] == '`' {
			b.add("code", found[1:len(found)-1])
		} else {
			b.line(found[2:len(found)-2], "bold")
		}
		text = text[at[1]:]
	}
}

// within gives the marks for one piece of the text, which goes from one byte to another.
func within(text string, marks []mark, from, to int) (all []entity) {
	for _, m := range marks {
		if a, z := max(m.from, from), min(m.to, to); a < z {
			all = append(all, entity{m.kind, units(text[from:a]), units(text[a:z])})
		}
	}
	return all
}

// units counts a character outside the basic plane, such as most emoji, as two.
func units(text string) (n int) {
	for _, r := range text {
		if n++; r > 0xFFFF {
			n++
		}
	}
	return n
}

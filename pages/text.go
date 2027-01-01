package pages

import (
	"bytes"
	"io"
	"net/url"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const maxLink = 200 // bytes. What is longer is mostly for counting visitors, and costs the model more than it helps

// left out is what nobody sees, or what is no text. Without JavaScript, <noscript> mostly asks to switch it on.
var leftOut = map[atom.Atom]bool{atom.Head: true, atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Svg: true,
	atom.Iframe: true, atom.Object: true, atom.Select: true, atom.Datalist: true, atom.Textarea: true, atom.Canvas: true, atom.Audio: true, atom.Video: true}

// blocks begin and end a line.
var blocks = map[atom.Atom]bool{atom.Address: true, atom.Article: true, atom.Aside: true, atom.Blockquote: true, atom.Body: true, atom.Dd: true,
	atom.Details: true, atom.Dialog: true, atom.Div: true, atom.Dl: true, atom.Dt: true, atom.Fieldset: true, atom.Figcaption: true, atom.Figure: true,
	atom.Footer: true, atom.Form: true, atom.Header: true, atom.Hr: true, atom.Li: true, atom.Main: true, atom.Nav: true, atom.Ol: true, atom.P: true,
	atom.Pre: true, atom.Section: true, atom.Summary: true, atom.Table: true, atom.Tr: true, atom.Ul: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true}

// fromHTML turns a page into text: "# " in front of a heading, "- " in front of an entry of a list, [text](address) for
// a link, and [Button: text] for a button.
func fromHTML(r io.Reader, base *url.URL) (title, text string, err error) {
	root, err := html.Parse(r)
	if err != nil {
		return "", "", err
	}
	w := writer{base: base}
	w.head(root)
	w.node(root)
	return tidy(w.title), w.lines(), nil
}

type writer struct {
	base   *url.URL
	title  string
	text   bytes.Buffer
	inLink bool
	inPre  bool
}

// head looks for the title, and for the address that the links start from.
func (w *writer) head(n *html.Node) {
	for d := range n.Descendants() {
		if d.DataAtom == atom.Title && w.title == "" && d.FirstChild != nil && d.Namespace == "" {
			w.title = d.FirstChild.Data
		}
		if d.DataAtom == atom.Base {
			if u, err := w.base.Parse(attribute(d, "href")); err == nil {
				w.base = u
			}
		}
	}
}

func attribute(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

// hidden says whether a page hides something from everybody who looks at it. Such a text is mostly of no use, and
// sometimes it is meant for a model alone.
func hidden(n *html.Node) bool {
	for _, a := range n.Attr {
		style := strings.ToLower(strings.Join(strings.Fields(a.Val), ""))
		if a.Key == "hidden" || a.Key == "aria-hidden" && style == "true" ||
			a.Key == "style" && (strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden")) {
			return true
		}
	}
	return false
}

func (w *writer) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		if w.inPre {
			w.text.WriteString(n.Data)
		} else {
			w.write(space(n.Data))
		}
		return
	case html.DocumentNode:
		w.children(n)
		return
	case html.ElementNode:
	default:
		return
	}
	if leftOut[n.DataAtom] || hidden(n) {
		return
	}
	if blocks[n.DataAtom] {
		w.line()
		defer w.line()
	}
	switch n.DataAtom {
	case atom.Br:
		w.text.WriteString("\n")
	case atom.P:
		w.text.WriteString("\n")
		w.children(n)
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		w.text.WriteString("\n")
		if inside := w.inside(n); inside != "" {
			w.text.WriteString(strings.Repeat("#", int(n.Data[1]-'0')) + " " + inside)
		}
	case atom.Li:
		before := w.text.Len()
		w.text.WriteString("- ")
		w.children(n)
		if len(bytes.TrimSpace(w.text.Bytes()[before+1:])) == 0 {
			w.text.Truncate(before)
		}
	case atom.Td, atom.Th:
		w.children(n)
		w.write(" | ")
	case atom.Pre:
		was := w.inPre
		w.inPre = true
		w.children(n)
		w.inPre = was
	case atom.A:
		w.link(n)
	case atom.Button:
		w.button(w.inside(n), attribute(n, "aria-label"))
	case atom.Input:
		switch strings.ToLower(attribute(n, "type")) {
		case "submit", "button", "reset":
			w.button(attribute(n, "value"), attribute(n, "aria-label"))
		}
	case atom.Img:
		if w.inLink { // otherwise nobody knows where it leads
			w.write(space(attribute(n, "alt")))
		}
	default:
		w.children(n)
	}
}

// write adds a text, with one space at most in front of it, and none where a line begins.
func (w *writer) write(text string) {
	if so := w.text.Bytes(); len(so) == 0 || so[len(so)-1] == ' ' || so[len(so)-1] == '\n' {
		text = strings.TrimPrefix(text, " ")
	}
	w.text.WriteString(text)
}

// line begins a new one, unless there is nothing in the last one yet.
func (w *writer) line() {
	if so := w.text.Bytes(); len(so) > 0 && so[len(so)-1] != '\n' {
		w.text.WriteString("\n")
	}
}

// lines is all that was written. The dash of an entry goes to what the entry begins with, also if that is a paragraph.
func (w *writer) lines() string {
	var all []string
	dash := false
	for line := range strings.Lines(lines(w.text.String())) {
		switch line = strings.TrimRight(line, " |\n"); {
		case line == "-":
			dash = true
			continue
		case line == "" && dash:
			continue
		case dash && !strings.HasPrefix(line, "- "):
			line = "- " + line
		}
		all, dash = append(all, line), false
	}
	return strings.Join(all, "\n")
}

func (w *writer) children(n *html.Node) {
	for c := range n.ChildNodes() {
		w.node(c)
	}
}

// inside returns what stands in n, on one line.
func (w *writer) inside(n *html.Node) string {
	in := writer{base: w.base, inLink: w.inLink}
	in.children(n)
	return tidy(in.text.String())
}

func (w *writer) button(names ...string) {
	for _, name := range names {
		if name = tidy(name); name != "" {
			w.write(" [Button: " + name + "] ")
			return
		}
	}
}

func (w *writer) link(n *html.Node) {
	to := leadsTo(w.base, attribute(n, "href"))
	if to == "" || w.inLink {
		w.children(n)
		return
	}
	in := writer{base: w.base, inLink: true}
	in.children(n)
	inside := in.lines()
	name := tidy(inside)
	if name == "" {
		name = tidy(attribute(n, "aria-label"))
	}
	switch {
	case name == "":
	case strings.HasPrefix(inside, "#") || strings.Contains(inside, "\n"): // a whole card, in which a heading stays one
		w.line()
		w.text.WriteString(inside + "\n(" + to + ")\n")
	default:
		w.text.WriteString("[" + name + "](" + to + ")")
	}
}

// leadsTo is the whole address of a link, or empty if it isn't worth showing.
func leadsTo(base *url.URL, link string) string {
	link = strings.TrimSpace(link)
	if link == "" || link[0] == '#' || base == nil {
		return ""
	}
	u, err := base.Parse(link)
	if err != nil || fine(u) != nil {
		return ""
	}
	if text := u.String(); len(text) <= maxLink {
		return text
	}
	return ""
}

// space makes one space of several, also at the ends, because there they part two words.
func space(text string) string {
	words := strings.Join(strings.Fields(text), " ")
	if words == "" {
		if text == "" {
			return ""
		}
		return " "
	}
	if first := []rune(text)[0]; unicode.IsSpace(first) {
		words = " " + words
	}
	if strings.TrimRightFunc(text, unicode.IsSpace) != text {
		words += " "
	}
	return words
}

// tidy puts a text on one line.
func tidy(text string) string { return strings.Join(strings.Fields(visible(text)), " ") }

// lines tidies a longer text. An empty line stays where there were some, but only one. What a line begins with stays, as in a piece of code.
func lines(text string) string {
	var all []string
	for line := range strings.SplitSeq(strings.ReplaceAll(visible(text), "\r\n", "\n"), "\n") {
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if line = strings.Join(strings.Fields(line), " "); line == "" && (len(all) == 0 || all[len(all)-1] == "") {
			continue
		}
		if line != "" {
			line = indent + line
		}
		all = append(all, line)
	}
	return strings.TrimRight(strings.Join(all, "\n"), "\n")
}

// visible takes out the signs that nobody sees. A page could tell a model something with them. Two of them stay,
// because some languages need them inside of words.
func visible(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == '\u200c' || r == '\u200d':
			return r
		case unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Co) || r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, text)
}

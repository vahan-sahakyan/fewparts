package pages

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	look     = 100 * time.Millisecond // between two looks at whether a page has settled
	calm     = 500 * time.Millisecond // without a change, and with enough text, a page has settled
	longCalm = 3 * time.Second        // the same if there is hardly any text yet, or something is still loading
	maxFrame = 5                      // frames in a page that are read too
)

// one is held while a Chromium runs. A small computer has no memory for two.
var one = make(chan struct{}, 1)

// open reads a page in Chromium, which runs only for that.
func (r *Reader) open(ctx context.Context, address *url.URL) (_ Page, err error) {
	program, err := r.program()
	if err != nil {
		return Page{}, err
	}
	select {
	case one <- struct{}{}:
		defer func() { <-one }()
	case <-ctx.Done():
		return Page{}, ctx.Err()
	}
	_, settle, most := r.times()
	limited, stop := context.WithTimeout(ctx, most)
	defer stop()
	g := &guard{allow: r.Allow, most: maxLoad}
	proxy, err := g.proxy(limited)
	if err != nil {
		return Page{}, err
	}
	v := &view{requests: map[string]bool{}}
	c, err := start(program, proxy, v.event)
	if err != nil {
		return Page{}, err
	}
	defer func() {
		if left := c.close(); left != nil && err == nil {
			err = fmt.Errorf("its folder is still there: %w", left)
		}
	}()
	v.chromium = c
	p, err := v.read(limited, address.String(), settle)
	switch {
	case ctx.Err() != nil:
		return Page{}, ctx.Err()
	case err != nil && g.refused.Load() && errors.Is(err, errNoPage):
		return Page{}, ErrHome
	case err != nil && limited.Err() != nil:
		return Page{}, errors.New("it took too long")
	case err != nil:
		return Page{}, err
	}
	if g.came.Load() > g.most {
		p.Notes = append(p.Notes, "It loads very much, so I stopped that, and something may be missing.")
	}
	return p, nil
}

// view is one page in Chromium.
type view struct {
	chromium *chromium
	session  string

	mu       sync.Mutex
	requests map[string]bool // that have no end yet
	changed  time.Time       // when one of them began or ended
	status   int             // what the site answered for the page itself
	main     string          // the frame that is the page
}

// event is what Chromium tells while the page loads.
func (v *view) event(m message) {
	var e struct {
		RequestID, FrameID, Type string
		Response                 struct{ Status int }
	}
	json.Unmarshal(m.Params, &e)
	v.mu.Lock()
	defer v.mu.Unlock()
	switch m.Method {
	case "Network.requestWillBeSent":
		v.requests[e.RequestID] = true
	case "Network.loadingFinished", "Network.loadingFailed":
		delete(v.requests, e.RequestID)
	case "Network.responseReceived":
		if e.Type == "Document" && e.FrameID == v.main {
			v.status = e.Response.Status
		}
	case "Page.javascriptDialogOpening": // the page stands still until somebody answers
		v.chromium.send(m.Session, "Page.handleJavaScriptDialog", map[string]any{"accept": false})
		return
	default:
		return
	}
	v.changed = time.Now()
}

func (v *view) call(ctx context.Context, method string, params, result any) error {
	if params == nil {
		params = struct{}{}
	}
	return v.chromium.call(ctx, v.session, method, params, result)
}

// noCalls takes away what could go past the proxy, in case a Chromium doesn't know one of its flags any more. Nobody
// needs it for reading.
const noCalls = `for (const name of ["RTCPeerConnection", "webkitRTCPeerConnection", "WebTransport"]) delete window[name]`

var errNoPage = errors.New("the page didn't open")

func (v *view) read(ctx context.Context, address string, settle time.Duration) (Page, error) {
	var target struct{ TargetID string }
	if err := v.call(ctx, "Target.createTarget", map[string]any{"url": "about:blank"}, &target); err != nil {
		return Page{}, err
	}
	var session struct{ SessionID string }
	if err := v.call(ctx, "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &session); err != nil {
		return Page{}, err
	}
	v.mu.Lock()
	v.session, v.main = session.SessionID, target.TargetID // the first frame has the name of its target
	v.mu.Unlock()
	if err := v.call(ctx, "Browser.setDownloadBehavior", map[string]any{"behavior": "deny"}, nil); err != nil {
		return Page{}, err
	}
	for _, method := range []string{"Page.enable", "Network.enable", "Accessibility.enable"} {
		if err := v.call(ctx, method, nil, nil); err != nil {
			return Page{}, err
		}
	}
	if err := v.call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": noCalls}, nil); err != nil {
		return Page{}, err
	}
	settling, stop := context.WithTimeout(ctx, settle)
	defer stop()
	var opened struct{ ErrorText string }
	err := v.call(settling, "Page.navigate", map[string]any{"url": address}, &opened)
	if err != nil && (ctx.Err() != nil || settling.Err() == nil) {
		return Page{}, err
	}
	if err != nil {
		return Page{}, fmt.Errorf("%w: the site didn't answer in time", errNoPage)
	}
	if opened.ErrorText != "" {
		return Page{}, fmt.Errorf("%w: %s", errNoPage, tidy(opened.ErrorText))
	}
	settled := v.settle(settling)
	p, err := v.page(ctx)
	if err == nil && !settled {
		p.Notes = append(p.Notes, "It was still loading or changing when I read it, so something may be missing.")
	}
	return p, err
}

// settle waits until nothing in the page changes any more, and says whether that happened in time. A page that
// always loads something has settled when its text stays as it is. Only the length of the text counts, so a clock in it
// is no change.
func (v *view) settle(ctx context.Context) bool {
	type state struct {
		Address, Ready string
		Size           int
	}
	var was state
	since := time.Now()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(look):
		}
		var got struct{ Result struct{ Value state } }
		err := v.call(ctx, "Runtime.evaluate", map[string]any{"returnByValue": true,
			"expression": `({address: location.href, ready: document.readyState, size: document.body ? document.body.innerText.trim().length : 0})`}, &got)
		if ctx.Err() != nil {
			return false
		}
		now := got.Result.Value
		if err != nil || now != was { // an error is mostly a page that makes room for the next one
			was, since = now, time.Now()
			continue
		}
		v.mu.Lock()
		loading, changed := len(v.requests) > 0, v.changed
		v.mu.Unlock()
		if !loading && now.Ready == "complete" && now.Size >= little {
			if time.Since(since) >= calm && time.Since(changed) >= calm {
				return true
			}
		} else if time.Since(since) >= longCalm && (now.Size >= little || !loading && now.Ready == "complete" && time.Since(changed) >= longCalm) {
			return true
		}
	}
}

type frames struct {
	Frame       struct{ ID, URL, UnreachableURL string }
	ChildFrames []frames
}

// page reads what is there now.
func (v *view) page(ctx context.Context) (Page, error) {
	var tree struct{ FrameTree frames }
	if err := v.call(ctx, "Page.getFrameTree", nil, &tree); err != nil {
		return Page{}, err
	}
	top := tree.FrameTree
	if top.Frame.UnreachableURL != "" { // what one would see is from Chromium
		return Page{}, fmt.Errorf("%w: %s can't be reached", errNoPage, cutTo(tidy(top.Frame.UnreachableURL), maxLink))
	}
	p := Page{Address: top.Frame.URL}
	var err error
	if p.Title, p.Text, err = v.frame(ctx, top.Frame.ID); err != nil {
		return Page{}, err
	}
	var inside []string
	for _, f := range top.ChildFrames[:min(len(top.ChildFrames), maxFrame)] {
		if f.Frame.UnreachableURL != "" {
			continue
		}
		if _, text, err := v.frame(ctx, f.Frame.ID); err == nil && text != "" {
			inside = append(inside, "- iframe:\n  "+strings.ReplaceAll(text, "\n", "\n  "))
		}
	}
	p.Text = strings.TrimSpace(p.Text + "\n" + strings.Join(inside, "\n"))
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.status >= 400 {
		p.Notes = append(p.Notes, refusal(v.status))
	}
	return p, ctx.Err()
}

func (v *view) frame(ctx context.Context, id string) (title, text string, err error) {
	var got struct{ Nodes []node }
	if err := v.call(ctx, "Accessibility.getFullAXTree", map[string]any{"frameId": id}, &got); err != nil {
		return "", "", err
	}
	title, text = outline(got.Nodes)
	return title, text, nil
}

// node is one of the accessibility tree, which is what Chromium tells a program that reads a page to a blind person.
type node struct {
	NodeID, ParentID  string
	Ignored           bool
	Role, Name, Value value
	Properties        []struct {
		Name  string
		Value value
	}
	ChildIDs []string
}

type value struct{ Value any }

func (v value) String() string {
	if v.Value == nil {
		return ""
	}
	return tidy(fmt.Sprint(v.Value))
}

func (n *node) property(name string) string {
	for _, p := range n.Properties {
		if p.Name == name {
			return p.Value.String()
		}
	}
	return ""
}

// through are roles that say nothing by themselves. What is in them counts.
var through = []string{"", "none", "generic", "presentation", "RootWebArea", "GenericContainer", "LayoutTable", "LayoutTableRow", "LayoutTableCell",
	"rowgroup", "Section", "Abbr", "strong", "emphasis", "LabelText", "Legend", "mark", "superscript", "subscript", "Ruby", "group"}

// told are roles whose name says all that is in them, unless there is something in them that one can use.
var told = []string{"heading", "link", "button", "cell", "gridcell", "columnheader", "rowheader", "tab", "menuitem", "option", "row", "checkbox", "radio", "switch"}

// outline writes a tree as Playwright does in its snapshots: a line for each thing, with its role, its name and what
// else there is to know, and two spaces more for what is in it.
func outline(nodes []node) (title, text string) {
	if len(nodes) == 0 {
		return "", ""
	}
	t := tree{all: map[string]*node{}}
	for i := range nodes {
		t.all[nodes[i].NodeID] = &nodes[i]
	}
	root := &nodes[0] // the first one is the page itself
	return root.Name.String(), strings.Join(t.under(root, ""), "\n")
}

type tree struct{ all map[string]*node }

// under returns the lines for all that is in a node. Texts that follow each other are one.
func (t tree) under(n *node, indent string) (all []string) {
	var words []string
	flush := func() {
		if text := tidy(strings.Join(words, "")); text != "" {
			all = append(all, indent+"- text: "+text)
		}
		words = nil
	}
	var walk func(n *node)
	walk = func(n *node) {
		for _, id := range n.ChildIDs {
			c := t.all[id]
			if c == nil {
				continue
			}
			role := c.Role.String()
			switch {
			case role == "InlineTextBox" || role == "ListMarker" || role == "MenuListPopup": // the last one is all that one could choose
			case role == "LineBreak":
				words = append(words, " ")
			case role == "StaticText" && !c.Ignored:
				if text, ok := c.Name.Value.(string); ok {
					words = append(words, text)
				}
			case c.Ignored || slices.Contains(through, role):
				walk(c)
			default:
				lines := t.lines(c, role, indent)
				if len(lines) > 0 {
					flush()
				}
				all = append(all, lines...)
			}
		}
	}
	walk(n)
	flush()
	return all
}

// lines returns the line for a node, and those for what is in it.
func (t tree) lines(n *node, role, indent string) []string {
	if role == "DisclosureTriangle" {
		role = "button"
	}
	name, line := n.Name.String(), indent+"- "+role
	if plain := role == "cell" || role == "columnheader"; name != "" && plain {
		line += ": " + name
	} else if name != "" {
		line += fmt.Sprintf(" %q", name)
	}
	if level := n.property("level"); level != "" && role == "heading" {
		line += " [level=" + level + "]"
	}
	for _, state := range []string{"checked", "selected", "expanded", "disabled"} {
		if n.property(state) == "true" {
			line += " [" + state + "]"
		}
	}
	if role == "link" {
		if to, err := url.Parse(n.property("url")); err == nil && leadsTo(to, to.String()) != "" {
			line += " (" + to.String() + ")"
		}
	}
	value := n.Value.String()
	if value != "" && value != name {
		line += ": " + value
	}
	deeper := indent + "  "
	in := t.under(n, deeper)
	if name != "" && slices.Contains(told, role) { // its texts and pictures are its name
		in = slices.DeleteFunc(in, func(l string) bool {
			l = strings.TrimSpace(l)
			return strings.HasPrefix(l, "- text: ") || l == fmt.Sprintf("- image %q", name)
		})
	}
	if said, ok := after(in, deeper+"- text: "); ok && len(said) == 1 {
		if said[0] != name && said[0] != value {
			line += ": " + said[0]
		}
		in = nil
	}
	if role == "row" { // one line for all of it, if there is nothing but text in the cells
		for _, cell := range []string{"- cell: ", "- columnheader: "} {
			if cells, ok := after(in, deeper+cell); ok {
				return []string{line + ": " + strings.Join(cells, " | ")}
			}
		}
	}
	if len(in) == 0 && line == indent+"- "+role {
		return nil // there is nothing in it
	}
	return append([]string{line}, in...)
}

// after returns what follows start in every line, if they all begin with it.
func after(lines []string, start string) (rest []string, ok bool) {
	for _, l := range lines {
		r, ok := strings.CutPrefix(l, start)
		if !ok {
			return nil, false
		}
		rest = append(rest, r)
	}
	return rest, len(lines) > 0
}

// cutTo keeps at most this many bytes, and never half a character.
func cutTo(text string, most int) string {
	if len(text) <= most {
		return text
	}
	return strings.ToValidUTF8(text[:most], "")
}

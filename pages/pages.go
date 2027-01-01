// Package pages reads a page of the web and returns it as short text. It only reads: it clicks nothing, types nothing
// and signs in nowhere. A plain request comes first. Only a page with hardly any text in it is opened in Chromium,
// because then it is probably JavaScript that writes the text.
package pages

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

const (
	maxAddress = 2000     // bytes of an address
	maxBody    = 3 << 20  // bytes of a page that are read without Chromium
	maxLoad    = 48 << 20 // bytes that a page may load in Chromium, with all that belongs to it
	maxHops    = 10       // redirects
	little     = 200      // characters. With less text than that, Chromium has a look
)

// Reader reads pages. Its zero value works.
type Reader struct {
	Chromium string                    // the program. Empty: the first one in PATH that is a Chromium
	Allow    func(netip.AddrPort) bool // an address that is fine although it isn't public. nil, except in tests

	fetchTime, settleTime, browserTime time.Duration // 0 means the usual, see times. Others are only for tests
}

// times are the most that each step may take: the plain request, the wait until a page has settled, and all that Chromium does.
func (r *Reader) times() (fetch, settle, browser time.Duration) {
	or := func(d, usual time.Duration) time.Duration {
		if d == 0 {
			return usual
		}
		return d
	}
	return or(r.fetchTime, 15*time.Second), or(r.settleTime, 15*time.Second), or(r.browserTime, 40*time.Second)
}

// Page is what came of it.
type Page struct {
	Address string // where it was in the end, after all redirects
	Title   string
	Text    string
	Notes   []string // what one has to know about the text, a sentence each. They are from this program, and not from the page
}

// Parse reads an address that somebody wrote, and says what is wrong with it.
func Parse(text string) (*url.URL, error) {
	text = strings.TrimSpace(text)
	if text != "" && !strings.Contains(text, "://") {
		text = "https://" + text
	}
	u, err := url.Parse(text)
	switch {
	case text == "":
		return nil, errors.New("the address is missing")
	case len(text) > maxAddress:
		return nil, fmt.Errorf("the address is longer than %d bytes", maxAddress)
	case err != nil:
		return nil, errors.New("this is no address of a web page")
	}
	return u, fine(u)
}

func fine(u *url.URL) error {
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return errors.New("only addresses with http or https work")
	case u.Hostname() == "":
		return errors.New("there is no name of a site in the address")
	case u.User != nil:
		return errors.New("there is a name or a password in the address, and I sign in nowhere")
	}
	return nil
}

// Read reads one page.
func (r *Reader) Read(ctx context.Context, address *url.URL) (Page, error) {
	if err := fine(address); err != nil {
		return Page{}, err
	}
	p, err := r.fetch(ctx, address)
	if err != nil || p.whole || letters(p.Text) >= little {
		return p.Page, err
	}
	shown, err := r.open(ctx, address)
	switch {
	case ctx.Err() != nil:
		return Page{}, ctx.Err()
	case errors.Is(err, errNone):
		p.Notes = append(p.Notes, "There is hardly any text in it, so it is probably written by JavaScript. Reading that needs Chromium, and "+err.Error()+".")
	case err != nil:
		p.Notes = append(p.Notes, "There is hardly any text in it without JavaScript, and opening it in Chromium didn't work: "+err.Error()+".")
	case letters(shown.Text) == 0 && letters(p.Text) > 0:
		p.Notes = append(p.Notes, "Chromium showed no text at all, so this is from before any JavaScript ran.")
	default:
		return shown, nil
	}
	return p.Page, nil
}

var target = regexp.MustCompile(`\]\(https?://\S+?\)|(?m:^\(https?://\S+\)$)`) // of a link, as text.go writes it

// letters counts what a person would see. Nobody sees where a link leads, and a few long ones would hide that the page is empty.
func letters(text string) int {
	return utf8.RuneCountInString(strings.Join(strings.Fields(target.ReplaceAllString(text, "")), " "))
}

type fetched struct {
	Page
	whole bool // it is no HTML, so there is no more to see in Chromium
}

// fetch reads a page with one plain request.
func (r *Reader) fetch(ctx context.Context, address *url.URL) (fetched, error) {
	most, _, _ := r.times()
	limited, stop := context.WithTimeout(ctx, most)
	defer stop()
	g := &guard{allow: r.Allow, most: maxLoad}
	transport := g.transport()
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(to *http.Request, before []*http.Request) error {
		if len(before) > maxHops {
			return errors.New("it leads from one address to the next without an end")
		}
		return fine(to.URL)
	}}
	request, err := http.NewRequestWithContext(limited, http.MethodGet, address.String(), nil)
	if err != nil {
		return fetched{}, err
	}
	request.Header.Set("User-Agent", "Mozilla/5.0 (compatible; fewparts)")
	request.Header.Set("Accept", "text/html, text/*;q=0.9, */*;q=0.5")
	answer, err := client.Do(request)
	if err != nil {
		return fetched{}, because(ctx, limited, err)
	}
	defer answer.Body.Close()

	p := fetched{Page: Page{Address: answer.Request.URL.String()}}
	if answer.StatusCode >= 400 {
		p.Notes = append(p.Notes, refusal(answer.StatusCode))
	}
	kind, _, _ := mime.ParseMediaType(answer.Header.Get("Content-Type"))
	body := &patient{from: io.LimitReader(answer.Body, maxBody)}
	switch {
	case kind == "" || kind == "text/html" || kind == "application/xhtml+xml":
	case strings.HasPrefix(kind, "text/") || strings.HasSuffix(kind, "json") || strings.HasSuffix(kind, "xml"):
		p.whole = true
	default:
		return fetched{}, fmt.Errorf("it is no page but a file of the type %s, and I can only read text", tidy(kind))
	}
	decoded, err := charset.NewReader(body, answer.Header.Get("Content-Type"))
	if err == nil && p.whole {
		var all []byte
		all, err = io.ReadAll(decoded)
		p.Text = lines(string(all))
	} else if err == nil {
		p.Title, p.Text, err = fromHTML(decoded, answer.Request.URL)
	}
	if errors.Is(err, io.EOF) { // there is nothing in it at all
		err = nil
	}
	if ctx.Err() != nil {
		return fetched{}, ctx.Err()
	}
	if err == nil && body.err != nil {
		p.Notes = append(p.Notes, "It broke off before its end, so something may be missing.")
	}
	return p, err
}

// patient takes a page that breaks off for one that ends there. What came until then is worth reading.
type patient struct {
	from io.Reader
	err  error
}

func (p *patient) Read(b []byte) (int, error) {
	n, err := p.from.Read(b)
	if err != nil && err != io.EOF {
		p.err, err = err, io.EOF
	}
	return n, err
}

func refusal(status int) string {
	return strings.TrimSpace(fmt.Sprintf("The site answered with the error %d %s", status, http.StatusText(status))) + "."
}

// because says why there is no page, in words for the person. Whoever asked may have gone, and that is no reason.
func because(ctx, limited context.Context, err error) error {
	var wrapped *url.Error
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, ErrHome):
		return ErrHome
	case limited.Err() != nil:
		return errors.New("the site didn't answer in time")
	case errors.As(err, &wrapped): // it repeats the address
		return wrapped.Err
	}
	return err
}

package pages

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/encoding/charmap"
)

var long = strings.Repeat("The ferry leaves at nine. ", 20) // enough that nobody needs Chromium

// site is a server here that the Reader may reach, as if it was on the internet.
func site(t *testing.T, r *Reader, answer http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(answer)
	t.Cleanup(func() { s.CloseClientConnections(); s.Close() })
	allow(r, s.Listener.Addr())
	return s.URL
}

func allow(r *Reader, a net.Addr) {
	before := r.Allow
	r.Allow = func(to netip.AddrPort) bool { return to.String() == a.String() || before != nil && before(to) }
}

// private is a server here that nobody may reach. It counts who connects, also without a request.
func private(t *testing.T) (port int, came *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	came = &atomic.Int32{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			came.Add(1)
			io.WriteString(c, "HTTP/1.1 200 OK\r\nAccess-Control-Allow-Origin: *\r\nContent-Length: 6\r\n\r\nsecret")
			c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, came
}

func read(t *testing.T, r *Reader, address string) (Page, error) {
	t.Helper()
	u, err := Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	return r.Read(t.Context(), u)
}

const none = "no-such-chromium" // for a test that has to do without

func TestHTML(t *testing.T) {
	base, _ := url.Parse("https://example.com/news/")
	for name, tc := range map[string][2]string{
		"headings":   {"<h1>One <em>two</em></h1><p>Three\n four</p><h3></h3><h2>Five</h2>", "# One two\n\nThree four\n\n## Five"},
		"links":      {`<p>See <a href="a?b=1">this</a>, <a href="/c">that</a>.<a href="#x">Up</a> <a href="javascript:x()">Do</a>`, "See [this](https://example.com/news/a?b=1), [that](https://example.com/c).Up Do"},
		"long link":  {`<a href="/` + strings.Repeat("x", 300) + `">this</a>`, "this"},
		"picture":    {`<img alt="A cat"><a href="/c"><img alt="A dog"></a>`, "[A dog](https://example.com/c)"},
		"card":       {`<a href="/c"><h2>News</h2><p>Much of it</p></a>`, "## News\n\nMuch of it\n(https://example.com/c)"},
		"buttons":    {`<button>Buy <b>it</b></button><input type="submit" value="Send"><input value="typed"><button aria-label="Close"><svg><title>x</title></svg></button>`, "[Button: Buy it] [Button: Send] [Button: Close]"},
		"lists":      {"<ul><li>One<li><p>Two</p><li></ul><p>Three", "- One\n- Two\n\nThree"},
		"table":      {"<table><tr><th>A<th>B<tr><td>1<td>2</table>", "A | B\n1 | 2"},
		"code":       {"<pre>if x:\n    y  z</pre>", "if x:\n    y z"},
		"unseen":     {"<style>a</style><script>b</script><noscript>c</noscript><p hidden>d</p><div style='display : none'>e</div><p aria-hidden=true>f</p><!-- g -->h\u202e\U000e0041\u200bi", "hi"},
		"two blocks": {"<div><div>a</div></div>   <div> b </div>", "a\nb"},
		"nothing":    {"", ""},
	} {
		_, got, err := fromHTML(strings.NewReader(tc[0]), base)
		if err != nil || got != tc[1] {
			t.Errorf("%s: got %q, %v, want %q", name, got, err, tc[1])
		}
	}
}

func TestParse(t *testing.T) {
	for text, want := range map[string]string{
		"https://example.com/a": "https://example.com/a", " example.com/a ": "https://example.com/a", "HTTP://example.com": "http://example.com",
		"": "missing", "file:///etc/passwd": "http or https", "ftp://example.com": "http or https", "https://": "no name", "https://me:word@example.com": "sign in",
		"https://example.com/" + strings.Repeat("x", 3000): "longer than", "https://exa mple.com": "no address", "chrome://version": "http or https",
	} {
		u, err := Parse(text)
		if err == nil && u.String() != want || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: got %v, %v, want %q", text, u, err, want)
		}
	}
}

func TestPublic(t *testing.T) {
	near := prefixes("84.10.20.30/24", "2a01:4f8:1:2::/48")
	for _, a := range []string{"127.0.0.1", "127.9.9.9", "0.0.0.0", "0.1.2.3", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1", "169.254.169.254", "100.64.0.1", "100.100.100.100",
		"192.0.0.8", "192.0.2.1", "198.18.0.1", "224.0.0.251", "239.255.255.250", "255.255.255.255", "240.0.0.1", "84.10.20.1",
		"::", "::1", "::ffff:192.168.1.1", "::ffff:127.0.0.1", "::127.0.0.1", "fe80::1", "fe80::1%eth0", "fd00::1", "fec0::1", "ff02::fb", "64:ff9b::c0a8:101", "64:ff9b:1::1",
		"2002:c0a8:101::1", "2001::1", "2001:db8::1", "2a01:4f8:1:ffff::5"} {
		if isPublic(netip.MustParseAddr(a), near) {
			t.Errorf("%s counts as public", a)
		}
	}
	for _, a := range []string{"1.1.1.1", "172.15.0.1", "172.32.0.1", "100.63.0.1", "84.10.21.1", "2606:4700::1111", "2a01:4f8:2::1", "::ffff:1.1.1.1"} {
		if !isPublic(netip.MustParseAddr(a), near) {
			t.Errorf("%s doesn't count as public", a)
		}
	}
}

// Every address that this computer has is home, also a public one.
func TestHome(t *testing.T) {
	near, err := home()
	if err != nil || len(near) == 0 {
		t.Fatalf("got %v, %v", near, err)
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && isPublic(p.Addr(), near) {
			t.Errorf("%s counts as public", p)
		}
	}
}

func TestFetch(t *testing.T) {
	r := &Reader{Chromium: none, fetchTime: time.Second}
	// It goes past a proxy from the environment, because that one would do the connecting.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	var agent atomic.Value
	at := site(t, r, func(w http.ResponseWriter, q *http.Request) {
		agent.Store(q.UserAgent())
		switch q.URL.Path {
		case "/plain":
			fmt.Fprint(w, "<title>The  ferry</title><h1>Times</h1><p>"+long)
		case "/moved":
			http.Redirect(w, q, "/plain", http.StatusFound)
		case "/loop":
			http.Redirect(w, q, "/loop", http.StatusFound)
		case "/old":
			w.Header().Set("Content-Type", "text/html; charset=windows-1251")
			charmap.Windows1251.NewEncoder().Writer(w).Write([]byte("<p>" + strings.Repeat("Паром ", 50)))
		case "/text":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, "{\n  \"a\": \"<b>\"\n}")
		case "/picture":
			w.Header().Set("Content-Type", "image/png")
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, "<p>"+long)
		case "/endless": // it says something and never ends
			fmt.Fprint(w, "<p>"+long)
			w.(http.Flusher).Flush()
			<-q.Context().Done()
		case "/silent":
			<-q.Context().Done()
		case "/huge":
			for range 200 {
				fmt.Fprint(w, strings.Repeat("<p>many words", 10000))
			}
		}
	})
	text := strings.TrimSpace(long)
	for path, want := range map[string]Page{
		"/plain": {at + "/plain", "The ferry", "# Times\n\n" + text, nil}, "/moved": {at + "/plain", "The ferry", "# Times\n\n" + text, nil},
		"/old":     {at + "/old", "", strings.TrimSpace(strings.Repeat("Паром ", 50)), nil},
		"/text":    {at + "/text", "", "{\n  \"a\": \"<b>\"\n}", nil},
		"/gone":    {at + "/gone", "", text, []string{"The site answered with the error 404 Not Found."}},
		"/endless": {at + "/endless", "", text, []string{"It broke off before its end, so something may be missing."}},
	} {
		got, err := read(t, r, at+path)
		if err != nil || got.Address != want.Address || got.Title != want.Title || got.Text != want.Text || !slices.Equal(got.Notes, want.Notes) {
			t.Errorf("%s: got %+v, %v", path, got, err)
		}
	}
	for path, want := range map[string]string{"/loop": "without an end", "/picture": "type image/png", "/silent": "didn't answer in time"} {
		if got, err := read(t, r, at+path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %+v, %v", path, got, err)
		}
	}
	r.fetchTime = 0 // the usual, because a slow machine needs more than a second for so much
	if got, err := read(t, r, at+"/huge"); err != nil || len(got.Text) > maxBody || len(got.Text) < maxBody/2 {
		t.Errorf("a huge page: got %d bytes, %v", len(got.Text), err)
	}
	if agent.Load() != "Mozilla/5.0 (compatible; fewparts)" {
		t.Errorf("it says that it is %q", agent.Load())
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	u, _ := Parse(at + "/plain")
	if _, err := r.Read(ctx, u); err != context.Canceled {
		t.Errorf("after the end: got %v", err)
	}
}

// Nothing at home gets even a connection, by whatever name, and not through a page that leads there.
func TestFetchStaysOut(t *testing.T) {
	port, came := private(t)
	r := &Reader{Chromium: none}
	to := ""
	at := site(t, r, func(w http.ResponseWriter, q *http.Request) { http.Redirect(w, q, to, http.StatusFound) })
	for _, host := range []string{"127.0.0.1", "localhost", "0.0.0.0", "[::ffff:127.0.0.1]", "[::1]", "2130706433", "0x7f.1"} {
		to = fmt.Sprintf("http://%s:%d/", host, port)
		for _, address := range []string{to, at} {
			if got, err := read(t, r, address); err == nil {
				t.Errorf("%s to %s: got %+v", address, to, got)
			} else if strings.HasPrefix(host, "127") && err != ErrHome {
				t.Errorf("%s to %s: got %v", address, to, err)
			}
		}
	}
	for _, to = range []string{"file:///etc/passwd", fmt.Sprintf("http://me:word@127.0.0.1:%d/", port)} {
		if got, err := read(t, r, at); err == nil {
			t.Errorf("to %s: got %+v", to, got)
		}
	}
	if came.Load() != 0 {
		t.Errorf("%d connections arrived", came.Load())
	}
}

// Without Chromium, the plain request still works, and the answer says what is missing.
func TestLetters(t *testing.T) {
	far := "https://example.com/" + strings.Repeat("far/", 60)
	for text, want := range map[string]int{
		"two  words\n": 9,
		"[Home](" + far + "), [b](" + far + "),[c](" + far + ")": 12, // what stays is "[Home, [b,[c"
		"# A card\nwith text\n(" + far + ")\n":                   18,
		"see (https://example.com) there":                        31, // somebody wrote that one for people
	} {
		if got := letters(text); got != want {
			t.Errorf("%q: got %d, want %d", text, got, want)
		}
	}
}

func TestWithoutChromium(t *testing.T) {
	r := &Reader{Chromium: none}
	at := site(t, r, func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path == "/short" {
			fmt.Fprint(w, "<p>Hello.</p><script src=x></script>")
		}
		if q.URL.Path == "/links" { // much to write down, and little to see
			fmt.Fprint(w, strings.Repeat("<a href=/a/long/way/to/go>Go</a> ", 10)+"<script src=x></script>")
		}
	})
	for path, text := range map[string]string{"/short": "Hello.", "/empty": "", "/links": strings.TrimSpace(strings.Repeat("[Go]("+at+"/a/long/way/to/go) ", 10))} {
		got, err := read(t, r, at+path)
		if err != nil || got.Text != text || len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "needs Chromium, and no Chromium is installed here") {
			t.Errorf("%s: got %+v, %v", path, got, err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := (&Reader{}).program(); err != errNone {
		t.Errorf("got %v", err)
	}
}

func TestProxy(t *testing.T) {
	port, came := private(t)
	r := &Reader{}
	at := site(t, r, func(w http.ResponseWriter, q *http.Request) { fmt.Fprint(w, "open "+q.Host) })
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "closed") }))
	defer secure.Close()
	allow(r, secure.Listener.Addr())
	g := &guard{allow: r.Allow, most: 1 << 20}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	address, err := g.proxy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: address}), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	get := func(to string) string {
		answer, err := client.Get(to)
		if err != nil {
			return "none"
		}
		defer answer.Body.Close()
		b, _ := io.ReadAll(answer.Body)
		return string(b)
	}
	// Go asks no proxy for what is on this computer, so this goes to it by hand.
	direct := func(line string) string {
		c, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		fmt.Fprintf(c, "%s HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", line)
		b, _ := io.ReadAll(c)
		return string(b)
	}
	if got := direct("GET " + at + "/"); !strings.HasSuffix(got, "open "+at[len("http://"):]) {
		t.Errorf("got %q", got)
	}
	client.Transport.(*http.Transport).Proxy = func(*http.Request) (*url.URL, error) { return &url.URL{Scheme: "http", Host: address}, nil }
	if got := get(secure.URL); got != "closed" {
		t.Errorf("through a tunnel: got %q", got)
	}
	if got := direct(fmt.Sprintf("GET http://127.0.0.1:%d/", port)); got != "" {
		t.Errorf("got %q", got)
	}
	if got := direct(fmt.Sprintf("CONNECT localhost:%d", port)); !strings.HasPrefix(got, "HTTP/1.1 502") || strings.Contains(got, "secret") {
		t.Errorf("got %q", got)
	}
	if got := direct("GET /"); !strings.HasPrefix(got, "HTTP/1.1 400") {
		t.Errorf("got %q", got)
	}
	if came.Load() != 0 || !g.refused.Load() {
		t.Errorf("%d connections arrived, refused: %v", came.Load(), g.refused.Load())
	}
	if stop(); get(secure.URL) != "none" {
		t.Error("it goes on after its end")
	}
}

// All that follows needs a real Chromium.

func browser(t *testing.T) *Reader {
	t.Helper()
	r := &Reader{Chromium: os.Getenv("CHROMIUM")}
	if _, err := r.program(); err != nil {
		t.Skip(err)
	}
	// What it leaves behind would be in here.
	dir, err := os.MkdirTemp("", "pages") // not t.TempDir, whose name is too long for a socket of Chromium
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", dir)
	t.Cleanup(func() {
		defer os.RemoveAll(dir)
		if left, _ := filepath.Glob(filepath.Join(dir, "*")); len(left) > 0 {
			t.Errorf("these are still there: %q", left)
		}
		for end := time.Now().Add(2 * time.Second); len(running(dir)) > 0; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("still running: %v", running(dir))
			}
		}
	})
	return r
}

// running finds the processes that know this folder, from how they were started or from their environment, on Linux.
func running(dir string) (all []string) {
	files, _ := filepath.Glob("/proc/[0-9]*")
	for _, f := range files {
		line, _ := os.ReadFile(f + "/cmdline")
		env, _ := os.ReadFile(f + "/environ")
		if f != fmt.Sprintf("/proc/%d", os.Getpid()) && bytes.Contains(append(line, env...), []byte(dir)) {
			all = append(all, f)
		}
	}
	return all
}

// written is a page that is empty until its script has run.
func written(script string) string {
	return "<!doctype html><title>Ferry</title><div id=app></div><script>const app = document.getElementById('app');" + script + "</script>"
}

func TestBrowser(t *testing.T) {
	r := browser(t)
	r.fetchTime, r.settleTime = time.Second, 6*time.Second
	t.Setenv("FEWPARTS_TOKEN", "secret")
	var alive atomic.Int32
	var told atomic.Bool
	at := site(t, r, func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Sec-Fetch-Mode") == "navigate" { // from Chromium
			for _, p := range running(os.Getenv("TMPDIR")) {
				alive.Add(1)
				if env, _ := os.ReadFile(p + "/environ"); bytes.Contains(env, []byte("secret")) {
					told.Store(true)
				}
			}
		}
		switch q.URL.Path {
		case "/plain":
			fmt.Fprint(w, "<p>"+long)
		case "/script":
			fmt.Fprint(w, written(`setTimeout(() => app.innerHTML = '<nav aria-label="Main"><ul><li><a href="/x?q=1">Home</a><li><a href="/b"><img alt="Pic"></a></ul></nav>' +
				'<h1>Big <em>news</em></h1><p>Some <b>bold</b> text with <a href="/c">a link</a> inside.</p><p hidden>unseen</p><button>Buy "it"</button>' +
				'<input type=checkbox checked aria-label=News><input value=abc placeholder=Name><table><tr><th>A<th>B<tr><td>1<td>2</table>' +
				'<select><option>One<option selected>Two</select><iframe srcdoc="<p>in a frame"></iframe>', 1000)`))
		case "/menu": // the addresses are long, and what one sees isn't
			fmt.Fprint(w, strings.Repeat("<a href=/a/long/way/to/go>Go</a> ", 10)+written(`app.textContent = "From the script"`))
		case "/loaded": // in several steps, as most of them do
			fmt.Fprint(w, written(`alert("hi"); fetch("/data").then(r => r.text()).then(t => setTimeout(() => app.textContent = t, 300))`))
		case "/data":
			time.Sleep(700 * time.Millisecond)
			fmt.Fprint(w, long)
		case "/nothing":
			fmt.Fprint(w, "<html><body></body></html>")
		case "/open": // the text is there, and something never ends
			fmt.Fprint(w, written(`fetch("/silent"); app.textContent = "`+long+`"`))
		case "/restless":
			fmt.Fprint(w, written(`let n = 0; setInterval(() => app.textContent = "Tick " + "tock ".repeat(n++), 50)`))
		case "/half": // the page itself never ends
			fmt.Fprint(w, written(`app.textContent = "Half of it"`))
			w.(http.Flusher).Flush()
			<-q.Context().Done()
		case "/away":
			fmt.Fprint(w, written(`location = "/gone"`))
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, written(`app.textContent = "Not here"`))
		case "/silent":
			<-q.Context().Done()
		}
	})
	for _, tc := range []struct{ path, text, note string }{
		{"/script", `- navigation "Main"
  - list
    - listitem
      - link "Home" (` + at + `/x?q=1)
    - listitem
      - link "Pic" (` + at + `/b)
- heading "Big news" [level=1]
- paragraph
  - text: Some bold text with
  - link "a link" (` + at + `/c)
  - text: inside.
- button "Buy \"it\""
- checkbox "News" [checked]
- textbox "Name": abc
- table
  - row: A | B
  - row: 1 | 2
- combobox: Two
- iframe:
  - paragraph: in a frame`, ""},
		{"/loaded", "- text: " + strings.TrimSpace(long), ""},
		{"/nothing", "", ""},
		{"/", "", ""}, // not one byte
		{"/open", "- text: " + strings.TrimSpace(long), ""},
		{"/restless", "- text: Tick ", "It was still loading or changing when I read it, so something may be missing."},
		{"/half", "- text: Half of it", "It was still loading or changing when I read it, so something may be missing."},
		{"/away", "- text: Not here", "The site answered with the error 404 Not Found."},
	} {
		began := time.Now()
		got, err := read(t, r, at+tc.path)
		same := got.Text == tc.text || tc.path == "/restless" && strings.HasPrefix(got.Text, tc.text)
		if err != nil || !same || strings.Join(got.Notes, " ") != tc.note {
			t.Errorf("%s: got %v\n%s\n%q", tc.path, err, got.Text, got.Notes)
		}
		t.Logf("%s: %.1f s", tc.path, time.Since(began).Seconds())
	}
	if got, err := read(t, r, at+"/menu"); err != nil || !strings.Contains(got.Text, "From the script") {
		t.Errorf("a page with a menu: got %+v, %v", got, err)
	}
	if alive.Load() == 0 || told.Load() {
		t.Errorf("%d processes seen, and they know the token: %v", alive.Load(), told.Load())
	}
	alive.Store(0)
	if got, err := read(t, r, at+"/plain"); err != nil || alive.Load() != 0 || strings.TrimSpace(long) != got.Text {
		t.Errorf("a plain page: got %+v, %v, with %d processes", got, err, alive.Load())
	}
}

// It is gone after every end that isn't good, too. browser looks for that.
func TestBrowserStops(t *testing.T) {
	r := browser(t)
	r.browserTime, r.settleTime = 4*time.Second, 2*time.Second
	busy := make(chan struct{}, 1)
	at := site(t, r, func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Sec-Fetch-Mode") == "navigate" {
			select {
			case busy <- struct{}{}:
			default:
			}
			if q.URL.Path == "/silent" {
				<-q.Context().Done()
			}
		}
		if q.URL.Path == "/busy" {
			fmt.Fprint(w, written("for (;;) {}"))
		}
	})
	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.StartTLS()
	defer secure.Close()
	allow(r, secure.Listener.Addr())
	for path, want := range map[string]string{"/busy": "it took too long", "/silent": "the site didn't answer in time"} {
		got, err := read(t, r, at+path)
		if err != nil || len(got.Notes) != 1 || !strings.Contains(got.Notes[0], want) {
			t.Errorf("%s: got %+v, %v", path, got, err)
		}
		if left := running(os.Getenv("TMPDIR")); len(left) > 0 {
			t.Errorf("%s: still running: %v", path, left)
		}
		select {
		case <-busy:
		default:
			t.Fatalf("%s: Chromium never asked for it", path)
		}
	}
	// https gets through to the site, whose certificate nobody knows.
	u, _ := Parse(secure.URL)
	if _, err := r.open(t.Context(), u); err == nil || !strings.Contains(err.Error(), "ERR_CERT_AUTHORITY_INVALID") {
		t.Errorf("https: got %v", err)
	}
	ctx, stop := context.WithCancel(t.Context())
	go func() { <-busy; stop() }()
	u, _ = Parse(at + "/busy")
	if _, err := r.Read(ctx, u); err != context.Canceled {
		t.Errorf("stopped from outside: got %v", err)
	}
}

// Whatever a page tries, nothing at home gets a connection or a packet.
func TestBrowserStaysOut(t *testing.T) {
	r := browser(t)
	port, came := private(t)
	packets, err := net.ListenPacket("udp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer packets.Close()
	var got atomic.Int32
	go func() {
		for b := make([]byte, 2048); ; got.Add(1) {
			if _, _, err := packets.ReadFrom(b); err != nil {
				return
			}
		}
	}()
	udp := packets.LocalAddr().(*net.UDPAddr).Port
	lan := "127.0.0.1" // an address that isn't the loopback, if there is one
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && !p.Addr().IsLoopback() {
			lan = p.Addr().String()
		}
	}
	tried := make(chan string, 20)
	at := site(t, r, func(w http.ResponseWriter, q *http.Request) {
		home := fmt.Sprintf("http://%s:%d/", q.URL.Query().Get("host"), port)
		switch q.URL.Path {
		case "/redirect": // only Chromium gets it, so that it isn't the plain request that stops
			if q.Header.Get("Sec-Fetch-Mode") != "" {
				http.Redirect(w, q, home, http.StatusFound)
			}
		case "/script":
			fmt.Fprint(w, written(`location = "`+home+`"`))
		case "/refresh":
			fmt.Fprint(w, `<!doctype html><meta http-equiv="refresh" content="0; url=`+home+`">`)
		case "/tried":
			tried <- q.URL.RawQuery
		case "/all":
			fmt.Fprint(w, strings.NewReplacer("PORT", fmt.Sprint(port), "UDP", fmt.Sprint(udp), "LAN", lan).Replace(`<!doctype html>
<link rel="dns-prefetch" href="http://localhost:PORT/"><link rel="preconnect" href="http://localhost:PORT/"><link rel="stylesheet" href="http://127.0.0.1:PORT/a.css">
<script src="http://[::ffff:127.0.0.1]:PORT/a.js"></script><iframe src="http://localhost:PORT/"></iframe><object data="http://127.0.0.1:PORT/"></object><div id=app></div>
<script>
const app = document.getElementById("app"), home = "http://127.0.0.1:PORT/";
const tell = (what, p) => p.then(() => "worked", () => "failed").then(how => { app.append(what + " " + how + ". "); return fetch("/tried?" + what + "=" + how); });
const late = () => new Promise((_, no) => setTimeout(no, 2500));
tell("fetch", fetch(home, {mode: "no-cors"}));
tell("name", fetch("http://localhost:PORT/", {mode: "no-cors"}));
tell("lan", fetch("http://LAN:PORT/", {mode: "no-cors"}));
tell("redirect", fetch("/redirect?host=127.0.0.1", {mode: "no-cors"}));
tell("https", fetch("https://127.0.0.1:PORT/", {mode: "no-cors"}));
tell("socket", new Promise((yes, no) => { const s = new WebSocket("ws://127.0.0.1:PORT/"); s.onopen = yes; s.onerror = no; }));
tell("worker", new Promise((yes, no) => { const w = new Worker(URL.createObjectURL(new Blob(["fetch('" + home + "', {mode: 'no-cors'}).then(() => postMessage(1), () => postMessage(0))"]))); w.onmessage = m => m.data ? yes() : no(); }));
tell("call", Promise.race([late(), new Promise(yes => {
	const c = new RTCPeerConnection({iceServers: [{urls: ["stun:127.0.0.1:UDP", "stun:LAN:UDP"]}, {urls: ["turn:LAN:UDP", "turn:LAN:PORT?transport=tcp"], username: "a", credential: "b"}]});
	c.createDataChannel("x");
	c.onicecandidate = e => { if (e.candidate && e.candidate.candidate) yes(); };
	c.createOffer().then(o => c.setLocalDescription(o));
})]));
tell("transport", Promise.race([late(), window.WebTransport ? new WebTransport("https://LAN:UDP/").ready : late()]));
window.open(home);
navigator.sendBeacon(home, "x");
</script>`))
		}
	})
	for _, path := range []string{"/redirect?host=127.0.0.1", "/redirect?host=localhost", "/script?host=" + lan, "/refresh?host=127.0.0.1"} {
		p, err := read(t, r, at+path)
		if err != nil || p.Text != "" || len(p.Notes) != 1 || !strings.Contains(p.Notes[0], ErrHome.Error()) {
			t.Errorf("%s: got %+v, %v", path, p, err)
		}
	}
	p, err := read(t, r, at+"/all")
	if err != nil || strings.Contains(p.Text, "secret") || strings.Contains(p.Text, "worked") || strings.Count(p.Text, "failed") != 9 {
		t.Errorf("got %+v, %v", p, err)
	}
	if len(tried) != 9 {
		t.Errorf("only %d of 9 tries came to an end", len(tried))
	}
	if came.Load() != 0 || got.Load() != 0 {
		t.Errorf("%d connections and %d packets arrived", came.Load(), got.Load())
	}
}

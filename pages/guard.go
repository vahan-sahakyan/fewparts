package pages

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"sync/atomic"
	"syscall"
	"time"
)

// ErrHome is for an address that is not on the public internet.
var ErrHome = errors.New("it leads to this computer, the home network or another place that isn't public, and I don't go there")

var errMuch = errors.New("the page loads too much")

// closed are the networks that nobody on the internet has an address in, next to those that netip knows by itself.
// Some of them only wrap an address of the old kind, which could be one at home.
var closed = prefixes("0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24",
	"203.0.113.0/24", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20")

// public is where all addresses of the new kind are that somebody on the internet can have.
var public = netip.MustParsePrefix("2000::/3")

func prefixes(all ...string) (p []netip.Prefix) {
	for _, one := range all {
		p = append(p, netip.MustParsePrefix(one))
	}
	return p
}

// home are the networks that this computer is in. With the new kind of addresses, the printer next to it can have a
// public one too. A home gets a /48 at most, and may be split into smaller networks, so all of that is home.
func home() (all []netip.Prefix, err error) {
	addrs, err := net.InterfaceAddrs()
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err != nil || p.Bits() == 0 {
			continue
		}
		if p.Addr().Is6() && !p.Addr().Is4In6() {
			p = netip.PrefixFrom(p.Addr(), min(p.Bits(), 48))
		}
		all = append(all, p.Masked())
	}
	return all, err
}

func isPublic(a netip.Addr, home []netip.Prefix) bool {
	a = a.WithZone("").Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.Is6() && !public.Contains(a) {
		return false
	}
	for _, p := range append(closed[:len(closed):len(closed)], home...) {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// guard makes the connections for one page. It looks at the address at the moment of connecting, after the name was
// looked up. So it doesn't matter what name it was, how the page led there, or whether the name had another address before.
type guard struct {
	allow   func(netip.AddrPort) bool // see Reader.Allow
	most    int64                     // bytes that may come in
	came    atomic.Int64
	refused atomic.Bool // something led to a place that isn't public
}

func (g *guard) check(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if g.allow != nil && g.allow(to) {
		return nil
	}
	near, err := home()
	if err != nil { // then nobody knows what is home
		return err
	}
	if !isPublic(to.Addr(), near) {
		g.refused.Store(true)
		return ErrHome
	}
	return nil
}

func (g *guard) dial(ctx context.Context, network, address string) (net.Conn, error) {
	d := net.Dialer{Timeout: 10 * time.Second, Control: g.check}
	c, err := d.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	return counted{c, g}, nil
}

// transport never asks the environment for a proxy, because that one would do the connecting.
func (g *guard) transport() *http.Transport {
	return &http.Transport{DialContext: g.dial, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 10 * time.Second, MaxResponseHeaderBytes: 256 << 10}
}

// counted ends a connection when the page has loaded too much.
type counted struct {
	net.Conn
	guard *guard
}

func (c counted) Read(p []byte) (int, error) {
	if c.guard.came.Load() > c.guard.most {
		return 0, errMuch
	}
	n, err := c.Conn.Read(p)
	c.guard.came.Add(int64(n))
	return n, err
}

// proxy is the only way out for Chromium. It ends with its ctx, and every connection through it does too.
func (g *guard) proxy(ctx context.Context) (address string, err error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("no proxy: %w", err)
	}
	transport := g.transport()
	plain := &httputil.ReverseProxy{
		Rewrite:       func(r *httputil.ProxyRequest) { r.Out.Host = r.In.Host },
		Transport:     transport,
		FlushInterval: -1,
		// An answer from here would look like one from the page, so there is none.
		ErrorHandler: func(http.ResponseWriter, *http.Request, error) { panic(http.ErrAbortHandler) },
	}
	s := &http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodConnect:
				g.tunnel(ctx, w, r)
			case r.URL.Scheme == "http" && r.URL.Host != "":
				plain.ServeHTTP(w, r)
			default:
				http.Error(w, "this is a proxy", http.StatusBadRequest)
			}
		}),
	}
	go s.Serve(l)
	context.AfterFunc(ctx, func() {
		s.Close()
		transport.CloseIdleConnections()
	})
	return l.Addr().String(), nil
}

// tunnel is for https, of which a proxy sees only where it goes.
func (g *guard) tunnel(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	there, err := g.dial(ctx, "tcp", r.Host)
	if err != nil {
		http.Error(w, "no way there", http.StatusBadGateway)
		return
	}
	defer there.Close()
	here, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer here.Close()
	stop := context.AfterFunc(ctx, func() { here.Close(); there.Close() })
	defer stop()
	if _, err := here.Write([]byte("HTTP/1.1 200 OK\r\n\r\n")); err != nil {
		return
	}
	go func() {
		buffered.WriteTo(there) // what came right behind the request, and then the rest
		there.Close()
	}()
	io.Copy(here, there)
}

package hands

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Socket runs programs through a socket of systemd, which starts recipes/online/run.py for each connection. So the system
// decides what they can reach, and who may open the socket.
type Socket struct {
	Path  string
	Time  time.Duration
	Whole bool // see Local
}

func (s Socket) Run(ctx context.Context, argv ...string) (Result, error) {
	if len(argv) == 0 {
		return Result{}, errors.New("no program")
	}
	line, err := quoted(argv)
	if err != nil {
		return Result{}, err
	}
	most := orElse(s.Time)
	limited, cancel := context.WithTimeout(ctx, most+10*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(limited, "unix", s.Path)
	if err != nil {
		return Result{}, fmt.Errorf("no way to the internet: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(limited, func() { conn.Close() })()
	// The other end has its own clock too, but it doesn't know this one.
	if _, err = fmt.Fprintf(conn, "exec timeout -k 2 %.1f %s", most.Seconds(), line); err == nil {
		err = conn.(*net.UnixConn).CloseWrite()
	}
	out, wrong, code := start{stop: !s.Whole}, start{}, -1
	from := bufio.NewReader(conn)
	for err == nil && code < 0 {
		var head [5]byte
		if _, err = io.ReadFull(from, head[:]); err != nil {
			break
		}
		part := io.LimitReader(from, int64(binary.BigEndian.Uint32(head[1:])))
		switch head[0] {
		case 'o':
			_, err = io.Copy(&out, part)
		case 'e':
			_, err = io.Copy(&wrong, part)
		case 'c':
			var text []byte
			if text, err = io.ReadAll(part); err == nil {
				code, err = strconv.Atoi(string(text))
			}
		default:
			err = errors.New("the answer makes no sense")
		}
	}
	r := Result{Out: out.String(), Err: wrong.String(), Cut: out.full}
	switch {
	case ctx.Err() != nil:
		return r, ctx.Err()
	case r.Cut && !s.Whole:
		return r, nil
	case limited.Err() != nil || code == 124 || code == 137:
		return r, ErrSlow
	case err != nil:
		return r, fmt.Errorf("the way to the internet broke off: %w", err)
	}
	r.Code = code
	return r, nil
}

// reaches prints each address, like 127.0.0.1/22, that a program there can connect to.
const reaches = `printf '%s\n' "$@" | xargs -P 16 -I{} timeout 2 bash --norc -c ': </dev/tcp/{} && echo {}' 2>/dev/null; echo tried`

// FindOnline returns h if it can't reach this machine and the home network. It tries what answers from here right now.
func FindOnline(ctx context.Context, h Hands) (Hands, error) {
	near := answering(ctx, nearby())
	if len(near) == 0 {
		return nil, errors.New("nothing at home answers, so nobody can tell whether it is closed")
	}
	got, err := h.Run(ctx, append([]string{"bash", "--norc", "-c", reaches, "bash"}, near...)...)
	open, all := strings.CutSuffix(strings.TrimSpace(got.Out), "tried")
	switch {
	case err != nil:
		return nil, err
	case !all:
		return nil, fmt.Errorf("the test ended with the code %d: %s", got.Code, strings.TrimSpace(got.Err))
	case strings.TrimSpace(open) != "":
		return nil, fmt.Errorf("a program could reach %s", strings.Join(strings.Fields(open), ", "))
	}
	return h, nil
}

// nearby lists what listens on this machine, on each of its addresses, and the usual ports of the router.
func nearby() (all []string) {
	own := []string{"127.0.0.1", "127.0.0.53"}
	addresses, _ := net.InterfaceAddrs()
	for _, a := range addresses {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			own = append(own, n.IP.String())
		}
	}
	routes, _ := os.ReadFile("/proc/net/route")
	for _, l := range strings.Split(string(routes), "\n") {
		if f := strings.Fields(l); len(f) > 2 && f[1] == "00000000" {
			for _, port := range []string{"53", "80", "443"} {
				all = append(all, address(f[2])+"/"+port)
			}
		}
	}
	tcp, _ := os.ReadFile("/proc/net/tcp")
	for _, l := range strings.Split(string(tcp), "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || f[3] != "0A" { // it listens
			continue
		}
		ip, hex, _ := strings.Cut(f[1], ":")
		port, _ := strconv.ParseUint(hex, 16, 16)
		at := []string{address(ip)}
		if at[0] == "0.0.0.0" {
			at = own
		}
		for _, a := range at {
			all = append(all, fmt.Sprintf("%s/%d", a, port))
		}
	}
	return all[:min(len(all), 64)]
}

// address reads how /proc writes an address of IPv4.
func address(hex string) string {
	n, _ := strconv.ParseUint(hex, 16, 32)
	return net.IPv4(byte(n), byte(n>>8), byte(n>>16), byte(n>>24)).String()
}

func answering(ctx context.Context, all []string) (open []string) {
	found := make([]bool, len(all))
	done := make(chan bool)
	for i, to := range all {
		go func() {
			conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp", strings.Replace(to, "/", ":", 1))
			if found[i] = err == nil; found[i] {
				conn.Close()
			}
			done <- true
		}()
	}
	for range all {
		<-done
	}
	for i, to := range all {
		if found[i] {
			open = append(open, to)
		}
	}
	return open
}

package hands

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// Reading runs programs that can look at everything that their user can read, and do nothing else: they change no
// file, reach nobody over a network or a socket, and stop no other program. Nobody has to know what a program does
// for that, because the system forbids it. Get one from FindReading, which has tried whether that is true here.
type Reading struct {
	Hands Hands
	way   way
}

// way is one means of a system to shut a program in.
type way struct {
	name string
	// shell is for sh. It runs "$@" shut in, and has to end with its code.
	shell string
}

// ways are all that are known, the best one first. Another system gets another line.
var ways = []way{{"bubblewrap", bubblewrap}}

// With bubblewrap, a program gets a world of its own, in which every file system is read-only.
//   - /run is where the sockets of the services are. Behind them are programs that can do what this one can't.
//     It is closed, and not empty, so that whoever looks there gets an error and no wrong answer.
//   - /dev is a new one with what every program needs. Its /dev/shm is empty, can be written, and is gone afterwards.
//   - It sees the other processes, because /proc stays. But it can't send them anything.
//
// The path is whole, because the user itself may have another program with this name.
var bubblewrap = "printf '" + octal(noSockets()) + "' | /usr/bin/bwrap --seccomp 3 --unshare-user --cap-drop ALL --ro-bind / / --dev /dev" +
	" --perms 0000 --tmpfs /run --unshare-pid --unshare-ipc --new-session --die-with-parent --setenv TMPDIR /dev/shm -- \"$@\" 3<&0 </dev/null"

// noSockets is a filter for the kernel, in which the call for a new socket fails. Without one there is no network, and
// also no way to a service through a file. It is better than a network of its own, because that would look as if
// nothing was listening on any port. Programs for another kind of processor than these two fail in every call.
func noSockets() []byte {
	const (
		load, equal, atLeast, done = 0x20, 0x15, 0x35, 0x06
		allow, refuse              = 0x7fff0000, 0x00050001 // the second one is "operation not permitted"
		x86, arm                   = 0xc000003e, 0xc00000b7
		ioUring                    = 425 // it can make sockets too
	)
	var b []byte
	for _, line := range []struct {
		code    uint16
		yes, no uint8 // how many lines to skip
		with    uint32
	}{
		{load, 0, 0, 4}, // the processor
		{equal, 0, 4, x86},
		{load, 0, 0, 0},             // the call
		{atLeast, 7, 0, 0x40000000}, // the same calls once more, under other numbers
		{equal, 6, 0, 41},
		{equal, 5, 4, ioUring},
		{equal, 0, 4, arm},
		{load, 0, 0, 0},
		{equal, 2, 0, 198},
		{equal, 1, 0, ioUring},
		{done, 0, 0, allow},
		{done, 0, 0, refuse},
	} {
		b = binary.LittleEndian.AppendUint16(b, line.code)
		b = append(b, line.yes, line.no)
		b = binary.LittleEndian.AppendUint32(b, line.with)
	}
	return b
}

func octal(b []byte) string {
	text := ""
	for _, c := range b {
		text += fmt.Sprintf(`\%03o`, c)
	}
	return text
}

func (r Reading) Run(ctx context.Context, argv ...string) (Result, error) {
	return r.Hands.Run(ctx, append([]string{"sh", "-c", r.way.shell, "sh"}, argv...)...)
}

// able says what a program can do that it shouldn't. It tries each thing, and takes back what worked. Without a wall,
// there is no try to connect: where a firewall swallows that in silence, it takes as long as somebody waits for it.
const able = `
for d in "$HOME" /tmp /var/tmp /run /run/user/$(id -u); do
	if [ -n "$d" ] && f=$(mktemp -p "$d" 2>/dev/null); then rm "$f"; echo "write to $d"; fi
done
for p in /proc/[0-9]*; do
	if [ -w "$p/root/tmp" ]; then echo "get out through $p"; fi
done
if ls /run >/dev/null 2>&1; then echo "look for services"; fi
if [ "$1" = shut ]; then
	case $(timeout 2 bash --norc -c ': </dev/tcp/127.0.0.1/9' 2>&1) in *socket:*) ;; *) echo "open a connection" ;; esac
fi
if [ $$ -gt 20 ]; then echo "stop other programs"; fi
echo tried`

// FindReading looks for a way that works for the user behind h, and tries it. The error says why there is none.
func FindReading(ctx context.Context, h Hands) (Hands, error) {
	try := func(h Hands, how string) ([]string, error) {
		got, err := h.Run(ctx, "bash", "--norc", "-c", able, "bash", how)
		can, all := strings.CutSuffix(strings.TrimSpace(got.Out), "tried")
		if err == nil && !all {
			err = fmt.Errorf("it ended with the code %d: %s", got.Code, strings.TrimSpace(got.Err))
		}
		return strings.FieldsFunc(can, func(r rune) bool { return r == '\n' }), err
	}
	open, err := try(h, "open")
	if err != nil {
		return nil, err
	}
	if len(open) < 3 { // it can write and stop programs, or the test doesn't see what it should
		return nil, fmt.Errorf("the test itself doesn't work here: without any wall, it only finds %q", open)
	}
	var why error
	for _, w := range ways {
		r := Reading{Hands: h, way: w}
		can, err := try(r, "shut")
		if err == nil && len(can) == 0 {
			return r, nil
		}
		if err == nil {
			err = fmt.Errorf("a program could %s", strings.Join(can, ", "))
		}
		why = errors.Join(why, fmt.Errorf("%s: %w", w.name, err))
	}
	return nil, why
}

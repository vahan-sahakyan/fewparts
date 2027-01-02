"""Runs one command for hands.Socket. systemd starts it for each connection, as the user without rights.

It reads the command until the other side stops writing. Then it sends frames: a letter, the length in 4 bytes, and the
bytes. o is output, e is an error output, c is the exit code and the end. If the other side goes away, the command ends.
"""
import os, selectors, signal, socket, struct, subprocess, sys, time

MOST = float(sys.argv[1]) if len(sys.argv) > 1 else 60
conn = socket.socket(fileno=0)
os.set_inheritable(0, False)
command = b"".join(iter(lambda: conn.recv(65536), b""))
if not command:
    sys.exit()
p = subprocess.Popen(["/bin/sh", "-c", command], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
pipes = selectors.DefaultSelector()
pipes.register(p.stdout, selectors.EVENT_READ, b"o")
pipes.register(p.stderr, selectors.EVENT_READ, b"e")
end, code = time.monotonic() + MOST, None


def send(kind, data):
    conn.sendall(kind + struct.pack(">I", len(data)) + data)


try:
    while pipes.get_map() and time.monotonic() < end:
        ready = pipes.select(0.2)
        for key, _ in ready:
            data = os.read(key.fd, 65536)
            if data:
                send(key.data, data)
            else:
                pipes.unregister(key.fileobj)
        if not ready and p.poll() is not None:  # something in the background keeps them open
            break
    try:
        code = p.wait(max(0, end - time.monotonic()))
    except subprocess.TimeoutExpired:
        code = 124
    send(b"c", str(code if code >= 0 else 128 - code).encode())
except OSError:
    pass
finally:
    try:
        os.killpg(p.pid, signal.SIGKILL)
    except OSError:
        pass

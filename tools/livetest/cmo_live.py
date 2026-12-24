"""Start a real Cache Me Outside server for service tests.

Tests import this with:

    sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "livetest"))
    import cmo_live

`cmo_live.server_binary()` is None when src/valkey-server has not been built;
tests then skip (unittest.SkipTest) instead of failing.
"""
import os
import socket
import subprocess
import tempfile
import time
import unittest

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))


def server_binary():
    p = os.environ.get("CMO_SERVER_BIN") or os.path.join(ROOT, "src", "valkey-server")
    return p if os.access(p, os.X_OK) else None


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def command(port, *args, password=None, user=None, timeout=5.0):
    """Send one command over RESP; returns the decoded reply (bytes/int/list/None)."""
    with socket.create_connection(("127.0.0.1", port), timeout=timeout) as s:
        f = s.makefile("rb")
        if password is not None:
            s.sendall(_enc(["AUTH", user or "default", password]))
            _read(f)
        s.sendall(_enc(list(args)))
        return _read(f)


def _enc(args):
    out = [b"*%d\r\n" % len(args)]
    for a in args:
        b = a if isinstance(a, bytes) else str(a).encode()
        out.append(b"$%d\r\n%s\r\n" % (len(b), b))
    return b"".join(out)


def _read(f):
    line = f.readline()[:-2]
    t, rest = line[:1], line[1:]
    if t == b"+":
        return rest
    if t == b"-":
        raise RuntimeError(rest.decode())
    if t == b":":
        return int(rest)
    if t == b"$":
        n = int(rest)
        return None if n < 0 else f.read(n + 2)[:-2]
    if t == b"*":
        n = int(rest)
        return None if n < 0 else [_read(f) for _ in range(n)]
    raise RuntimeError("unexpected reply %r" % line)


class Server:
    """A throwaway server in a temp dir. Use as a context manager."""

    def __init__(self, *args):
        self.bin = server_binary()
        if not self.bin:
            raise unittest.SkipTest("src/valkey-server is not built")
        self.dir = tempfile.mkdtemp(prefix="cmo-live-")
        self.port = free_port()
        self.args = list(args)
        self.proc = None

    def start(self):
        self.proc = subprocess.Popen(
            [self.bin, "--port", str(self.port), "--bind", "127.0.0.1", "--dir", self.dir, "--save", "",
             "--logfile", os.path.join(self.dir, "log")] + self.args,
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        deadline = time.time() + 10
        while time.time() < deadline:
            try:
                command(self.port, "PING")
                return self
            except (OSError, RuntimeError) as e:
                if isinstance(e, RuntimeError) and "NOAUTH" in str(e):
                    return self
                time.sleep(0.05)
        self.stop()
        raise RuntimeError("server did not start; log: %s" % self.log())

    def log(self):
        try:
            return open(os.path.join(self.dir, "log")).read()[-2000:]
        except OSError:
            return ""

    def stop(self):
        if self.proc and self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(10)
            except subprocess.TimeoutExpired:
                self.proc.kill()

    def __enter__(self):
        return self.start()

    def __exit__(self, *exc):
        self.stop()

#!/usr/bin/env python3
"""Point-in-time restore from a multi-part AOF directory (plan item 55).

Needs `aof-timestamp-enabled yes` (deploy/valkey.conf should set it) so the
server writes `#TS:<unix seconds>` annotations between commands.

  python3 pitr.py <appendonlydir> <out-dir> <unix-ts | ISO-8601>
  python3 pitr.py check <dir>      # verify a (restored) AOF directory; exit 1 on problems

Never modifies the source. Copies the base file and incr files in manifest order
into <out-dir>, cutting the stream at the first annotation later than the target,
and writes a matching manifest. Point a stopped node's appenddirname at <out-dir>
(or copy it over a scratch node) and start it to get the data as of that time.
"""
import datetime
import os
import shutil
import sys


def parse_ts(s):
    try:
        return int(s)
    except ValueError:
        d = datetime.datetime.fromisoformat(s.replace("Z", "+00:00"))
        if d.tzinfo is None:
            raise ValueError("ISO time needs a zone, e.g. 2026-11-01T01:00:00+08:00")
        return int(d.timestamp())


def read_manifest(path):
    entries = []
    with open(path) as f:
        for line in f:
            parts = line.split()
            if not parts:
                continue
            kv = dict(zip(parts[0::2], parts[1::2]))
            entries.append(kv)
    return entries


def cut(data, target):
    """Return (prefix, stopped): walk the RESP stream and stop before the first #TS > target.

    Bulk strings are skipped by length, so a value containing "#TS:" is never
    mistaken for an annotation.
    """
    pos, n = 0, len(data)
    while pos < n:
        end = data.find(b"\r\n", pos)
        if end == -1:
            return data, False
        head = data[pos:end]
        if head.startswith(b"#"):
            if head.startswith(b"#TS:"):
                try:
                    if int(head[4:]) > target:
                        return data[:pos], True
                except ValueError:
                    pass
            pos = end + 2
        elif head.startswith(b"*"):
            pos = end + 2
            for _ in range(int(head[1:])):
                e2 = data.find(b"\r\n", pos)
                if e2 == -1 or data[pos:pos + 1] != b"$":
                    raise ValueError("Corrupt AOF near byte %d" % pos)
                pos = e2 + 2 + int(data[pos + 1:e2]) + 2
        else:
            raise ValueError("Corrupt AOF near byte %d" % pos)
    return data, False


def _rdb_string(data, pos):
    """Read one RDB length-prefixed string (plain or integer-encoded). Returns (bytes, next_pos)."""
    b = data[pos]
    kind = b >> 6
    if kind == 0:
        n, pos = b & 0x3F, pos + 1
    elif kind == 1:
        n, pos = ((b & 0x3F) << 8) | data[pos + 1], pos + 2
    elif b == 0x80:
        n, pos = int.from_bytes(data[pos + 1:pos + 5], "big"), pos + 5
    elif b == 0x81:
        n, pos = int.from_bytes(data[pos + 1:pos + 9], "big"), pos + 9
    elif b in (0xC0, 0xC1, 0xC2):
        size = {0xC0: 1, 0xC1: 2, 0xC2: 4}[b]
        v = int.from_bytes(data[pos + 1:pos + 1 + size], "little", signed=True)
        return str(v).encode(), pos + 1 + size
    else:
        raise ValueError("unsupported RDB string encoding")
    if pos + n > len(data):
        raise ValueError("truncated RDB string")
    return data[pos:pos + n], pos + n


def base_time(data):
    """Unix time a base file was written, or None when it cannot be told.

    An AOF-format base starts with a #TS annotation (aof-timestamp-enabled); an
    RDB-preamble base carries the "ctime" aux field right after its header.
    """
    try:
        if data.startswith(b"#TS:"):
            return int(data[4:data.index(b"\r\n")])
        if data[:5] == b"REDIS" or data[:6] == b"VALKEY":
            pos = 9
            while pos < len(data) and data[pos] == 0xFA:
                key, pos = _rdb_string(data, pos + 1)
                val, pos = _rdb_string(data, pos)
                if key == b"ctime":
                    return int(val)
    except (ValueError, IndexError):
        pass
    return None


def restore(src, out, target):
    mf = [n for n in os.listdir(src) if n.endswith(".manifest")]
    if len(mf) != 1:
        raise SystemExit("Expected one .manifest in %s, found %d" % (src, len(mf)))
    entries = read_manifest(os.path.join(src, mf[0]))
    base = [e for e in entries if e.get("type") == "b"]
    incr = sorted((e for e in entries if e.get("type") == "i"), key=lambda e: int(e["seq"]))
    for e in base:
        with open(os.path.join(src, e["file"]), "rb") as f:
            written = base_time(f.read(65536))
        if written is not None and target < written:
            raise SystemExit("Target %d is earlier than the base file %s (written at %d); "
                             "this AOF directory cannot restore that point." % (target, e["file"], written))
    os.makedirs(out, exist_ok=False)
    try:
        return _restore_into(src, out, target, mf[0], base, incr)
    except BaseException:
        # Never leave a half-written restore behind; the directory is ours (created above).
        shutil.rmtree(out, ignore_errors=True)
        raise


def _restore_into(src, out, target, manifest, base, incr):
    kept = []
    for e in base:
        shutil.copyfile(os.path.join(src, e["file"]), os.path.join(out, e["file"]))
        kept.append(e)
    saw_ts = False
    for e in incr:
        with open(os.path.join(src, e["file"]), "rb") as f:
            data = f.read()
        saw_ts = saw_ts or b"#TS:" in data
        part, stopped = cut(data, target)
        with open(os.path.join(out, e["file"]), "wb") as f:
            f.write(part)
        kept.append(e)
        if stopped:
            break
    if incr and not saw_ts:
        raise SystemExit("No #TS annotations found; enable aof-timestamp-enabled first.")
    with open(os.path.join(out, manifest), "w") as f:
        for e in kept:
            f.write("file %s seq %s type %s\n" % (e["file"], e["seq"], e["type"]))
    return kept


def check(d):
    """Problems with an AOF directory (empty list when it looks loadable)."""
    problems = []
    try:
        mf = [n for n in os.listdir(d) if n.endswith(".manifest")]
    except OSError as e:
        return ["cannot read %s: %s" % (d, e)]
    if len(mf) != 1:
        return ["expected one .manifest in %s, found %d" % (d, len(mf))]
    entries = read_manifest(os.path.join(d, mf[0]))
    if not [e for e in entries if e.get("type") in ("b", "i")]:
        problems.append("manifest lists no base or incr files")
    for e in entries:
        if "file" not in e or "seq" not in e or "type" not in e:
            problems.append("bad manifest line: %r" % e)
            continue
        p = os.path.join(d, e["file"])
        if not os.path.isfile(p):
            problems.append("missing %s" % e["file"])
        elif e["type"] == "i":
            with open(p, "rb") as f:
                try:
                    cut(f.read(), 1 << 62)
                except ValueError as err:
                    problems.append("%s: %s" % (e["file"], err))
    return problems


def main(argv):
    if len(argv) == 3 and argv[1] == "check":
        problems = check(argv[2])
        for p in problems:
            print(p)
        print("ok" if not problems else "%d problem(s)" % len(problems))
        return 1 if problems else 0
    if len(argv) != 4:
        print(__doc__)
        return 2
    restore(argv[1], argv[2], parse_ts(argv[3]))
    print("Restored copy written to %s" % argv[2])
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))

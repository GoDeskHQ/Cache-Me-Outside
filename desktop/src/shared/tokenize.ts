// Splits a console line into arguments like redis-cli: whitespace separates,
// double quotes allow escapes (\n \t \" \\ \xHH), single quotes are literal.
export function tokenize(line: string): string[] {
  const out: string[] = [];
  let i = 0;
  const n = line.length;
  while (i < n) {
    while (i < n && /\s/.test(line[i])) i++;
    if (i >= n) break;
    let cur = "";
    let quoted = false;
    while (i < n && !/\s/.test(line[i])) {
      const c = line[i];
      if (c === '"') {
        quoted = true;
        i++;
        for (;;) {
          if (i >= n) throw new Error("unbalanced double quote");
          const d = line[i];
          if (d === '"') {
            i++;
            break;
          }
          if (d === "\\" && i + 1 < n) {
            const e = line[i + 1];
            if (e === "x" && /^[0-9a-fA-F]{2}$/.test(line.slice(i + 2, i + 4))) {
              cur += String.fromCharCode(parseInt(line.slice(i + 2, i + 4), 16));
              i += 4;
              continue;
            }
            cur += ({ n: "\n", r: "\r", t: "\t", b: "\b", a: "\x07" } as Record<string, string>)[e] ?? e;
            i += 2;
            continue;
          }
          cur += d;
          i++;
        }
      } else if (c === "'") {
        quoted = true;
        const end = line.indexOf("'", i + 1);
        if (end < 0) throw new Error("unbalanced single quote");
        cur += line.slice(i + 1, end);
        i = end + 1;
      } else {
        cur += c;
        i++;
      }
    }
    if (cur !== "" || quoted) out.push(cur);
  }
  return out;
}

/** Commands the console runs only after an explicit confirmation. */
export const DANGEROUS = new Set(["FLUSHALL", "FLUSHDB", "SHUTDOWN", "DEBUG", "SWAPDB", "MIGRATE", "REPLICAOF", "SLAVEOF", "FAILOVER", "CLUSTER", "MODULE", "SCRIPT", "FUNCTION", "ACL", "CONFIG", "KEYS"]);

export function needsConfirm(argv: string[]): boolean {
  if (!argv.length) return false;
  const cmd = argv[0].toUpperCase();
  if (cmd === "CONFIG" || cmd === "ACL" || cmd === "CLUSTER" || cmd === "SCRIPT" || cmd === "FUNCTION") {
    const sub = (argv[1] ?? "").toUpperCase();
    return !["GET", "LIST", "WHOAMI", "INFO", "NODES", "SLOTS", "SHARDS", "CAT", "EXISTS", "STATS"].includes(sub);
  }
  return DANGEROUS.has(cmd);
}

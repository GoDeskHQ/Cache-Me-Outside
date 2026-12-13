import { describe, expect, it } from "vitest";
import { encodeCommand, parseInfo, RespError, RespParser, toPlain } from "../src/shared/resp";

const dec = new TextDecoder();
const enc = new TextEncoder();

describe("RESP codec", () => {
  it("encodes commands as bulk arrays with byte lengths", () => {
    expect(dec.decode(encodeCommand(["SET", "k", "héllo"]))).toBe("*3\r\n$3\r\nSET\r\n$1\r\nk\r\n$6\r\nhéllo\r\n");
  });

  it("parses RESP2 and RESP3 types across chunk boundaries", () => {
    const p = new RespParser();
    const wire = "+OK\r\n-ERR bad\r\n:42\r\n$5\r\nhello\r\n$-1\r\n*2\r\n$1\r\na\r\n:1\r\n%1\r\n+k\r\n#t\r\n_\r\n,3.5\r\n(123456789012345678901234567890\r\n=8\r\ntxt:abcd\r\n";
    const bytes = enc.encode(wire);
    const out = [...p.push(bytes.slice(0, 7)), ...p.push(bytes.slice(7, 30)), ...p.push(bytes.slice(30))];
    expect(out[0]).toBe("OK");
    expect(out[1]).toBeInstanceOf(RespError);
    expect(out[2]).toBe(42);
    expect(out[3]).toBe("hello");
    expect(out[4]).toBeNull();
    expect(out[5]).toEqual(["a", 1]);
    expect(toPlain(out[6])).toEqual({ k: true });
    expect(out[7]).toBeNull();
    expect(out[8]).toBe(3.5);
    expect(typeof out[9]).toBe("bigint");
    expect(out[10]).toBe("abcd");
  });

  it("rejects oversized or malformed replies", () => {
    expect(() => new RespParser().push(enc.encode("$999999999999\r\n"))).toThrow(/too large/);
    expect(() => new RespParser().push(enc.encode("?x\r\n"))).toThrow(/unknown RESP type/);
  });

  it("parses INFO sections", () => {
    const i = parseInfo("# Server\r\nredis_version:7.4.0\r\n\r\n# Keyspace\r\ndb0:keys=3,expires=0\r\n");
    expect(i.server.redis_version).toBe("7.4.0");
    expect(i.keyspace.db0).toContain("keys=3");
  });
});

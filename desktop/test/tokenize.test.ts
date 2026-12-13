import { describe, expect, it } from "vitest";
import { needsConfirm, tokenize } from "../src/shared/tokenize";

describe("console tokenizer", () => {
  it("splits like redis-cli", () => {
    expect(tokenize('SET "my key" \'it\\s raw\' "a\\nb" \\x')).toEqual(["SET", "my key", "it\\s raw", "a\nb", "\\x"]);
    expect(tokenize('  GET   k  ')).toEqual(["GET", "k"]);
    expect(tokenize('SET k ""')).toEqual(["SET", "k", ""]);
    expect(tokenize('ECHO "\\x41"')).toEqual(["ECHO", "A"]);
  });
  it("rejects unbalanced quotes", () => {
    expect(() => tokenize('GET "oops')).toThrow();
    expect(() => tokenize("GET 'oops")).toThrow();
  });
  it("asks before destructive commands", () => {
    expect(needsConfirm(["flushall"])).toBe(true);
    expect(needsConfirm(["CONFIG", "SET", "maxmemory", "1"])).toBe(true);
    expect(needsConfirm(["CONFIG", "GET", "maxmemory"])).toBe(false);
    expect(needsConfirm(["GET", "k"])).toBe(false);
  });
});

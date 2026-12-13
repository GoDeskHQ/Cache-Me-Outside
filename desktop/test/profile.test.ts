import { describe, expect, it } from "vitest";
import { checkControlURL, validateProfile } from "../src/shared/profile";

const id = "0b5f1d7e-2a51-4c1e-9d3a-6f1f0a2b3c4d";

describe("profiles", () => {
  it("requires https for control planes except loopback", () => {
    expect(checkControlURL("https://cmo.example.com/app")).toBe("https://cmo.example.com");
    expect(checkControlURL("http://localhost:8080")).toBe("http://localhost:8080");
    expect(() => checkControlURL("http://cmo.example.com")).toThrow(/https/);
    expect(() => checkControlURL("https://user:pw@cmo.example.com")).toThrow(/credentials/);
    expect(() => checkControlURL("javascript:alert(1)")).toThrow();
  });
  it("validates direct profiles and requires TLS off-box", () => {
    const p = validateProfile({ id, kind: "direct", name: "Local", host: "127.0.0.1", port: 6379 });
    expect(p).toMatchObject({ kind: "direct", tls: false });
    expect(() => validateProfile({ id, kind: "direct", name: "Remote", host: "cache.example.com", port: 6379 })).toThrow(/TLS/);
    expect(validateProfile({ id, kind: "direct", name: "Remote", host: "cache.example.com", port: 6380, tls: true })).toMatchObject({ tls: true });
    expect(() => validateProfile({ id, kind: "direct", name: "x", host: "bad host", port: 1 })).toThrow(/host/);
    expect(() => validateProfile({ id, kind: "direct", name: "x", host: "localhost", port: 70000 })).toThrow(/port/);
    expect(() => validateProfile({ id: "x", kind: "control", name: "x", url: "https://a.example" })).toThrow(/id/);
  });
  it("never keeps secrets on the profile", () => {
    const p = validateProfile({ id, kind: "control", name: "Prod", url: "https://cmo.example.com", token: "key_fake_1", password: "pw" });
    expect(JSON.stringify(p)).not.toContain("key_fake_1");
    expect(JSON.stringify(p)).not.toContain("pw");
  });
});

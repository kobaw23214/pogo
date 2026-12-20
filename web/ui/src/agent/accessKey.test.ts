import { describe, expect, it } from "vitest";
import { generateAccessKey, validAccessKey } from "./accessKey";

describe("account access keys", () => {
  it("generates 32 unambiguous characters the server accepts", () => {
    const seen = new Set<string>();
    for (let i = 0; i < 50; i++) {
      const key = generateAccessKey();
      // No i, l, o, I, O, 0 or 1.
      expect(key).toMatch(/^[a-hjkmnp-zA-HJ-NP-Z2-9]{32}$/);
      expect(validAccessKey(key)).toBe(true);
      seen.add(key);
    }
    expect(seen.size).toBe(50);
  });

  it("draws again for bytes that would bias the alphabet", () => {
    // 55 letters: 256 % 55 = 36, so bytes 220..255 are thrown away.
    const batches = [[255, 220, 0], [1, 54, 2]];
    const key = generateAccessKey(3, (bytes) => {
      const next = batches.shift() ?? [];
      bytes.set(next.slice(0, bytes.length));
      return bytes;
    });
    // First batch keeps only 0 ("a"); the second fills the rest: 1 ("b"), 54 ("9").
    expect(key).toBe("ab9");
  });

  it("matches the server's shape rules", () => {
    expect(validAccessKey("0123456789abcdef")).toBe(true);
    expect(validAccessKey("with-dash_under.dot~tilde")).toBe(true);
    expect(validAccessKey("a".repeat(128))).toBe(true);
    expect(validAccessKey("0123456789abcde")).toBe(false);
    expect(validAccessKey("a".repeat(129))).toBe(false);
    expect(validAccessKey("has space 0123456789")).toBe(false);
    expect(validAccessKey("plus+0123456789abcd")).toBe(false);
    expect(validAccessKey("中文密钥0123456789abcd")).toBe(false);
  });
});

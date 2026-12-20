import { describe, expect, it } from "vitest";
import { parseUnifiedPatch } from "@/agent/displayDiff";
import { changedRanges, diffTokens, fileLanguage, replacement } from "./diffHighlight";

describe("review code emphasis", () => {
  it("retains whitespace and literal markup while marking only the replacement", () => {
    const before = '\tconst title = "<😀>";', after = '\tconst title = "<😁>";';
    const match = replacement(before, after)!;
    const tokens = diffTokens(after, fileLanguage("deep.dir/app.ts"), match.next);
    expect(tokens.map(t => t.text).join("")).toBe(after);
    expect(tokens.find(t => t.changed)).toEqual({ text: "😁", kind: "string", changed: true });
    expect(tokens.some(t => t.kind === "keyword")).toBe(true);
  });
  it("pairs rows inside one edit and ignores unrelated and unpaired lines", () => {
    const lines = parseUnifiedPatch("@@ -1,3 +1,4 @@\n-let count = 10\n-aaa\n+let count = 42\n+zzz\n+unpaired\n context");
    expect([...changedRanges(lines).keys()]).toEqual([0, 2]);
    expect(replacement("  alpha", "  xyz")).toBeNull();
    expect(replacement("  ", "   ")).toBeNull();
  });
  it("keeps minified input intact without allocating a token for every symbol", () => {
    const text = 'let x="a";'.repeat(500);
    expect(diffTokens(text, "ts")).toEqual([{ kind: "plain", text }]);
    expect(replacement(text, text + "a")).toBeNull();
  });
});

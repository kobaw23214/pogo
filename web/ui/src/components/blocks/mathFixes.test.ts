import katex from "katex";
import { describe, expect, it } from "vitest";
import { firstAccepted, type BlockCheck } from "./blockRepair";
import { mathCandidates } from "./mathFixes";

// Judged by KaTeX with the settings the page typesets with (markdownMath.ts).
function check(text: string): BlockCheck<string> {
  try {
    return { ok: true, value: katex.renderToString(text, { displayMode: true, throwOnError: true, strict: "warn", trust: false, maxSize: 100, maxExpand: 100 }) };
  } catch (cause) {
    return { ok: false, error: String((cause as Error).message) };
  }
}
const mend = (source: string) => firstAccepted(source, mathCandidates, check);

describe("a formula mended before anyone asks a model", () => {
  const mended: [string, string, string][] = [
    ["wrapped in $$", "$$\n\\frac{a}{b} = c\n$$", "\\frac{a}{b} = c"],
    ["wrapped in \\[ \\]", "\\[ E = mc^2 \\]", "E = mc^2"],
    ["wrapped in \\( \\)", "\\(x^2 + y^2\\)", "x^2 + y^2"],
    ["wrapped in $", "$\\sqrt{2}$", "\\sqrt{2}"],
    ["a stray $$ on one side", "\\sum_{i=1}^{n} i = \\frac{n(n+1)}{2} $$", "\\sum_{i=1}^{n} i = \\frac{n(n+1)}{2}"],
    // A dollar sign written \$ is the formula's own, not a delimiter.
    ["a stray $$ before a formula that ends in a dollar sign", "$$ \\text{price} = 5\\$", "\\text{price} = 5\\$"],
    ["a stray $$ after a formula that ends in a dollar sign", "\\text{price} = 5\\$ $$", "\\text{price} = 5\\$"],
  ];
  it.each(mended)("%s", (_, source, want) => {
    expect(check(source).ok, "the source itself must not typeset").toBe(false);
    const verdict = mend(source) as ReturnType<typeof firstAccepted<string>>;
    expect(!(verdict instanceof Promise) && verdict.ok && verdict.text).toBe(want);
  });

  const beyond: [string, string][] = [
    ["an unknown command", "\\frac{a}{b} + \\foo"],
    ["unbalanced braces", "\\frac{a}{b"],
    ["an environment never ended", "\\begin{matrix} a & b"],
    ["unbalanced braces inside delimiters", "$$\\frac{a}{b$$"],
  ];
  it.each(beyond)("leaves %s to the model", (_, source) => {
    const verdict = mend(source);
    expect(!(verdict instanceof Promise) && verdict.ok).toBe(false);
  });

  it("touches nothing inside a formula", () => {
    expect(mathCandidates("a \\$ b")).toEqual([]);
    expect(mathCandidates("x^2")).toEqual([]);
  });

  it("does not take an escaped dollar sign at the end for a delimiter", () => {
    // $ … \$ is not a formula in dollars: the last one is the formula's own.
    expect(mathCandidates("$x = 5\\$")).toEqual([]);
    expect(mathCandidates("5\\$$")).toEqual([]);
    // Two backslashes are a line break, and the dollar after them a delimiter.
    expect(mathCandidates("$a \\\\$")).toEqual(["a \\\\"]);
  });
});

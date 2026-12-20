import { beforeAll, describe, expect, it } from "vitest";
import MarkdownIt from "markdown-it";
import { inlineMathAt, installMarkdownMath, loadMath, renderMath } from "./markdownMath";

// KaTeX is fetched on first use; these tests are about what it renders once
// it is in. markdownMath.lazy.test.ts covers the moment before.
beforeAll(() => loadMath());

function engine() {
  const md = new MarkdownIt({ html: false });
  installMarkdownMath(md);
  return md;
}

describe("Markdown math", () => {
  it("renders inline and display formulas as accessible KaTeX", () => {
    const html = engine().render("Euler: $e^{i\\pi}+1=0$\n\n$$\nx=\\frac{-b\\pm\\sqrt{b^2-4ac}}{2a}\n$$");
    expect(html).toContain("katex");
    expect(html).toContain("katex-display");
    expect(html).toContain("<math");
  });

  it("does not treat ordinary currency as a formula", () => {
    const html = engine().render("总价是 $5 和 $10。 ");
    expect(html).not.toContain("katex");
    expect(html).toContain("$5 和 $10");
  });

  it("keeps invalid formulas and source HTML inert", () => {
    const html = engine().render("坏公式 $\\frac{$\n\n<img src=x onerror=alert(1)>");
    expect(html).toContain("math-inline-error");
    expect(html).not.toContain("<img");
    expect(() => renderMath("\\frac{", true)).toThrow();
  });

  it("keeps dollar signs in code spans and accepts adjacent formulas", () => {
    const html = engine().render("`$x$` $x$ 和 $y$；价格 $5.00 和 $10.00");
    expect(html).toContain("<code>$x$</code>");
    expect(html).toContain("katex");
    expect(html).toContain("$5.00 和 $10.00");
  });
  it("recognizes parenthesized, bracketed and inline display delimiters through the shared matcher", () => {
    const source = String.raw`\(a^2\) 与 \[b^2\] 和 $$c^2$$`;
    const tokens = engine().parseInline(source, {})[0].children!;
    expect(tokens.filter(token => token.type === "math_inline").map(token => token.content)).toEqual(["a^2", "b^2", "c^2"]);
    expect(engine().render(source).match(/class="katex"/g)).toHaveLength(3);
    expect(inlineMathAt("$5 和 $6", 0)).toBeNull();
    expect(inlineMathAt("$ x $", 0)).toBeNull();
    expect(inlineMathAt("$x\ny$", 0)).toBeNull();
    expect(inlineMathAt(String.raw`$x\$y$`, 0)?.source).toBe(String.raw`x\$y`);
    expect(inlineMathAt("$x$", 0, 2)).toBeNull();
  });
  it("renders bracketed display math and keeps escaped delimiters and code literal", () => {
    const html = engine().render("\\[\nx^2\n\\]\n\n`\\(code\\)` and \\\\(escaped\\)");
    expect(html).toContain("katex-display");
    expect(html).toContain("<code>\\(code\\)</code>");
    expect(html.match(/class="katex"/g)).toHaveLength(1);
  });
  it.each(["$$x$$ and $$y$$", String.raw`\[x\] and \[y\]`])("keeps consecutive display delimiters as separate formulas: %s", source => {
    const html = engine().render(source);
    expect(html.match(/class="katex"/g)).toHaveLength(2);
    expect(html).not.toContain("math-inline-error"); expect(html).not.toContain("math-block-error");
    expect(html).toContain(" and ");
  });
});

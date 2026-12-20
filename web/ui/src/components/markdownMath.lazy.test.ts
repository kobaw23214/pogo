// KaTeX arrives on demand. Each test file has its own copy of the module, so
// here it has not been fetched until a test renders a formula.
import { describe, expect, it } from "vitest";
import { computed } from "vue";
import MarkdownIt from "markdown-it";
import { installMarkdownMath, loadMath, renderMath } from "./markdownMath";

function engine() {
  const md = new MarkdownIt({ html: false });
  installMarkdownMath(md);
  return md;
}

describe("Markdown math before KaTeX has arrived", () => {
  it("shows a formula as its source, then typesets it in whatever rendered it", async () => {
    const md = engine();
    // What MarkdownView does: render inside a computed.
    const html = computed(() => md.render(["能量 $E=mc^2$，以及", "", "$$", String.raw`\int_0^1 x\,dx`, "$$"].join("\n")));

    expect(html.value).not.toContain("katex");
    expect(html.value).toContain('<code class="math-inline-pending">$E=mc^2$</code>');
    expect(html.value).toContain("math-block-pending");
    expect(html.value).toContain(String.raw`\int_0^1 x\,dx`);

    // Rendering the formula started the fetch; nobody had to ask for it.
    await loadMath();
    expect(html.value).toContain("katex");
    expect(html.value).toContain("katex-display");
    expect(html.value).not.toContain("pending");
  });

  it("leaves text without a formula alone", () => {
    const html = engine().render("总价是 $5 和 $10，没有公式。");
    expect(html).not.toContain("pending");
    expect(html).not.toContain("katex");
  });

  it("never turns the source it shows into markup", () => {
    // Whether or not KaTeX is in by now, the raw text must stay text.
    const html = engine().render("$a<b>c</b>$");
    expect(html).not.toContain("<b>");
  });

  it("tells a formula that is still waiting from one that is wrong", async () => {
    await loadMath();
    expect(renderMath("x^2", false)).toContain("katex");
    expect(() => renderMath(String.raw`\frac{`, true)).toThrow();
    expect(() => renderMath("   ", true)).toThrow();
  });
});

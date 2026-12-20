import { describe, expect, it } from "vitest";
import { renderWithWords } from "./markupTesting";
import MarkdownView from "./MarkdownView.vue";

const document = '<!DOCTYPE html>\n<html lang="zh"><head><title>Activity</title></head><body><h1>Summary</h1></body></html>';
const fence = (body: string) => ["```html", body, "```"].join("\n");
const render = (source: string, extra = {}) => renderWithWords(MarkdownView, { source, fileLinks: true, ...extra });

describe("HTML code fences in answers", () => {
  it("keeps the code and offers explicit actions with no frame on initial render", async () => {
    for (const source of [fence(document), fence("<html><body>HTML</body></html>")]) {
      const html = await render(source);
      expect(html).toContain('data-block-action="html-preview"');
      expect(html).toContain('data-block-action="html-download"');
      expect(html).toContain('data-block-action="copy"');
      expect(html).not.toMatch(/<iframe|srcdoc=|<h1>Summary/);
    }
  });

  it("does not offer actions on snippets, unfinished output or passive material", async () => {
    for (const html of [
      await render(fence("<div>demo</div>")),
      await render(fence("<html><body>cut")),
      await render(fence(document).slice(0, -3)),
      await render(fence(document), { streaming: true }),
      await render(fence(document), { passive: true }),
      await render(fence(document), { fileLinks: false }),
    ]) expect(html).not.toContain('data-block-action="html-');
  });
});

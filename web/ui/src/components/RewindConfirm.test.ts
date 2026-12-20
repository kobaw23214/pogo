import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString, type SSRContext } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import RewindConfirm, { type RewindChange } from "./RewindConfirm.vue";

async function render(props: Record<string, unknown>) {
  setLocale("zh-CN");
  const context: SSRContext = {};
  await renderToString(createSSRApp({ render: () => h(RewindConfirm, { anchor: null, turns: 2, changes: [], ...props }) }).use(i18n), context);
  return String(context.teleports?.body ?? "");
}
const change = (path: string, status: string, added = 0, removed = 0): RewindChange => ({ path, status, added, removed });

describe("going back to a message, asked beside its button", () => {
  it("asks the question, says how many turns go, and starts on Cancel", async () => {
    const html = await render({});
    expect(html).toContain('role="dialog"');
    expect(html).toContain("回到这条消息之前？");
    expect(html).toContain("之后的 2 轮对话会被删除。");
    expect(html).toContain(">取消<");
    expect(html).toContain("回到这里");
    // No files to bring back: nothing to tick.
    expect(html).not.toContain('type="checkbox"');
  });

  it("lists the files that come back, saying what happens to each", async () => {
    const html = await render({ changes: [change("report.md", "A"), change("README.md", "M", 10, 4), change("old.txt", "D")] });
    expect(html).toContain("之后的 2 轮对话会被删除。这期间改过的文件也会还原：");
    expect(html).toMatch(/report\.md[\s\S]*新建的，会被删除/);
    expect(html).toMatch(/README\.md[\s\S]*还原 14 行改动/);
    expect(html).toMatch(/old\.txt[\s\S]*删掉的，会找回/);
    expect(html).toMatch(/<input(?=[^>]*type="checkbox")(?=[^>]*checked)[^>]*>/);
    expect(html).toContain("同时还原文件");
  });

  it("shows five files and counts the rest", async () => {
    const changes = Array.from({ length: 8 }, (_, index) => change(`f${index}.md`, "M", 1, 0));
    const html = await render({ changes });
    expect(html.match(/class="rc-path"/g)).toHaveLength(5);
    expect(html).toContain("还有 3 个文件");
  });

  it("leaves the files out when they are to stay as they are", async () => {
    const html = await render({ changes: [change("README.md", "M", 1, 1)], restoreFiles: false });
    expect(html).toContain("之后的 2 轮对话会被删除。");
    expect(html).not.toContain("README.md");
  });

  it("says it is still looking while the files are not known", async () => {
    expect(await render({ changes: null })).toContain("正在查看这期间改过的文件…");
  });
});

// The other thing a person at this button may want (docs/compact-at.md).
describe("the two ways of summarising one side of the message", () => {
  it("are offered below the answer, as a named group of two buttons", async () => {
    const html = await render({ summarize: true });
    const group = html.match(/<div[^>]*class="rc-alt"[^>]*role="group"[^>]*aria-labelledby="([^"]+)"[^>]*>([\s\S]*?)<\/div><\/div>/);
    expect(group).not.toBeNull();
    expect(html).toContain(`id="${group![1]}"`);
    expect(group![2]).toContain("不删对话，只给模型腾出上下文：");
    expect(group![2]).toMatch(/<button(?=[^>]*type="button")(?=[^>]*data-testid="summarize-from")[^>]*>从这里往后整理<\/button>/);
    expect(group![2]).toMatch(/<button(?=[^>]*type="button")(?=[^>]*data-testid="summarize-upto")[^>]*>整理到这里为止<\/button>/);
    // They come after going back's own two buttons, so Tab reaches them last
    // and the box still opens on Cancel.
    expect(html.indexOf('data-testid="rewind-confirm-button"')).toBeLessThan(html.indexOf('data-testid="summarize-from"'));
    expect(html.indexOf('data-testid="summarize-from"')).toBeLessThan(html.indexOf('data-testid="summarize-upto"'));
  });

  it("are not offered unless asked for (a group conversation)", async () => {
    const html = await render({});
    expect(html).not.toContain("summarize-from");
    expect(html).not.toContain("summarize-upto");
    expect(html).not.toContain("rc-alt");
  });

  it("cannot be pressed while going back or another compaction is under way", async () => {
    for (const props of [{ busy: true }, { summarizeHeld: true }]) {
      const html = await render({ summarize: true, ...props });
      expect(html).toMatch(/<button(?=[^>]*data-testid="summarize-from")(?=[^>]*disabled)[^>]*>/);
      expect(html).toMatch(/<button(?=[^>]*data-testid="summarize-upto")(?=[^>]*disabled)[^>]*>/);
    }
    // Going back itself does not wait for a compaction here: the server says.
    expect(await render({ summarize: true, summarizeHeld: true })).not.toMatch(/<button(?=[^>]*data-testid="rewind-confirm-button")(?=[^>]*disabled)[^>]*>/);
    expect(await render({ summarize: true })).not.toMatch(/<button(?=[^>]*data-testid="summarize-from")(?=[^>]*disabled)[^>]*>/);
  });
});

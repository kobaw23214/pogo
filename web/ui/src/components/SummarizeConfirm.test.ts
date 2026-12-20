import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString, type SSRContext } from "vue/server-renderer";
import { i18n, setLocale, SUPPORTED_LOCALES } from "@/i18n";
import SummarizeConfirm from "./SummarizeConfirm.vue";

async function render(props: Record<string, unknown>, locale = "zh-CN") {
  setLocale(locale as Parameters<typeof setLocale>[0]);
  const context: SSRContext = {};
  await renderToString(createSSRApp({ render: () => h(SummarizeConfirm, { anchor: null, scope: "from", ...props }) }).use(i18n), context);
  setLocale("zh-CN");
  return String(context.teleports?.body ?? "");
}

describe("summarising one side of a message, asked beside its button", () => {
  it("says which side becomes a summary and that the conversation stays", async () => {
    const from = await render({ scope: "from" });
    expect(from).toContain("从这条消息起整理成摘要？");
    expect(from).toContain("这条消息之前的内容原样保留");
    expect(from).toContain('data-scope="from"');
    const upto = await render({ scope: "upto" });
    expect(upto).toContain("把这条消息之前的对话整理成摘要？");
    expect(upto).toContain("这条消息和它之后的内容原样保留");
    expect(upto).toContain('data-scope="upto"');
    // Neither deletes anything, and both say so.
    for (const html of [from, upto]) expect(html).toContain("页面上的对话都还在");
  });

  it("is a dialog named by its question and described by what will happen", async () => {
    const html = await render({});
    const dialog = html.match(/<section(?=[^>]*role="dialog")(?=[^>]*aria-labelledby="([^"]+)")(?=[^>]*aria-describedby="([^"]+)")[^>]*>/);
    expect(dialog).not.toBeNull();
    expect(html).toMatch(new RegExp(`<h3[^>]*id="${dialog![1]}"[^>]*>从这条消息起整理成摘要？</h3>`));
    expect(html).toMatch(new RegExp(`<p[^>]*id="${dialog![2]}"`));
  });

  it("has one optional line for what the summary should keep, with its own label", async () => {
    const html = await render({ keep: "保留测试命令" });
    const label = html.match(/<label[^>]*for="([^"]+)"[^>]*>摘要里要留什么（可选）<\/label>/);
    expect(label).not.toBeNull();
    const field = html.match(/<input(?=[^>]*data-testid="summarize-keep")[^>]*>/);
    expect(field).not.toBeNull();
    expect(field![0]).toContain(`id="${label![1]}"`);
    expect(field![0]).toContain('type="text"');
    expect(field![0]).toContain('maxlength="500"');
    expect(field![0]).toContain('value="保留测试命令"');
    expect(field![0]).toContain('placeholder="例如：保留测试命令和还没解决的问题"');
    expect(field![0]).not.toContain("disabled");
  });

  it("answers with Cancel or 整理, and Enter in the line is 整理", async () => {
    const html = await render({});
    // The line and the two buttons are one form whose submit button is 整理,
    // so Enter in the line confirms without a key handler of its own.
    const form = html.match(/<form[^>]*>([\s\S]*)<\/form>/);
    expect(form).not.toBeNull();
    expect(form![1]).toContain('data-testid="summarize-keep"');
    expect(form![1]).toMatch(/<button(?=[^>]*data-testid="summarize-cancel")(?=[^>]*type="button")[^>]*>[\s\S]*?取消/);
    expect(form![1]).toMatch(/<button(?=[^>]*data-testid="summarize-confirm-button")(?=[^>]*type="submit")[^>]*>[\s\S]*?整理/);
    expect(form![1].indexOf("summarize-keep")).toBeLessThan(form![1].indexOf("summarize-cancel"));
    expect(form![1].indexOf("summarize-cancel")).toBeLessThan(form![1].indexOf("summarize-confirm-button"));
  });

  it("holds still while the summary is being written", async () => {
    const html = await render({ busy: true });
    expect(html).toMatch(/<input(?=[^>]*data-testid="summarize-keep")(?=[^>]*disabled)[^>]*>/);
    expect(html).toMatch(/<button(?=[^>]*data-testid="summarize-cancel")(?=[^>]*disabled)[^>]*>/);
    expect(html).toMatch(/<button(?=[^>]*data-testid="summarize-confirm-button")(?=[^>]*disabled)[^>]*>/);
  });

  it("asks in every language the page speaks", async () => {
    const zh = await render({ scope: "upto" });
    const titleOf = (html: string) => html.match(/<h3[^>]*>([^<]+)<\/h3>/)?.[1] ?? "";
    const seen = new Set<string>();
    for (const locale of SUPPORTED_LOCALES) {
      for (const scope of ["from", "upto"] as const) {
        const html = await render({ scope }, locale);
        const title = titleOf(html);
        expect(title, `${locale} ${scope}`).not.toBe("");
        // A key that fell through to its name, or to another language, shows here.
        expect(title, `${locale} ${scope}`).not.toContain("askActions.");
        seen.add(`${scope}:${title}`);
        expect(html, `${locale} ${scope}`).not.toContain("askActions.");
      }
    }
    // Simplified and traditional Chinese may share a title; the other six may not.
    expect(seen.size).toBeGreaterThanOrEqual((SUPPORTED_LOCALES.length - 1) * 2);
    expect(titleOf(zh)).toBe("把这条消息之前的对话整理成摘要？");
  });
});

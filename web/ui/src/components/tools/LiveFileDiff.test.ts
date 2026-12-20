import { beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { textOf } from "@/components/markupTesting";
import { diffRows } from "@/agent/liveFileArgs";
import LiveFileDiff from "./LiveFileDiff.vue";

beforeEach(async () => { await setLocale("zh-CN"); });

async function render(props: Record<string, unknown>): Promise<string> {
  return renderToString(createSSRApp({ render: () => h(LiveFileDiff, { path: "ioc-site/app.py", added: 1, removed: 1, showRemoved: true, rows: [], earlier: 0, ...props }) }).use(i18n));
}

describe("the box a rewrite is drawn in", () => {
  it("says how far along the file it has come, with a hairline that says the same", async () => {
    const html = await render({ rewrite: { reached: 214, base: 397, over: false }, rows: [{ kind: "del", text: "- 50 pass" }, { kind: "add", text: "+ 50 print()" }] });
    expect(textOf(html)).toContain("改写中：写到第 214 行，原文件共 397 行");
    expect(html).toMatch(/class="progress-fill" style="transform:scaleX\(0\.539/);
    expect(textOf(html)).not.toContain("到这里都和原文件一样");
  });
  it("says nothing differs yet instead of drawing an empty box", async () => {
    expect(textOf(await render({ rewrite: { reached: 30, base: 397, over: false } }))).toContain("到这里都和原文件一样");
  });
  it("warns when the new text is far from the file", async () => {
    const html = await render({ rewrite: { reached: 300, base: 100, over: true } });
    expect(textOf(html)).toContain("和原文件差别很大，写完后列出全部改动");
    expect(html).toMatch(/class="(note warn|warn note)"/);
    expect(html).toMatch(/scaleX\(1\)/);
  });
  it("draws neither for a file being created or a finished rewrite", async () => {
    const html = await render({ rows: [{ kind: "add", text: "+1 a" }] });
    expect(html).not.toContain("progress");
    expect(html).not.toContain("live-file-note");
  });
  it("says a folded run of unchanged lines in the page's language, keeping its indent", async () => {
    const rows = diffRows("  22 a\n    … 113 unchanged line(s)\n+139 b");
    expect(rows.map(row => row.kind)).toEqual(["ctx", "meta", "add"]);
    const html = await render({ rows });
    expect(html).toContain(">    … 中间 113 行没有改动<");
    expect(textOf(html)).not.toContain("unchanged");
  });
  it("speaks every language the page does", async () => {
    for (const locale of ["zh-CN", "zh-TW", "en", "ja", "ko", "de", "fr", "es"]) {
      await setLocale(locale as never);
      for (const key of ["incomingArgs.rewriting", "incomingArgs.rewriteSame", "incomingArgs.rewriteOver", "diffView.unchanged"]) expect(i18n.global.te(key), `${locale} ${key}`).toBe(true);
      expect(i18n.global.t("incomingArgs.rewriting", { reached: 2, base: 3 })).toMatch(/2[^0-9]+3|3[^0-9]+2/);
    }
  });
});

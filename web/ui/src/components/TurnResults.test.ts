import { describe, expect, it } from "vitest";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { vTip } from "@/components/base/tip";
import TurnResults from "./TurnResults.vue";
import type { Exchange } from "@/agent/exchanges";
import type { TimelineCall } from "@/agent/timeline";
import { workspaceFileNavigationKey, type WorkspaceFileScope } from "@/agent/workspaceFileNavigation";

const edit = (path: string, added: number, removed: number): TimelineCall => ({
  callId: `e-${path}`, name: "edit", args: { path, oldText: "a", newText: "b" }, running: false,
  result: { call_id: "e", text: "ok", details: { path: `/work/${path}`, edits: 1, diff: "-a\n+b", patch: "", added, removed } },
} as TimelineCall);
const write = (path: string, added: number): TimelineCall => ({
  callId: `w-${path}`, name: "write", args: { path, content: "x" }, running: false,
  result: { call_id: "w", text: "ok", details: { path: `/work/${path}`, bytes: 10, created: true, added } },
} as TimelineCall);
const exchange = (...calls: TimelineCall[]): Exchange => ({
  id: "u1", user: { id: "u1", text: "改一下" }, turns: [{ kind: "turn", id: "m1", index: 1, thinking: "", text: "", streaming: false, calls }],
  notices: [], finished: true, stats: { calls: calls.length, failed: 0, files: 0, tools: {} },
} as unknown as Exchange);

async function render(ex: Exchange, recorded = false, htmlPreviewScope?: WorkspaceFileScope) {
  setLocale("zh-CN");
  const app = createSSRApp({ render: () => h(TurnResults as Component, { exchange: ex, recorded, htmlPreviewScope }) }).use(i18n);
  app.provide(workspaceFileNavigationKey, { scope: () => null, open() {} });
  app.directive("tip", vTip);
  return renderToString(app);
}
/** The same exchange, its turn's changes taken back (walkthrough 19). */
const undoneTurn = (ex: Exchange, restorable: boolean): Exchange =>
  ({ ...ex, user: { ...ex.user!, undone: true, ...(restorable ? { restorable: true } : {}) } });

const refused = (name: string, path: string): TimelineCall => ({
  callId: `p-${path}`, name, args: { path }, running: false,
  result: { call_id: "p", text: "Plan mode is on: nothing may be changed yet, so this call was not run. Keep investigating …", is_error: true },
} as TimelineCall);

describe("what a turn left, under its answer", () => {
  it("says a turn plan mode held back changed nothing, and how many steps wait for a plan", async () => {
    const html = await render(exchange(refused("write", "notes/plan-demo.md"), refused("edit", "README.md")));
    expect(html).toContain('data-testid="turn-plan-held"');
    expect(html).toContain("这一轮没有改动文件：2 步在计划档里没有执行，等你同意计划后再做。");
    expect(html).not.toContain("撤销这一轮的改动");
    // A turn that did change files says that instead.
    const changed = await render(exchange(refused("write", "notes/a.md"), edit("README.md", 1, 0)));
    expect(changed).not.toContain('data-testid="turn-plan-held"');
    expect(changed).toContain("已编辑 1 个文件");
    const observed = exchange(refused("edit", "a.txt"));
    observed.user!.turnChangeCount = 1;
    expect(await render(observed, true)).not.toContain("turn-plan-held");
    observed.user!.turnChangeCount = 0;
    observed.user!.turnChangePartial = true;
    expect(await render(observed, true)).not.toContain("turn-plan-held");
    // Nothing held, nothing changed: nothing to say.
    expect(await render(exchange())).not.toContain("turn-results");
  });

  it("has the line in every language", async () => {
    for (const locale of ["en", "zh-TW", "ja", "ko", "de", "fr", "es"] as const) {
      const html = await (async () => { const app = createSSRApp({ render: () => h(TurnResults as Component, { exchange: exchange(refused("write", "a.md")) }) }).use(i18n); setLocale(locale); app.directive("tip", vTip); return renderToString(app); })();
      expect(html, locale).toContain('data-testid="turn-plan-held"');
      expect(html, locale).not.toContain("turnResults.");
    }
    setLocale("zh-CN");
  });

  it("shows historical tool changes for review even when a saved file snapshot is unavailable", async () => {
    const html = await render(exchange(edit("README.md", 14, 2), edit("src/app.py", 12, 0)));
    expect(html).toContain("已编辑 2 个文件");
    expect(html).toMatch(/class="plus"[^>]*>\+26</);
    expect(html).toMatch(/class="minus"[^>]*>−2</);
    expect(html).not.toContain('data-testid="turn-undo"');
    expect(html).toContain("查看变更");
  });

  it("keeps deliverables and the legacy review readable after undo, without another write action", async () => {
    const several = await render(undoneTurn(exchange(write("preview.html", 3), write("notes/b.md", 2), edit("README.md", 1, 1)), true));
    expect(several).toContain("打开预览");
    expect(several).toContain("result-list");
    expect(several).toContain("已编辑 3 个文件");
    expect(several).toContain("这一轮的改动已撤销");
    expect(several).not.toContain('data-testid="turn-redo"');
  });

  it("renders a read-only page thumbnail only for an HTML file in the supplied conversation workspace", async () => {
    const scope = { conversationId: "peek-session", cwd: "/work/peek", workspace: "peek", root: "/work" };
    const inside = exchange(write("site/index.html", 3));
    const scoped = await render(inside, false, scope);
    expect(scoped).toContain('class="html-browser-pane thumbnail"');
    expect(scoped).toContain("只读预览");
    expect(await render(inside)).not.toContain("html-browser-pane");
    expect(await render(exchange(write("../other/index.html", 3)), false, scope)).not.toContain("html-browser-pane");
  });

  it("leaves the verified snapshot to its own review and suppresses edits with no net change", async () => {
    const ex = exchange(write("page.html", 1), edit("notes.md", 1, 1));
    ex.user!.turnChangeCount = 2;
    const changed = await render(ex, true);
    expect(changed).toContain("打开预览");
    expect(changed).not.toContain("查看变更");
    ex.user!.turnChangeCount = 0;
    expect(await render(ex, true)).not.toContain("turn-results");
  });

  it("previews the first three paths and the exact remaining count", async () => {
    const files = Array.from({ length: 30 }, (_, i) => edit(`pkg/file-${i}.ts`, i, 0));
    const html = await render(exchange(...files));
    expect(html).toContain("已编辑 30 个文件");
    expect(html).toContain("再显示 27 个文件");
    expect(html.match(/class="preview-row"/g)).toHaveLength(3);
    expect(html).toContain('data-path="pkg/file-2.ts"');
    expect(html).not.toContain('data-path="pkg/file-3.ts"');
  });

  it("shows known zeroes, and falls back to a status when a historical receipt has no counts", async () => {
    const html = await render(exchange(edit("README.md", 0, 2)));
    expect(html).toContain("+0");
    expect(html).toContain("−2");
    const missing = edit("notes.md", 0, 0);
    missing.result!.details = { path: "notes.md", edits: 1, diff: "-before\n+after" } as NonNullable<TimelineCall["result"]>["details"];
    const partial = await render(exchange(missing));
    expect(partial).toContain('class="file-status"');
    expect(partial).not.toContain('class="totals"');
    expect(partial).not.toContain("+0");
  });

  it("writes only the side that changed in a list's row", async () => {
    const html = await render(exchange(write("plan.md", 5), edit("README.md", 3, 0), edit("Makefile", 0, 2)));
    expect(html).toContain("这一轮的文件");
    expect(html).toContain("新建 · 5 行");
    expect(html).toMatch(/修改[\s\S]{0,40}class="plus"[^>]*>\+3</);
    expect(html).toMatch(/class="minus"[^>]*>−2</);
    const deliverables = html.split('<section class="change-card"')[0];
    expect(deliverables).not.toContain("+0");
    expect(deliverables).not.toContain("−0");
  });
});

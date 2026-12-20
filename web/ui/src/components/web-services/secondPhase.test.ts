import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, defineComponent, h, ref, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { textOf } from "@/components/markupTesting";
import { restoreTabs, workspacePreviewTabId, type DockTab } from "@/components/dockSheets";
import { browserSheetVisible } from "@/agent/browserSheets";
import { briefOf, buildOutcome, webServiceMissing } from "@/agent/webServiceSteps";
import type { TimelineCall } from "@/agent/timeline";
import type { WorkspaceCopy, WorkspacePreview } from "@/api/webUnits";
import StepMissing from "@/components/web-service-steps/StepMissing.vue";
import SaveCopyDialog from "./SaveCopyDialog.vue";
import WorkspacePreviewRow from "./WorkspacePreviewRow.vue";
import { unitItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import { aUnit, at, HOUR, NOW } from "./testing";
import { useServiceWords, type RowWho } from "./useServiceWords";

/**
 * The second phase of the Web services pages that this lane drew to the boards (ui-details 49, 50, 57,
 * 60): what a row's second line says first, the working copy's bar and dialog, the preview's tab, and
 * the two rows of a turn's card.
 */
beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN"); });
afterEach(() => vi.useRealTimers());

async function render(component: Component, props: Record<string, unknown> = {}, provide: (app: ReturnType<typeof createSSRApp>) => void = () => {}) {
  const app = createSSRApp({ render: () => h(component, props) }).use(i18n);
  app.component("el-dialog", defineComponent({
    props: { modelValue: Boolean, title: String },
    setup: (p, { slots }) => () => p.modelValue ? h("div", { role: "dialog", "aria-label": p.title }, [slots.default?.(), slots.footer?.()]) : null,
  }));
  app.component("el-input", defineComponent({ props: { modelValue: String, placeholder: String }, setup: p => () => h("input", { value: p.modelValue, placeholder: p.placeholder }) }));
  provide(app);
  return tidy(await renderToString(app));
}

describe("a row's second line (ui-details 50)", () => {
  let words!: ReturnType<typeof useServiceWords>;
  beforeEach(async () => { await render(defineComponent({ setup() { words = useServiceWords(); return () => null; } })); });
  const who: RowWho = { agent: "代码讲解" };
  const line = (extra: Parameters<typeof aUnit>[0], seen?: (id: string) => boolean) => {
    const item = unitItem(aUnit(extra)), w = { ...who, ...(seen ? { seen } : {}) };
    return [words.subLine(item, NOW, false, w), words.subTone(item, NOW, w)];
  };
  it("says one thing, in the board's order", () => {
    // A version waits for its owner, before a preview that runs.
    expect(line({ latest_version: 8, pending_requests: 1, preview: { count: 1, agent: true } })).toEqual(["Java 17 · v7.0.0 · 代码讲解提交了 v8.0.0", ""]);
    // Something went wrong and the Agent looks into it: in red, without the version.
    expect(line({ state: "failed", running: false, last_error: { code: "SERVICE_RESTART_GAVE_UP", message: "" }, lately: { id: "n1", kind: "gave-up", at: at(), wake: { state: "asked", session: "c1" }, looking: true } }))
      .toEqual(["Java 17 · 停了，代码讲解正在排查", "red"]);
    // Asked, and done: how it is, as before.
    expect(line({ state: "failed", running: false, last_error: { code: "SERVICE_OUT_OF_MEMORY", message: "" }, lately: { id: "n1", kind: "gave-up", at: at(), wake: { state: "asked", session: "c1" } } })[1]).toBe("");
    // A way back, in amber, until its owner has seen it on the service's page.
    expect(line({ current_version: 11, latest_version: 12, lately: { id: "n2", kind: "rolled-back", version: 12, restored_version: 11, at: at() } }))
      .toEqual(["Java 17 · v12.0.0 没起来，已退回 v11.0.0", "amber"]);
    expect(line({ current_version: 11, latest_version: 12, lately: { id: "n2", kind: "rolled-back", version: 12, restored_version: 11, at: at() } }, id => id === "n2"))
      .toEqual(["Java 17 · v11.0.0 · 最新是 v12.0.0", ""]);
    // Whose preview runs.
    expect(line({ started_at: at(2 * HOUR), preview: { count: 1, agent: true } })[0]).toBe("Java 17 · v7.0.0 · 代码讲解的预览在跑");
    expect(line({ preview: { count: 1 } })[0]).toBe("Java 17 · v7.0.0 · 你的预览在跑");
    expect(line({ preview: { count: 1, account: "bob" } })[0]).toBe("Java 17 · v7.0.0 · bob 的预览在跑");
    expect(line({ preview: { count: 2, agent: true } })[0]).toBe("Java 17 · v7.0.0 · 2 个预览在跑");
  });
  it("is as before where the page does not say whose", () => {
    expect(words.subLine(unitItem(aUnit({ preview: { count: 1, agent: true }, lately: { id: "n2", kind: "rolled-back", version: 8, restored_version: 7, at: at() } })), NOW)).toBe(words.subLine(unitItem(aUnit()), NOW));
  });
});

describe("the last row of the working copy's bar (ui-details 57)", () => {
  const preview = (extra: Partial<WorkspacePreview>): WorkspacePreview => ({ preview_id: "wp_0123456789abcdef0123456789abcdef", state: "ready", ready: true, expires_at: new Date(NOW + HOUR).toISOString(), ...extra });
  it("says how the preview is, and shows it in its tab", async () => {
    const running = await render(WorkspacePreviewRow, { preview: preview({}), since: 0 });
    expect(textOf(running)).toMatch(/^预览在运行 · \d\d:\d\d 自动停止 打开$/);
    const building = await render(WorkspacePreviewRow, { preview: preview({ state: "building" }), since: NOW - 4000 });
    expect(textOf(building)).toBe("预览正在更新 · 4 秒 打开");
    const stale = await render(WorkspacePreviewRow, { preview: preview({ state: "failed", error: { code: "BUILD_FAILED", message: "", details: { excerpt: "main.go:5: undefined" } } }), since: 0 });
    expect(textOf(stale)).toBe("最新的改动没起来，看到的是上一次的 看原因 打开"); expect(stale).toContain("is-amber");
    const failed = await render(WorkspacePreviewRow, { preview: preview({ state: "failed", ready: false, error: { code: "HEALTH_CHECK_FAILED", message: "" } }), since: 0 });
    expect(failed).toContain("is-red"); expect(textOf(failed)).toMatch(/^预览没起来：/); expect(failed).not.toContain("workspace-preview-open-tab");
  });
});

describe("storing a working copy (ui-details 57)", () => {
  const copy = (extra: Partial<WorkspaceCopy> = {}): WorkspaceCopy => ({
    found: true, service_id: "wu_1", name: "扩线原料", project_root: "expand", panel_path: "expand", based_on: 7, latest_version: 7, changed_count: 3, can_activate: true, next_version_label: "v26.11.30-rc.1",
    changes: [{ path: "web/src/main/java/upload/UploadController.java", status: "modified" }, { path: "README.md", status: "modified" }, { path: "web/src/main/java/upload/FileNames.java", status: "added" }], ...extra,
  });
  it("asks what changed, lists the files, and lets the owner choose to put it in use", async () => {
    const html = await render(SaveCopyDialog, { open: true, copy: copy(), resolve: false, busy: false });
    expect(html).toContain('aria-label="把改动存成 v26.11.30-rc.1"');
    expect(textOf(html)).toContain("修改 web/…/upload/UploadController.java 修改 README.md 新增 web/…/upload/FileNames.java");
    expect(textOf(html)).toContain("存好就换上 构建、测试都过了、也启动成功才换；不然 v7.0.0 照常跑 只存下来，先不换");
    expect(textOf(html)).toContain("取消 存成 v26.11.30-rc.1");
  });
  it("tells a collaborator the owner decides, and a merge what to make sure of", async () => {
    const editor = await render(SaveCopyDialog, { open: true, copy: copy({ can_activate: false }), resolve: false, busy: false });
    expect(textOf(editor)).toContain("换不换由主人在“版本”里定，v7.0.0 照常跑。"); expect(editor).not.toContain("workspace-save-activate");
    const merged = await render(SaveCopyDialog, { open: true, copy: copy({ latest_version: 8, next_version_label: "v26.11.30-rc.2" }), resolve: true, busy: false });
    expect(textOf(merged)).toContain("先确认 v8.0.0 的改动已经合并进这份工作副本。"); expect(merged).not.toContain("workspace-save-activate");
    expect(merged).toContain('aria-label="把改动存成 v26.11.30-rc.2"');
  });
});

describe("a build that did not get its dependencies, in the conversation (ui-details 60, F2)", () => {
  const brief = briefOf({
    build_id: "bld_1", purpose: "build", state: "failed", excerpt: "", steps: [{ step: 1, kind: "build", name: "mvn", state: "failed" }],
    missing: [
      { kind: "maven", name: "com.squareup.okhttp3:okhttp", version: "5.0.0", reason: "absent", available: ["4.12.0", "4.11.0"] },
      { kind: "maven", name: "org.jsoup:jsoup", version: "1.18.1", reason: "no-match", available: ["1.17.2"] },
      { kind: "maven", name: "io.github.resilience4j:resilience4j-retry", version: "2.2.0", reason: "absent", available: [] },
      { kind: "maven", name: "x:y", version: "1", reason: "absent" },
    ],
  })!;
  it("says what is missing, not that it did not compile, and opens by itself", () => {
    expect(buildOutcome(brief, "build")).toEqual({ text: "缺 4 个依赖", tone: "bad" });
    const call = { name: "web_service", args: { action: "build", service_id: "wu_1" }, result: { is_error: false, text: "", details: { build: { ...brief } } } } as unknown as TimelineCall;
    expect(webServiceMissing(call)).toBe(true);
    expect(webServiceMissing({ ...call, args: { action: "status" } } as TimelineCall)).toBe(false);
  });
  it("lists three packages and what happens next, by account", async () => {
    const owner = await render(StepMissing, { brief, unitId: "wu_1" }, app => app.provide(webServicesPanelKey, { admin: ref(false) } as never));
    expect(textOf(owner)).toContain("com.squareup.okhttp3:okhttp 要 5.0.0 · 基础库和缓存里没有 · 可用 4.12.0、4.11.0");
    expect(textOf(owner)).toContain("io.github.resilience4j:resilience4j-retry 要 2.2.0 · 基础库和缓存里没有 · 一个版本也没有");
    expect(textOf(owner)).toContain("还有 1 个");
    expect(textOf(owner)).toContain("Agent 看到的也是这几行，会先改用可用的版本再构建。一定要原来的版本，就得请管理员补齐依赖。");
    expect(owner).toContain("step-missing-copy"); expect(owner).not.toContain("step-missing-fill");
    const admin = await render(StepMissing, { brief, unitId: "wu_1" }, app => app.provide(webServicesPanelKey, { admin: ref(true) } as never));
    expect(textOf(admin)).toContain("一定要原来的版本，就下载缺失清单，到能上网的 Pogo 上补齐依赖，再导入这里。");
    expect(admin).toContain("step-missing-fill"); expect(admin).toContain("step-missing-download");
  });
});

describe("the preview's tab (ui-details 57)", () => {
  const tab = (extra: Partial<DockTab> = {}): DockTab => ({
    id: workspacePreviewTabId("s1", "s1", "wu_1", "expand/web"), kind: "workspace-preview", parentSession: "s1", previewSession: "s1",
    previewService: "wu_1", previewRoot: "expand/web", previewName: "扩线原料", label: "扩线原料 · 预览", closable: true, ...extra,
  });
  it("comes back after a reload as it was, in the conversation it was opened from", () => {
    const { tabs } = restoreTabs({ open: [tab()] }, []);
    expect(tabs).toEqual([tab()]);
    expect(browserSheetVisible(tabs[0], "s1")).toBe(true); expect(browserSheetVisible(tabs[0], "s2")).toBe(false);
  });
  it("is dropped where what it names was tampered with", () => {
    for (const bad of [tab({ previewRoot: "../x" }), tab({ previewService: "wu 1" }), tab({ id: "wspreview:other" }), tab({ previewSession: undefined })]) {
      expect(restoreTabs({ open: [bad] }, []).tabs).toEqual([]);
    }
  });
});

import { afterEach, describe, expect, it } from "vitest";
import type { ToolCatalogEntry } from "@/api/types";
import { setLocale } from "@/i18n";
import { buildToolIdentityCatalog, createToolIdentityCatalogSession, pureSleepSeconds, resolveToolIdentity, type ToolCatalogResponse } from "./toolIdentity";

const tool = (wire: string, title: string, extra: Partial<ToolCatalogEntry> = {}): ToolCatalogEntry => ({ name: "lookup", wire_name: wire, title, description: "", input_schema: { type: "object" }, ...extra });
const response = (server: string, title = server): ToolCatalogResponse => ({ tools: [], mcp: [{ name: server, state: "connected", tools: [tool("mcp_hash", title)] }] });
setLocale("zh-CN");
afterEach(() => setLocale("zh-CN"));

describe("assistant-mode tools", () => {
  it("name the Router's and the Worker's tools and show what each call was about", () => {
    expect(resolveToolIdentity("session_read", { session_id: "20261104T161622Z-1a5ec3cbe9022d2cfc53ed1d", call: "3.2" })).toMatchObject({ name: "读取会话", target: "20261104T161622Z-1a5e · 3.2", glyph: "read" });
    expect(resolveToolIdentity("sessions_list", { since: "2026-11-01", until: "2026-11-03" })).toMatchObject({ name: "查看会话列表", target: "2026-11-01 – 2026-11-03" });
    expect(resolveToolIdentity("sessions_list", { query: "天坛" }).target).toBe("天坛");
    expect(resolveToolIdentity("session_recall", { query: "季度报表" })).toMatchObject({ name: "搜索历史会话", target: "季度报表" });
    // The work item's action is said in words, not as the tool spells it.
    expect(resolveToolIdentity("work_item", { action: "start", title: "写笔记" })).toMatchObject({ name: "交给会话", target: "写笔记" });
    expect(resolveToolIdentity("work_item", { action: "send", work_id: "w1" })).toMatchObject({ name: "给会话带话", target: "w1" });
    expect(resolveToolIdentity("work_item", { action: "list" })).toMatchObject({ name: "查看交办的事" });
    expect(resolveToolIdentity("work_item", { action: "later", title: "x" })).toMatchObject({ name: "工作项", target: "x" });
    expect(resolveToolIdentity("work_report", { status: "done", summary: "x" })).toMatchObject({ name: "提交回执", target: "done" });
    setLocale("en");
    expect(resolveToolIdentity("session_read", { session_id: "abc" }).name).toBe("Read session");
  });
});

describe("tool identity catalog", () => {
  it("uses explicit external mappings before a result exists, with result identity taking precedence", () => {
    const catalog = buildToolIdentityCatalog(response("server-a", "查询告警"));
    expect(resolveToolIdentity("mcp_hash", {}, undefined, catalog)).toMatchObject({ name: "查询告警", secondary: "server-a", server: "server-a", glyph: "mcp", protocolName: "mcp_hash" });
    expect(resolveToolIdentity("mcp_hash", {}, { server: "recorded-server", tool: "lookup", title: "历史标题" }, catalog)).toMatchObject({ name: "历史标题", secondary: "recorded-server · lookup", server: "recorded-server" });
    expect(resolveToolIdentity("mcp_unknown_hash", {}, undefined, catalog)).toMatchObject({ name: "mcp_unknown_hash", server: undefined });
  });

  it("does not confuse same-name tools on different servers or display-only declarations without a wire key", () => {
    const catalog = buildToolIdentityCatalog({ tools: [tool("", "missing identity")], mcp: [
      { name: "alpha", state: "connected", tools: [tool("mcp_alpha", "Alpha lookup")] },
      { name: "beta", state: "disconnected", tools: [tool("mcp_beta", "Beta lookup")] },
    ] });
    expect(resolveToolIdentity("mcp_alpha", {}, undefined, catalog).secondary).toBe("alpha");
    expect(resolveToolIdentity("mcp_beta", {}, undefined, catalog)).toMatchObject({ name: "Beta lookup", secondary: "beta" });
    expect(catalog.has("")).toBe(false);
  });

  it("clears the old session immediately and ignores late responses, including A to B to A", async () => {
    const pending: Array<{ session: string; resolve: (value: ToolCatalogResponse) => void }> = [];
    const loader = createToolIdentityCatalogSession(session => new Promise(resolve => pending.push({ session, resolve })));
    const firstA = loader.setSession("a");
    const firstB = loader.setSession("b");
    const secondA = loader.setSession("a");
    pending[2].resolve(response("a", "Current A")); await secondA;
    pending[0].resolve(response("a", "Stale A")); await firstA;
    pending[1].resolve(response("b", "B")); await firstB;
    expect(loader.catalog.value.get("mcp_hash")?.title).toBe("Current A");
    const bAgain = loader.setSession("b");
    expect(loader.catalog.value.size).toBe(0);
    pending[3].resolve(response("b", "Current B")); await bAgain;
    expect(loader.catalog.value.get("mcp_hash")?.title).toBe("Current B");
    loader.dispose();
  });

  it("uses only the newest refresh and keeps failure fallback scoped to the current session", async () => {
    let resolveOld!: (value: ToolCatalogResponse) => void;
    let attempt = 0;
    const loader = createToolIdentityCatalogSession(async () => {
      attempt++;
      if (attempt === 1) return response("a", "Initial");
      if (attempt === 2) return new Promise(resolve => { resolveOld = resolve; });
      if (attempt === 3) return response("a", "Newer");
      throw new Error("offline");
    });
    await loader.setSession("a");
    const old = loader.refresh(); await loader.refresh();
    resolveOld(response("a", "Old refresh")); await old;
    expect(loader.catalog.value.get("mcp_hash")?.title).toBe("Newer");
    await loader.refresh(); expect(loader.catalog.value.get("mcp_hash")?.title).toBe("Newer");
    await loader.setSession("b"); expect(loader.catalog.value.size).toBe(0);
    loader.dispose();
  });

  it("does not publish metadata after disposal", async () => {
    let resolve!: (value: ToolCatalogResponse) => void;
    const loader = createToolIdentityCatalogSession(() => new Promise(done => { resolve = done; }));
    const loading = loader.setSession("a"); loader.dispose();
    resolve(response("a")); await loading;
    expect(loader.catalog.value.size).toBe(0);
  });

  it("resolves synthetic tool declarations without inventing protocol support", () => {
    const catalog = buildToolIdentityCatalog({ tools: [tool("docs_pdf-info", "读取 PDF 信息", { skill: "documents", renderer: "table" })], mcp: [] });
    expect(resolveToolIdentity("docs_pdf-info", { path: "invoice.pdf" }, undefined, catalog)).toMatchObject({ name: "读取 PDF 信息", glyph: "skill", target: "invoice.pdf", secondary: "documents", renderer: "table" });
  });

  it("names a built-in skill as the skill library does, not by its identifier", () => {
    const catalog = buildToolIdentityCatalog({ tools: [tool("docs_pdf-text", "PDF 正文取段", { skill: "office" })], mcp: [] });
    // e2e old-tools: "PDF 正文取段 office docs/report.pdf" was the row.
    expect(resolveToolIdentity("docs_pdf-text", { path: "docs/report.pdf" }, undefined, catalog)).toMatchObject({ name: "PDF 正文取段", secondary: "办公文档", target: "docs/report.pdf" });
  });
});

describe("declared tool targets", () => {
  it("labels computer actions without displaying application names, window references or cell values", () => {
    for (const [action, name] of Object.entries({
      list_apps: "查看已打开的应用", list_windows: "列出可共享窗口", active_window: "查看前台应用",
      focus_window: "切换到目标窗口", switch_app: "切换到已选应用", launch_app: "启动记事本", fill: "填写表单字段",
      fill_cells: "批量填写单元格", wait_for: "等待指定控件出现", finish: "结束电脑任务",
      observe: "查看电脑窗口", watch: "等待并对比画面", act: "操作电脑窗口",
    })) {
      const label = resolveToolIdentity("computer", { action, name: "private-app", ref: "private-ref", text: "private-value" });
      expect(label).toEqual({ name, glyph: "computer", protocolName: "computer" });
    }
    for (const [kind, name] of Object.entries({ check: "勾选复选框", uncheck: "取消勾选", select: "选择选项", focus: "聚焦控件", unknown: "操作电脑窗口" })) {
      expect(resolveToolIdentity("computer", { action: "act", op: { kind, ref: "private" } }))
        .toEqual({ name, glyph: "computer", protocolName: "computer" });
    }
    expect(resolveToolIdentity("computer", { action: "private-app" }).name).toBe("操作电脑");
    setLocale("en");
    expect(resolveToolIdentity("computer", { action: "fill_cells" }).name).toBe("Fill multiple cells");
  });

  it("shows browser actions and their own targets without using typed secrets as object labels", () => {
    expect(resolveToolIdentity("browser", { action: "click", target: { text: "查询" }, tab_id: "t1" })).toMatchObject({ name: "点击", target: "查询" });
    expect(resolveToolIdentity("browser", { action: "click", target: "#search-button" })).toMatchObject({ name: "点击", target: "#search-button" });
    expect(resolveToolIdentity("browser", { action: "tab", tab_action: "switch", target: "tab-3" }).target).toBe("tab-3");
    expect(resolveToolIdentity("browser", { action: "navigate", url: "https://example.com/alerts" })).toMatchObject({ name: "打开页面", target: "https://example.com/alerts" });
    expect(resolveToolIdentity("browser", { action: "fill", text: "secret", target: { label: "Account" } }).target).toBe("Account");
    expect(resolveToolIdentity("browser", { action: "snapshot" })).toMatchObject({ name: "读取页面", target: undefined });
    expect(resolveToolIdentity("browser", { action: "snapshot" }, { action: "snapshot", ok: true, title: "Recorded page", active_tab: "t1" }).target).toBe("Recorded page");
  });

  it("names a workflow tool's version, template and trigger actions on their own, and leaves the others to the tool's name", () => {
    expect(resolveToolIdentity("agent_workflow_enable", { action: "bind_event", workflow_id: "aw_1" }).name).toBe("绑定事件触发");
    expect(resolveToolIdentity("agent_workflow_enable", { action: "skip_event" }).name).toBe("跳过卡住的事件");
    expect(resolveToolIdentity("agent_workflow_edit", { action: "restore" }).name).toBe("恢复旧版本");
    expect(resolveToolIdentity("agent_workflow_read", { action: "event_history" }).name).toBe("查看触发记录");
    expect(resolveToolIdentity("agent_workflow_enable", { action: "enable", workflow_id: "aw_1" }).name).toBe("启用内部工作流");
    expect(resolveToolIdentity("agent_workflow_edit", { action: "create" }).name).toBe("修改内部工作流");
    setLocale("en");
    expect(resolveToolIdentity("agent_workflow_enable", { action: "pause_binding" }).name).toBe("Pause event trigger");
  });

  it("recognizes only a literal standalone sleep command", () => {
    expect(pureSleepSeconds({ command: "sleep 1.5" })).toBe(1.5);
    expect(resolveToolIdentity("bash", { command: "sleep 45" })).toMatchObject({ name: "等待", target: "45 秒" });
    for (const command of ["sleep $SECONDS", "sleep 5; rm x", "cd /tmp && sleep 3", "sleep 1 && echo done", "sleep 1h", "sleep Infinity", "sleep -1"]) expect(pureSleepSeconds({ command })).toBeUndefined();
  });
});

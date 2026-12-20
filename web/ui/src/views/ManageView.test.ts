import { beforeEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import { attr, renderWithWords } from "@/components/markupTesting";
import ManageView from "./ManageView.vue";

vi.mock("@/components/ThemePicker.vue", () => ({ default: { render: () => null } }));
vi.mock("@/components/NotificationSettings.vue", () => ({ default: { render: () => null } }));
vi.mock("@/components/studio/StudioSidebar.vue", () => ({ default: { render: () => null } }));
vi.mock("@/components/studio/PublishDialog.vue", () => ({ default: { render: () => null } }));
// The integration here is the Studio shell's tab/panel and permission wiring;
// deployment forms have their own tests and need no API calls for this render.
vi.mock("@/components/SettingsDialog.vue", async () => {
  const { h } = await import("vue");
  return {
    __esModule: true,
    default: {
      props: ['section'],
      render(props: { section: string }) { return h('section', { class: 'settings-dialog-embed', 'data-section': props.section }); },
    },
  };
});

beforeEach(() => setLocale("zh-CN"));

const render = (over: Record<string, unknown> = {}) => renderWithWords(ManageView, {
  agents: [], models: [], templates: [], loading: false, catalogReady: true,
  saving: false, error: "", canManage: true, accountName: "viewer",
  passwordEnabled: true, isAdmin: true, section: "settings", buildVersion: "v1.0.0-dev",
  ...over,
});
const tabs = (html: string) => html.match(/<button\b[^>]*role="tab"[^>]*>/g) ?? [];
const panels = (html: string) => html.match(/<div\b[^>]*role="tabpanel"[^>]*>/g) ?? [];
const selected = (html: string) => tabs(html).filter(tab => attr(tab, "aria-selected") === "true");
const shown = (html: string) => panels(html).filter(panel => !/display:\s*none/.test(panel));

describe("DSH plugin management", () => {
  it("renders a standalone admin module outside the workspace settings", async () => {
    const html = await render({ section: "plugins" });
    expect(html).toContain("DSH 插件");
    expect(html).toContain('data-testid="plugin-center"');
    expect(html).not.toContain('class="settings-dialog-embed"');
    expect(await render({ section: "plugins", isAdmin: false })).not.toContain('data-testid="plugin-center"');
    expect(await render({ section: "plugins", loading: true, catalogReady: false })).not.toContain('data-testid="plugin-center"');
  });
});

describe("Studio settings tabs", () => {
  it("mounts computers as a separate module for enabled accounts, independently of settings", async () => {
    const options = { section: "computers" };
    expect(await render(options)).not.toContain('data-testid="computers-page"');
    expect(await render({ ...options, computerUse: true, catalogReady: false, loading: true })).not.toContain('data-testid="computers-page"');
    for (const isAdmin of [false, true]) {
      const html = await render({ ...options, computerUse: true, isAdmin });
      expect(html).toContain('data-testid="computers-page"');
      expect(html).toContain('data-testid="computer-add"');
      expect(html).toContain("电脑管理");
      expect(html).not.toContain('id="settings-tab-computers"');
    }
    expect(await render({ computerUse: true })).not.toContain('id="settings-tab-computers"');
    expect(await render({ ...options, computerUse: true, passwordEnabled: false })).toContain('data-testid="computers-page"');
  });
  it("passes service versions to the About tab", async () => {
    const html = await render({ settingsTab: "about", componentVersions: [{ role: "web-runner", version: "v26.12.11-rc.1", image_id: "00860672c222" }] });
    expect(html).toContain("pogo-web-runner");
    expect(html).toContain("v26.12.11-rc.1");
    expect(html).toContain("00860672c222");
    expect(html).toContain("v1.0.0-dev");
  });

  it.each([undefined, "unknown", "appearance", "notify", "about", "general", "runtime"])("admin tab %s names exactly one visible, focusable panel", async (settingsTab) => {
    const html = await render({ settingsTab });
    const current = settingsTab && settingsTab !== "unknown" ? settingsTab : "appearance";
    expect(html).toContain('role="tablist" aria-label="设置"');
    expect(tabs(html)).toHaveLength(5);
    expect(selected(html)).toHaveLength(1);
    expect(attr(selected(html)[0], "id")).toBe(`settings-tab-${current}`);
    expect(shown(html)).toHaveLength(1);
    const panel = shown(html)[0];
    expect(attr(panel, "id")).toBe(attr(selected(html)[0], "aria-controls"));
    expect(attr(panel, "aria-labelledby")).toBe(attr(selected(html)[0], "id"));
    expect(attr(panel, "tabindex")).toBe("0");
    expect(html.includes('class="settings-dialog-embed"')).toBe(current === "general");
    expect(html.includes('data-testid="runtime-environment"')).toBe(current === "runtime");
  });

  it("waits for the catalog and an open settings page before loading the runtime inventory", async () => {
    const runtime = { settingsTab: "runtime" };
    expect(await render({ ...runtime, loading: true, catalogReady: false })).not.toContain('data-testid="runtime-environment"');
    expect(await render({ ...runtime, error: "加载失败", catalogReady: false })).not.toContain('data-testid="runtime-environment"');
    expect(await render({ ...runtime, section: "agents" })).not.toContain('data-testid="runtime-environment"');
  });

  it.each([undefined, "notify", "about", "general", "runtime"])("ordinary account can open settings tab %s without any deployment content", async (settingsTab) => {
    const html = await render({ isAdmin: false, settingsTab });
    expect(tabs(html)).toHaveLength(3);
    expect(html).not.toContain('id="settings-tab-general"');
    expect(html).not.toContain('id="settings-panel-general"');
    expect(html).not.toContain('id="settings-tab-runtime"');
    expect(html).not.toContain('id="settings-panel-runtime"');
    expect(html).not.toContain('data-testid="runtime-environment"');
    expect(html).not.toContain('class="settings-dialog-embed"');
    expect(html).toContain('外观、语言、通知与版本信息。');
    const current = settingsTab === "notify" || settingsTab === "about" ? settingsTab : "appearance";
    expect(attr(selected(html)[0], "id")).toBe(`settings-tab-${current}`);
    expect(shown(html)).toHaveLength(1);
    expect(attr(shown(html)[0], "id")).toBe(`settings-panel-${current}`);
  });
});

describe("Agents being deleted", () => {
  it("stay on My Agents, faded, until they are gone", async () => {
    const deleting = [
      { id: "ag_run", name: "正在删的", started_at: "", updated_at: "", running: true, done: 2, steps: 12 },
      { id: "ag_stop", name: "删到一半的", started_at: "", updated_at: "", running: false, step: "files", done: 8, steps: 12, error: "删除停在「收尾」：磁盘满了" },
    ];
    const html = await render({ section: "agents", deleting });
    const cards = html.match(/<article[^>]*data-testid="deleting-agent"[^>]*>/g) ?? [];
    expect(cards.map(card => attr(card, "data-agent-id"))).toEqual(["ag_run", "ag_stop"]);
    expect(html).toContain("已完成 2/12 步");
    expect(html).toContain("删除停在「收尾」：磁盘满了");
    expect((html.match(/data-testid="deleting-agent-resume"/g) ?? []).length).toBe(1);
    expect(await render({ section: "agents" })).not.toContain('data-testid="deleting-agents"');
  });
});

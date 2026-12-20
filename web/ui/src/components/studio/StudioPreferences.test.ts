import { describe, expect, it, vi } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "@vue/server-renderer";
import { createI18n } from "vue-i18n";
import type { ComponentVersion } from "@/api/client";
import { formatMoment } from "@/agent/timeText";
import studioManagement from "@/i18n/messages/studioManagement";
import studioShell from "@/i18n/messages/studioShell";
import StudioPreferences from "./StudioPreferences.vue";

vi.mock("@/components/ThemePicker.vue", () => ({ default: { render: () => null } }));
vi.mock("@/components/NotificationSettings.vue", () => ({ default: { render: () => null } }));

async function renderPreferences(props: { section?: 'appearance' | 'notify' | 'about'; buildVersion?: string; buildCommit?: string; buildTime?: string; componentVersions?: ComponentVersion[] } = {}) {
  const i18n = createI18n({
    legacy: false,
    locale: "zh-CN",
    fallbackLocale: false,
    messages: {
      "zh-CN": {
        studioManagement: studioManagement.messages["zh-CN"],
        studioShell: studioShell.messages["zh-CN"],
      },
    },
  });
  const app = createSSRApp({ render: () => h(StudioPreferences, props) });
  app.use(i18n);
  return renderToString(app);
}

describe("Studio preferences build information", () => {
  it.each(['appearance', 'notify', 'about'] as const)("renders only the %s content when used by a settings tab", async (section) => {
    const html = await renderPreferences({ section, buildVersion: "v1.0.0-rc.64" });
    expect(html.includes('class="preferences"')).toBe(section === 'appearance');
    expect(html.includes('class="preferences-notify"')).toBe(section === 'notify');
    expect(html.includes('class="preferences-about"')).toBe(section === 'about');
  });

  it("keeps the combined personal preferences for My account", async () => {
    const html = await renderPreferences();
    expect(html).toContain('class="preferences"');
    expect(html).toContain('class="preferences-notify"');
  });

  it("reads the version and commit with a screen-reader-only commit label", async () => {
    const html = await renderPreferences({ buildVersion: "v1.0.0-rc.64", buildCommit: "abc1234def56" });
    expect(html).not.toContain("component-versions");
    const row = html.match(/<dl\b[^>]*>[\s\S]*?<\/dl>/)?.[0] ?? "";
    expect(html).toContain('aria-label="关于"');
    expect(row).toMatch(/class="pg-sr-only"[^>]*>提交\s*<\/span>/);
    expect(row.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim())
      .toBe("版本 v1.0.0-rc.64 提交 abc1234def56");
  });

  it("shows each component with its own version and image, retaining the app's build details only on its row", async () => {
    const buildTime = "2026-12-14T08:00:00Z";
    const roles = ["app", "worker", "office", "web-gateway", "web-runner", "web-deps", "web-egress", "plugin-runtime"];
    const names = ["pogo-base", "pogo-browser", "pogo-office", "pogo-web-gateway", "pogo-web-runner", "pogo-web-deps", "pogo-web-egress", "pogo-plugin-runtime"];
    const componentVersions = roles.map((role, i) => ({ role, version: `v26.12.${14 - i}-rc.1`, image_id: String(i).repeat(12) }));
    const html = await renderPreferences({
      section: "about", buildVersion: componentVersions[0].version, buildCommit: "abc1234-dirty", buildTime, componentVersions,
    });
    expect(html).toContain('aria-label="组件版本"');
    expect(html).toContain("镜像 ID");
    const rows = html.match(/<tr\b[^>]*>[\s\S]*?<\/tr>/g)?.slice(1) ?? [];
    expect(rows).toHaveLength(roles.length);
    componentVersions.forEach(({ version, image_id }, i) => {
      expect(rows[i]).toContain(names[i]);
      expect(rows[i]).toContain(version);
      expect(rows[i]).toContain(image_id);
      expect(rows[i].includes("abc1234-dirty")).toBe(i === 0);
      expect(rows[i].includes("构建于")).toBe(i === 0);
    });
  });

  it("supports a partial component list without image IDs or an explicit app row", async () => {
    const html = await renderPreferences({ buildVersion: "v26.12.14-rc.2", componentVersions: [{ role: "web-egress", version: "v26.12.12+abcd" }] });
    expect(html).toContain("v26.12.14-rc.2");
    expect(html).toContain("出站网关");
    expect(html).toContain("v26.12.12+abcd");
    expect(html).not.toContain("镜像 ID");
    expect(html).not.toContain("pogo-web-gateway");
  });

  it("omits the whole About section without a version, even if other metadata is present", async () => {
    const html = await renderPreferences({ buildCommit: "abc1234def56", buildTime: "2026-11-16T08:00:00Z", componentVersions: [{ role: "web-runner", version: "v26.12.11" }] });
    expect(html).not.toContain("preferences-about");
    expect(html).not.toContain("关于");
    expect(html).not.toContain("abc1234def56");
    expect(html).not.toContain("v26.12.11");
  });

  it("renders a development version without an empty commit label", async () => {
    const html = await renderPreferences({ buildVersion: "v1.0.0-dev" });
    expect(html).toContain("v1.0.0-dev");
    expect(html).not.toContain("build-commit");
    expect(html).not.toContain("pg-sr-only");
  });

  it("puts the formatted build time on the version tooltip", async () => {
    const buildTime = "2026-11-16T08:00:00Z";
    const html = await renderPreferences({ buildVersion: "v1.0.0-rc.64", buildTime });
    expect(html).toContain(`data-pg-tip="构建于 ${formatMoment(Date.parse(buildTime), "zh-CN")}"`);
  });

  it.each(["", "not-a-date"])("omits the tooltip for an unparseable build time (%s)", async (buildTime) => {
    const html = await renderPreferences({ buildVersion: "v1.0.0-rc.64", buildTime });
    expect(html).not.toContain("data-pg-tip");
    expect(html).not.toContain("构建于");
  });
});

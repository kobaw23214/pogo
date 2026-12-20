import { describe, expect, it } from "vitest";
import type { Component } from "vue";
import PgTabs from "./PgTabs.vue";
import { openingTags, renderBase } from "./testing";

const tabs = [
  { value: "library", label: "技能库" },
  { value: "monitor", label: "调用监控" },
];
const render = async (props: Record<string, unknown>) => (await renderBase(PgTabs as Component, { tabs, label: "技能视图", id: "skills", ...props })).html;
const buttons = (html: string) => openingTags(html, "button");

describe("tabs", () => {
  it("are a named tab list", async () => {
    const html = await render({ modelValue: "library" });
    expect(html).toMatch(/^<div class="pg-tabs" role="tablist" aria-label="技能视图">/);
    expect(html.match(/role="tab"/g)).toHaveLength(2);
  });

  it("select exactly the current tab", async () => {
    const [library, monitor] = buttons(await render({ modelValue: "monitor" }));
    expect(library).toContain('aria-selected="false"');
    expect(monitor).toContain('aria-selected="true"');
    expect(monitor).toContain("is-on");
    expect(library).not.toContain("is-on");
  });

  it("are one stop in the tab order", async () => {
    const [library, monitor] = buttons(await render({ modelValue: "monitor" }));
    expect(library).toContain('tabindex="-1"');
    expect(monitor).toContain('tabindex="0"');
  });

  it("derive the ids that tie a tab to its panel", async () => {
    const [library, monitor] = buttons(await render({ modelValue: "library" }));
    expect(library).toContain('id="skills-tab-library"');
    expect(library).toContain('aria-controls="skills-panel-library"');
    expect(monitor).toContain('id="skills-tab-monitor"');
    expect(monitor).toContain('aria-controls="skills-panel-monitor"');
  });

  it("make up an id when none is given, the same one for the tab and its panel", async () => {
    const [first] = buttons(await render({ modelValue: "library", id: undefined }));
    const tab = /id="([^"]+)-tab-library"/.exec(first)?.[1];
    expect(tab).toBeTruthy();
    expect(first).toContain(`aria-controls="${tab}-panel-library"`);
  });

  it("show a count after the label", async () => {
    const html = await render({ modelValue: "library", tabs: [{ value: "library", label: "技能库", count: 7 }, tabs[1]] });
    expect(html).toContain('<span class="pg-tabs__count">7</span>');
    expect(html.match(/pg-tabs__count/g)).toHaveLength(1);
  });

  it("reserve the bold width of each label so choosing a tab does not shift the rest", async () => {
    const html = await render({ modelValue: "library" });
    expect(html).toContain('<span class="pg-tabs__label" data-bold="技能库">技能库</span>');
  });

  it("underline the current tab in ink, with no fill and no accent", async () => {
    const source = (await import("./PgTabs.vue?raw")).default as string;
    const style = source.slice(source.indexOf("<style"));
    expect(style).toMatch(/\.pg-tabs__tab\.is-on::after\s*\{\s*background: var\(--el-text-color-primary\);/);
    expect(style).toContain("height: 2px;");
    expect(style).not.toContain("--el-color-primary");
    expect(style).not.toContain("--pg-accent");
  });
});

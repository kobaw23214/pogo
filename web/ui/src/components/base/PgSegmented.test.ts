import { describe, expect, it } from "vitest";
import { h, type Component } from "vue";
import PgSegmented from "./PgSegmented.vue";
import { openingTags, renderBase } from "./testing";

const options = [
  { value: "all", label: "全部" },
  { value: "ready", label: "已发布" },
  { value: "draft", label: "草稿" },
];
const render = async (props: Record<string, unknown>) => (await renderBase(PgSegmented as Component, { options, label: "按状态筛选", ...props })).html;
const buttons = (html: string) => openingTags(html, "button");

describe("the segmented control", () => {
  it("is a named radio group", async () => {
    const html = await render({ modelValue: "all" });
    expect(html).toMatch(/^<div class="pg-seg" role="radiogroup" aria-label="按状态筛选">/);
    expect(buttons(html)).toHaveLength(3);
    expect(html.match(/role="radio"/g)).toHaveLength(3);
  });

  it("checks exactly the chosen segment", async () => {
    const html = await render({ modelValue: "ready" });
    const [all, ready, draft] = buttons(html);
    expect(all).toContain('aria-checked="false"');
    expect(ready).toContain('aria-checked="true"');
    expect(ready).toContain("is-on");
    expect(draft).toContain('aria-checked="false"');
    expect(html.match(/is-on/g)).toHaveLength(1);
  });

  it("is one stop in the tab order: only the chosen segment can be tabbed to", async () => {
    const [all, ready, draft] = buttons(await render({ modelValue: "ready" }));
    expect(all).toContain('tabindex="-1"');
    expect(ready).toContain('tabindex="0"');
    expect(draft).toContain('tabindex="-1"');
  });

  it("still has a stop when the value matches nothing, or the chosen one is disabled", async () => {
    expect(buttons(await render({ modelValue: "gone" }))[0]).toContain('tabindex="0"');
    const disabled = buttons(
      await render({ modelValue: "all", options: [{ value: "all", label: "全部", disabled: true }, ...options.slice(1)] }),
    );
    expect(disabled[0]).toContain('tabindex="-1"');
    expect(disabled[1]).toContain('tabindex="0"');
  });

  it("shows the labels as text", async () => {
    const html = await render({ modelValue: "all" });
    expect(html).toContain(">全部</button>");
    expect(buttons(html)[0]).not.toContain("aria-label");
  });

  it("names each segment when only icons are drawn", async () => {
    const icon = { render: () => h("svg", { class: "glyph" }) };
    const html = await render({
      modelValue: "grid",
      iconOnly: true,
      options: [
        { value: "grid", label: "卡片视图", icon },
        { value: "list", label: "列表视图", icon },
      ],
      label: "切换视图",
    });
    expect(html).toContain('class="is-icons pg-seg"');
    expect(buttons(html)[0]).toContain('aria-label="卡片视图"');
    expect(buttons(html)[1]).toContain('aria-label="列表视图"');
    expect(html).not.toContain("卡片视图</button>");
    expect(html.match(/<svg class="glyph pg-seg__icon" aria-hidden="true">/g)).toHaveLength(2);
  });

  it("uses no accent for the chosen segment", async () => {
    const source = (await import("./PgSegmented.vue?raw")).default as string;
    const style = source.slice(source.indexOf("<style"));
    expect(style).not.toContain("--el-color-primary");
    expect(style).not.toContain("--pg-accent");
    expect(style).toContain("background: var(--pg-segment-thumb);");
  });

  it("draws the keyboard ring inside the segment, where a clipping container cannot cut it", async () => {
    const source = (await import("./PgSegmented.vue?raw")).default as string;
    const style = source.slice(source.indexOf("<style"));
    expect(style).toMatch(/\.pg-seg__item:focus-visible \{\s*outline-offset: -2px;\s*\}/);
  });
  it("has a compact size for a panel's head", async () => {
    const options = [{ value: "active", label: "进行中 2" }, { value: "all", label: "全部 5" }];
    expect(await render({ modelValue: "active", options, label: "筛选会话", size: "sm" })).toContain('class="is-sm pg-seg"');
    expect(await render({ modelValue: "active", options, label: "筛选会话" })).toContain('class="pg-seg"');
  });
});

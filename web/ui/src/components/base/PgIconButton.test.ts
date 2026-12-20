import { describe, expect, it } from "vitest";
import { h, type Component } from "vue";
import PgIconButton from "./PgIconButton.vue";
import { renderBase } from "./testing";

const render = async (props: Record<string, unknown>) =>
  (await renderBase(PgIconButton as Component, props, { default: () => h("svg", { viewBox: "0 0 24 24" }) })).html;
const tag = (html: string) => html.slice(0, html.indexOf(">") + 1);

describe("an icon-only button", () => {
  it("cannot be declared without a name", () => {
    const declared = (PgIconButton as unknown as { props: Record<string, { required?: boolean }> }).props;
    expect(declared.label.required).toBe(true);
  });

  it("carries its name as aria-label", async () => {
    expect(tag(await render({ label: "复制" }))).toContain('aria-label="复制"');
  });

  it("is 32 square by default and 28 when asked, never smaller", async () => {
    expect(tag(await render({ label: "复制" }))).toContain("pg-iconbtn--32");
    expect(tag(await render({ label: "复制", size: 28 }))).toContain("pg-iconbtn--28");
    const source = (await import("./PgIconButton.vue?raw")).default as string;
    const sizes = [...source.matchAll(/(?:width|height):\s*(\d+)px/g)].map((match) => Number(match[1]));
    expect(Math.min(...sizes)).toBe(28);
    expect(source).toContain("size?: 28 | 32;");
  });

  it("sizes its icon at 16 by default, 14 or 18 when asked", async () => {
    expect(tag(await render({ label: "复制" }))).toContain("font-size:16px");
    expect(tag(await render({ label: "复制", iconSize: 18 }))).toContain("font-size:18px");
  });

  it("is a plain button that does not submit forms", async () => {
    expect(tag(await render({ label: "复制" }))).toContain('type="button"');
  });

  it("deepens for the open panel or the chosen view, and lets the caller say what that means", async () => {
    const html = tag(await render({ label: "文件", active: true, "aria-pressed": "true" }));
    expect(html).toContain("is-active");
    expect(html).toContain('aria-pressed="true"');
    expect(tag(await render({ label: "文件" }))).not.toContain("is-active");
  });

  it("can be disabled", async () => {
    expect(tag(await render({ label: "复制", disabled: true }))).toMatch(/ disabled(=""|>| )/);
  });

  it("renders its icon", async () => {
    expect(await render({ label: "复制" })).toContain('<svg viewBox="0 0 24 24"></svg>');
  });
});

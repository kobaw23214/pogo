import { describe, expect, it } from "vitest";
import { h, type Component } from "vue";
import PgButton from "./PgButton.vue";
import { renderBase } from "./testing";

const render = async (props: Record<string, unknown>, slots: Record<string, () => unknown> = { default: () => "保存" }) =>
  (await renderBase(PgButton as Component, props, slots)).html;

/** The opening <button …> tag, which is where everything that matters is. */
const tag = (html: string) => html.slice(0, html.indexOf(">") + 1);

describe("the three levels", () => {
  it("is an outline button unless told otherwise", async () => {
    const html = await render({});
    expect(tag(html)).toContain('class="pg-btn pg-btn--md pg-btn--outline"');
    expect(html).toContain("保存");
  });

  it.each(["solid", "outline", "text"] as const)("draws %s", async (variant) => {
    expect(tag(await render({ variant }))).toContain(`pg-btn--${variant}`);
  });

  it("has a small size for rows inside cards", async () => {
    expect(tag(await render({ size: "sm" }))).toContain("pg-btn--sm");
  });
});

describe("a destructive action", () => {
  it("is a red outline, never a solid red", async () => {
    const html = tag(await render({ danger: true }));
    expect(html).toContain("pg-btn--outline");
    expect(html).toContain("is-danger");
    expect(html).not.toContain("pg-btn--solid");
  });

  it("has no red rule for the solid level at all", async () => {
    const source = (await import("./PgButton.vue?raw")).default as string;
    expect(source).toContain(".pg-btn--outline.is-danger");
    expect(source).toContain(".pg-btn--text.is-danger");
    expect(source).not.toContain(".pg-btn--solid.is-danger");
    // Red text on the canvas, a pale red line: the danger colour is never a fill.
    expect(source).not.toMatch(/background:\s*var\(--el-color-danger\)/);
  });
});

describe("as a native button", () => {
  it("does not submit a form by accident", async () => {
    expect(tag(await render({}))).toContain('type="button"');
    expect(tag(await render({ type: "submit" }))).toContain('type="submit"');
  });

  it("is disabled the native way", async () => {
    expect(tag(await render({ disabled: true }))).toMatch(/ disabled(=""|>| )/);
    expect(tag(await render({}))).not.toContain("disabled");
  });

  it("passes aria attributes through to the button", async () => {
    expect(tag(await render({ "aria-expanded": "true", "aria-controls": "panel" }))).toContain('aria-expanded="true" aria-controls="panel"');
  });

  it("draws a leading icon, hidden from screen readers", async () => {
    const html = await render({}, { default: () => "新建 Agent", icon: () => h("svg", { class: "plus" }) });
    expect(html).toContain('<span class="pg-btn__icon" aria-hidden="true"><svg class="plus"></svg></span>新建 Agent</button>');
  });
});

describe("while loading", () => {
  it("says it is busy and shows the spinner in place of the icon", async () => {
    const html = await render({ loading: true }, { default: () => "正在保存…", icon: () => h("svg", { class: "plus" }) });
    expect(tag(html)).toContain('aria-busy="true"');
    expect(tag(html)).toContain("is-loading");
    expect(html).toContain("pg-spinner");
    expect(html).not.toContain('class="plus"');
    expect(html).toContain("正在保存…");
  });

  it("stays focusable: marked aria-disabled, not disabled, so focus is not dropped mid-save", async () => {
    const html = tag(await render({ loading: true }));
    expect(html).toContain('aria-disabled="true"');
    expect(html).not.toMatch(/ disabled(=""|>| )/);
  });

  it("is neither busy nor aria-disabled otherwise", async () => {
    const html = tag(await render({}));
    expect(html).not.toContain("aria-busy");
    expect(html).not.toContain("aria-disabled");
  });
});

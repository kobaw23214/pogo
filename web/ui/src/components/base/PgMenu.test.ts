import { describe, expect, it } from "vitest";
import { effectScope, h, ref, type Component } from "vue";
import PgMenu from "./PgMenu.vue";
import { renderBase } from "./testing";
import { menuHost, menuItemRole, menuItems, openingIndex, placeMenu, triggerMoved, useMenuHost, type PgMenuEntry } from "./menu";

const sessionMenu: PgMenuEntry[] = [
  { key: "pin", label: "置顶" },
  { key: "rename", label: "重命名" },
  { key: "export", label: "导出为 Markdown", disabled: true },
  { separator: true },
  { key: "delete", label: "删除", danger: true },
];

const askMenu: PgMenuEntry[] = [
  { heading: "什么时候问我" },
  { key: "always", label: "每步都问", description: "改文件、运行命令前都先问你", checked: false },
  { key: "commands", label: "只问命令", description: "默认。只在运行命令前问你", checked: true },
  { separator: true },
  { key: "never", label: "不用问", description: "直接改文件、运行命令，不再询问", checked: false },
];

async function render(items: PgMenuEntry[], props: Record<string, unknown> = {}) {
  const { html, body } = await renderBase(
    PgMenu as Component,
    { items, ...props },
    { trigger: ({ props: bind }: { props: Record<string, unknown> }) => h("button", { type: "button", ...bind }, "更多") },
  );
  return { html, menu: body };
}

describe("the trigger", () => {
  it("says it opens a menu and that the menu is shut", async () => {
    const { html, menu } = await render(sessionMenu);
    expect(html).toContain('aria-haspopup="menu"');
    expect(html).toContain('aria-expanded="false"');
    expect(html).not.toContain("aria-controls");
    expect(menu).not.toContain('role="menu"');
  });

  it("points at the menu once it is open", async () => {
    const { html, menu } = await render(sessionMenu, { open: true });
    expect(html).toContain('aria-expanded="true"');
    const id = /aria-controls="([^"]+)"/.exec(html)?.[1];
    expect(id).toBeTruthy();
    expect(menu).toContain(`id="${id}"`);
  });
});

describe("the open menu", () => {
  it("is a menu named by its trigger, or by its label when it has one", async () => {
    const { html, menu } = await render(sessionMenu, { open: true });
    const triggerId = /<button type="button" id="([^"]+)"/.exec(html)?.[1];
    expect(menu).toContain('role="menu"');
    expect(menu).toContain(`aria-labelledby="${triggerId}"`);
    const named = await render(sessionMenu, { open: true, label: "会话的更多操作" });
    expect(named.menu).toContain('aria-label="会话的更多操作"');
    expect(named.menu).not.toContain("aria-labelledby");
  });

  it("draws actions as menu items, none of them in the tab order", async () => {
    const { menu } = await render(sessionMenu, { open: true });
    expect(menu.match(/role="menuitem"/g)).toHaveLength(4);
    expect(menu.match(/data-pg-menu-row/g)).toHaveLength(4);
    expect(menu.match(/<button[^>]*tabindex="-1"/g)).toHaveLength(4);
    expect(menu).toContain('role="separator"');
  });

  it("marks a disabled row without removing it", async () => {
    const { menu } = await render(sessionMenu, { open: true });
    expect(menu).toMatch(/aria-disabled="true"[^>]*>[\s\S]*?导出为 Markdown/);
    expect(menu.match(/aria-disabled/g)).toHaveLength(1);
  });

  it("paints a destructive row red", async () => {
    const { menu } = await render(sessionMenu, { open: true });
    expect(menu).toMatch(/class="is-danger pg-menu__row"[^>]*>[\s\S]*?删除/);
  });

  it("draws a choice as radios with one tick, and keeps the tick's place on the others", async () => {
    const { menu } = await render(askMenu, { open: true });
    expect(menu.match(/role="menuitemradio"/g)).toHaveLength(3);
    expect(menu.match(/aria-checked="true"/g)).toHaveLength(1);
    expect(menu.match(/aria-checked="false"/g)).toHaveLength(2);
    // The tick is the family's Check, wearing the menu's class.
    expect(menu.match(/<svg[^>]*class="pg-menu__tick"/g)).toHaveLength(1);
    expect(menu.match(/<span class="pg-menu__tick"/g)).toHaveLength(2);
    expect(menu).toMatch(/class="has-desc is-current pg-menu__row"/);
  });

  it("draws a multiple choice as checkboxes", async () => {
    const { menu } = await render(askMenu, { open: true, selection: "multiple" });
    expect(menu.match(/role="menuitemcheckbox"/g)).toHaveLength(3);
  });

  it("shows a heading, a second line and a note at the right", async () => {
    const { menu } = await render([...askMenu, { key: "model", label: "demo-model", hint: "上下文 200K" }], { open: true });
    expect(menu).toContain('<div class="pg-menu__heading" role="presentation">什么时候问我</div>');
    expect(menu).toContain('<span class="pg-menu__desc">默认。只在运行命令前问你</span>');
    expect(menu).toContain('<span class="pg-menu__hint">上下文 200K</span>');
    expect(menu).toMatch(/class="has-hint pg-menu__row"/);
  });

  it("leaves no tick column in a menu of plain actions", async () => {
    const { menu } = await render(sessionMenu, { open: true });
    expect(menu).not.toContain("pg-menu__tick");
  });
});

describe("which row takes focus on opening", () => {
  const rows = menuItems(askMenu);

  it("is the ticked one", () => {
    expect(openingIndex(rows)).toBe(1);
    expect(openingIndex(rows, "last")).toBe(1);
  });

  it("is the first usable one when nothing is ticked, or the last from the up arrow", () => {
    const actions = menuItems(sessionMenu);
    expect(openingIndex(actions)).toBe(0);
    expect(openingIndex(actions, "last")).toBe(3);
    expect(openingIndex(menuItems([{ key: "a", label: "A", disabled: true }, { key: "b", label: "B" }]))).toBe(1);
  });

  it("is the top of a menu that begins with things to do, though a choice further down is ticked", () => {
    // The phone's 添加 menu: its actions, then the models and when to ask.
    const add = menuItems([{ key: "file", label: "选择文件" }, { key: "folder", label: "选择文件夹" }, { separator: true },
      { key: "model:a", label: "demo-model", checked: true }, { key: "model:b", label: "demo-fast", checked: false }]);
    expect(openingIndex(add)).toBe(0);
    expect(openingIndex(add, "last")).toBe(3);
    // A choice with an action at its foot is still a choice.
    const ask = menuItems([{ key: "a", label: "每步都问", checked: false }, { key: "b", label: "只问命令", checked: true }, { separator: true }, { key: "rules", label: "命令规则…" }]);
    expect(openingIndex(ask)).toBe(1);
  });

  it("passes over a ticked row that is disabled, and gives -1 when nothing can be used", () => {
    expect(openingIndex(menuItems([{ key: "a", label: "A", checked: false }, { key: "b", label: "B", checked: true, disabled: true }]))).toBe(0);
    expect(openingIndex(menuItems([{ key: "a", label: "A", disabled: true }]))).toBe(-1);
    expect(openingIndex([])).toBe(-1);
  });
});

describe("rows and roles", () => {
  it("counts only the rows a keyboard can land on", () => {
    expect(menuItems(sessionMenu).map((item) => item.key)).toEqual(["pin", "rename", "export", "delete"]);
  });

  it("gives an action, a single choice and a multiple choice their own roles", () => {
    expect(menuItemRole({ key: "a", label: "A" }, "single")).toBe("menuitem");
    expect(menuItemRole({ key: "a", label: "A", checked: false }, "single")).toBe("menuitemradio");
    expect(menuItemRole({ key: "a", label: "A", checked: true }, "multiple")).toBe("menuitemcheckbox");
  });
});

describe("where the menu goes", () => {
  const viewport = { width: 1200, height: 800 };
  const menu = { width: 200, height: 160 };
  const button = { left: 500, top: 100, width: 32, height: 32 };

  it("opens below its trigger, 4px away, aligned to its start edge", () => {
    expect(placeMenu(button, menu, viewport)).toEqual({ left: 500, top: 136, placement: "bottom-start", origin: "top left" });
  });

  it("aligns to the end edge when asked, and grows from that corner", () => {
    expect(placeMenu(button, menu, viewport, "bottom-end")).toEqual({ left: 332, top: 136, placement: "bottom-end", origin: "top right" });
  });

  it("flips above when there is no room below, and grows from the bottom corner", () => {
    const low = { ...button, top: 700 };
    expect(placeMenu(low, menu, viewport)).toEqual({ left: 500, top: 536, placement: "top-start", origin: "bottom left" });
  });

  it("opens above when asked, and falls back below if above is full", () => {
    expect(placeMenu({ ...button, top: 400 }, menu, viewport, "top-end").placement).toBe("top-end");
    expect(placeMenu(button, menu, viewport, "top-start").placement).toBe("bottom-start");
  });

  it("stays below when neither side has room", () => {
    expect(placeMenu({ ...button, top: 100 }, { width: 200, height: 760 }, viewport).placement).toBe("bottom-start");
  });

  it("is cut to the room of the roomier side when neither holds it, and never hangs out of the window", () => {
    // Below a trigger near the top: 800 - 8 - 136 = 656 of room for a menu of 760.
    expect(placeMenu({ ...button, top: 100 }, { width: 200, height: 760 }, viewport)).toMatchObject({ top: 136, placement: "bottom-start", maxHeight: 656 });
    // The phone's 添加 menu on an empty conversation: asked above a trigger in the
    // middle of an 844-high window, 420 tall with 396 above it and 380 below.
    const phone = { width: 390, height: 844 };
    const add = { left: 20, top: 408, width: 44, height: 44 };
    expect(placeMenu(add, { width: 300, height: 420 }, phone, "top-start")).toEqual({ left: 20, top: 8, placement: "top-start", origin: "bottom left", maxHeight: 396 });
    // Asked above, but there is more room below: it goes there.
    expect(placeMenu({ ...add, top: 200 }, { width: 300, height: 700 }, phone, "top-start")).toMatchObject({ top: 248, placement: "bottom-start", maxHeight: 588 });
    // With room on a side nothing is cut.
    expect(placeMenu(button, menu, viewport).maxHeight).toBeUndefined();
  });

  it("slides sideways to stay 8px inside the viewport", () => {
    expect(placeMenu({ ...button, left: 1150 }, menu, viewport).left).toBe(1200 - 8 - 200);
    expect(placeMenu({ ...button, left: 40 }, menu, viewport, "bottom-end").left).toBe(8);
  });
});

// A dialog opened with showModal() is in the browser's top layer and makes the
// page under it inert: a menu left in the body opened behind it, unseen and
// out of reach (the new Agent dialog's 更多, 12-04).
describe("which element the menu is drawn in", () => {
  const dialog = { id: "editor" } as unknown as Element;
  /** A trigger with an open dialog around it, or none. */
  const inside = (found: Element | null) => ({ closest: (selector: string) => (selector === "dialog[open]" ? found : null) });

  it("is the open dialog its trigger is in", () => {
    expect(menuHost(inside(dialog))).toBe(dialog);
  });

  it("is the page's body anywhere else, in a dialog that is shut, and before there is a trigger", () => {
    expect(menuHost(inside(null))).toBe("body");
    expect(menuHost({ closest: (selector: string) => (selector === "dialog" ? dialog : null) })).toBe("body");
    expect(menuHost(null)).toBe("body");
  });

  it("is decided the moment the menu opens, before it renders, and kept while it fades out", () => {
    const open = ref(false);
    let trigger = inside(dialog);
    const scope = effectScope();
    const host = scope.run(() => useMenuHost(open, () => trigger))!;
    expect(host.value).toBe("body");
    // No tick in between: the frame that draws the menu already has it in the dialog.
    open.value = true;
    expect(host.value).toBe(dialog);
    // Shutting it does not carry it off mid-fade.
    trigger = inside(null);
    open.value = false;
    expect(host.value).toBe(dialog);
    // Opened again from a trigger on the page, it is the body's again.
    open.value = true;
    expect(host.value).toBe("body");
    scope.stop();
  });

  it("is the body when there is no page to look in (server rendering), and the menu goes there", async () => {
    const { menu } = await render(sessionMenu, { open: true });
    expect(menu).toContain('role="menu"');
  });

  it("is what PgMenu teleports to, looked up from its trigger", async () => {
    const source = (await import("./PgMenu.vue?raw")).default as string;
    expect(source).toContain("useMenuHost(open, () => anchor.value)");
    expect(source).toContain('<Teleport :to="host">');
    expect(source).not.toContain('<Teleport to="body">');
  });
});

describe("when a scroll closes it", () => {
  const placed = { left: 220, top: 380 };

  it("stays open when the trigger is where it was put against it: another part of the page scrolled, or a scroll was reported late", () => {
    expect(triggerMoved(placed, { left: 220, top: 380 })).toBe(false);
    expect(triggerMoved(placed, { left: 220.6, top: 379.4 })).toBe(false);
  });

  it("closes once a scroll has carried the trigger away, either way", () => {
    expect(triggerMoved(placed, { left: 220, top: 344 })).toBe(true);
    expect(triggerMoved(placed, { left: 220, top: 382 })).toBe(true);
    expect(triggerMoved(placed, { left: 180, top: 380 })).toBe(true);
  });
});

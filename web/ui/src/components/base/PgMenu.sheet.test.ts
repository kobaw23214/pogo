import { beforeEach, describe, expect, it, vi } from "vitest";
import { h, type Component } from "vue";

// Phone-wide or not, as the page's media query would say.
const width = vi.hoisted(() => ({ phone: true }));
vi.mock("@/agent/phoneLayout", async () => {
  const { ref } = await import("vue");
  return { PHONE_QUERY: "(max-width: 599px)", usePhoneLayout: () => ref(width.phone) };
});

import PgMenu from "./PgMenu.vue";
import { renderBase } from "./testing";
import type { PgMenuEntry } from "./menu";

const items: PgMenuEntry[] = [
  { key: "copy", label: "复制访问地址" },
  { separator: true },
  { key: "restart", label: "重启" },
  { separator: true },
  { key: "remove", label: "删除…", danger: true },
];
const trigger = { trigger: ({ props: bind }: { props: Record<string, unknown> }) => h("button", { type: "button", ...bind }, "更多") };
const render = async (props: Record<string, unknown>) => (await renderBase(PgMenu as Component, { items, open: true, ...props }, trigger)).body;

beforeEach(() => { width.phone = true; });

// The menus of the Web services panel on a phone (ui-details 66).
describe("a menu that rises from the bottom", () => {
  it("does so on a phone: over a dimmed page, with what it is about, its rows, and 取消 at the foot", async () => {
    const body = await render({ sheet: "扩线原料", cancelLabel: "取消" });
    expect(body).toContain('class="pg-menu-mask"');
    expect(body).toMatch(/class="[^"]*is-sheet[^"]*"/);
    expect(body).toContain('class="pg-menu__grip"');
    expect(body).toMatch(/class="pg-menu__title"[^>]*>扩线原料</);
    expect(body.match(/data-pg-menu-row/g)).toHaveLength(3);
    // 取消 is no row of the arrows' own, and comes after the last one.
    expect(body).toMatch(/删除…[\s\S]*<button[^>]*class="pg-menu__cancel"[^>]*>取消<\/button>/);
    expect(body).not.toMatch(/class="pg-menu__cancel"[^>]*data-pg-menu-row/);
  });

  it("stays put against its trigger wider than a phone, or when it does not ask for it", async () => {
    width.phone = false;
    const wide = await render({ sheet: "扩线原料", cancelLabel: "取消" });
    expect(wide).not.toContain("is-sheet"); expect(wide).not.toContain("pg-menu-mask"); expect(wide).not.toContain("pg-menu__cancel");
    width.phone = true;
    const plain = await render({});
    expect(plain).not.toContain("is-sheet"); expect(plain).not.toContain("pg-menu__grip");
  });
});

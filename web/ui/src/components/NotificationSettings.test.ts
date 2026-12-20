import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { installElementPlus } from "@/elementPlus";
import { openingTags, tidy } from "@/components/base/testing";
import { DEFAULT_PREFS, notifyPermission, notifyPrefs, type NotifyPermission } from "@/agent/notifications";
import NotificationSettings from "./NotificationSettings.vue";
import { installApp, keepInstallOffer } from "@/agent/appInstall";
import { attr, textOf } from "./markupTesting";

beforeEach(() => { setLocale("zh-CN"); });
afterEach(() => { notifyPrefs.value = { ...DEFAULT_PREFS, kinds: { ...DEFAULT_PREFS.kinds } }; notifyPermission.value = "default"; });

async function render(permission: NotifyPermission, on: boolean, props: { bare?: boolean } = {}) {
  notifyPermission.value = permission;
  notifyPrefs.value = { on, kinds: { ...DEFAULT_PREFS.kinds } };
  const app = createSSRApp({ render: () => h(NotificationSettings, props) }).use(i18n);
  installElementPlus(app);
  return tidy(await renderToString(app));
}

describe("the 通知 group of the preferences", () => {
  // Board 42: the title, the one switch, a hairline, then the four things a
  // notification can be for — the first three ticked, the last one not.
  it("is one switch, labelled, a hairline, then the board's four kinds", async () => {
    const html = await render("granted", true);
    expect(html).toContain(">通知</h2>");
    expect(textOf(html)).toContain("系统通知 标签页不在眼前时，用系统通知告诉你");
    const master = openingTags(html, "input").find((tag) => attr(tag, "role") === "switch");
    expect(attr(master, "aria-label")).toBe("系统通知");
    expect(attr(master, "aria-checked")).toBe("true");
    expect(openingTags(html, "hr")).toHaveLength(1);
    expect(html.indexOf("<hr")).toBeGreaterThan(html.indexOf('role="switch"'));
    expect(html.indexOf("<hr")).toBeLessThan(html.indexOf("<fieldset"));
    const kinds = textOf(html.slice(html.indexOf("<fieldset")));
    expect(kinds).toContain("等我确认或回答的时候");
    expect(kinds).toContain("跑完或者出错停下的时候 运行超过 30 秒才发");
    expect(kinds).toContain("群里有人 @ 我的时候");
    expect(kinds).toContain("后台任务跑完的时候");
    expect(kinds.indexOf("等我确认")).toBeLessThan(kinds.indexOf("跑完或者"));
    expect(kinds.indexOf("跑完或者")).toBeLessThan(kinds.indexOf("群里有人"));
    expect(kinds.indexOf("群里有人")).toBeLessThan(kinds.indexOf("后台任务"));
    const boxes = openingTags(html, "input").filter((tag) => attr(tag, "type") === "checkbox" && attr(tag, "role") !== "switch");
    expect(boxes).toHaveLength(4);
    // Ticked as the defaults say: everything but the background tasks.
    expect(boxes.map((tag) => /\schecked/.test(tag))).toEqual([true, true, true, false]);
    expect(html).not.toContain("fieldset disabled");
  });

  it("asks nothing of the kinds while off", async () => {
    const html = await render("default", false);
    expect(openingTags(html, "fieldset")[0]).toContain("disabled");
  });

  it("greys the switch out when the browser said no, and says where to change it", async () => {
    const html = await render("denied", true);
    expect(textOf(html)).toContain("浏览器现在不允许");
    expect(textOf(html)).toContain("点地址栏左边的图标，把“通知”改成“允许”，再回来点重试。");
    expect(html).toMatch(/is-disabled/);
    expect(textOf(html)).toContain("重试");
  });

  // The account menu opens the same group in a dialog, which frames and names it.
  it("drops its own title and frame inside a dialog, and keeps its name for a screen reader", async () => {
    const framed = await render("granted", true), bare = await render("granted", true, { bare: true });
    const section = (html: string) => openingTags(html, "section")[0]!;
    expect(attr(section(framed), "aria-label")).toBe("通知");
    expect(attr(section(bare), "aria-label")).toBe("通知");
    expect(framed).toContain("</h2>");
    expect(bare).not.toContain("</h2>");
    expect(attr(section(bare), "class")).toContain("is-bare");
    expect(attr(section(framed), "class")).not.toContain("is-bare");
    // Everything else is the same group.
    expect(textOf(bare)).toContain("系统通知 标签页不在眼前时，用系统通知告诉你");
    expect(textOf(bare)).toContain("后台任务跑完的时候");
  });

  it("says when the browser has no notifications at all", async () => {
    const html = await render("unsupported", false);
    expect(textOf(html)).toContain("这个浏览器不支持系统通知。");
  });
});

describe("the way onto the home screen (parity list #2)", () => {
  it("is offered under the kinds when the browser hands its offer over, and not otherwise", async () => {
    expect(await render("granted", true)).not.toContain("notify-install");
    keepInstallOffer(Object.assign(new Event("beforeinstallprompt"), { prompt: async () => {}, userChoice: Promise.resolve({ outcome: "dismissed" as const }) }));
    try {
      const html = await render("granted", true);
      expect(textOf(html.slice(html.indexOf('data-testid="notify-install"')).replace(/^[^>]*>/, ""))).toBe("装到主屏幕 像一个应用那样打开 Pogo，有自己的窗口和图标。 安装");
      expect(openingTags(html, "hr")).toHaveLength(2);
      expect(html.indexOf('data-testid="notify-install"')).toBeGreaterThan(html.indexOf("</fieldset>"));
      // "安装" is all the button says: the row's name and sentence are its description.
      const button = openingTags(html, "button").find((tag) => attr(tag, "data-testid") === "notify-install-button");
      const described = (attr(button, "aria-describedby") ?? "").split(" ").map((id) => new RegExp(`id="${id}"[^>]*>([^<]*)<`).exec(html)?.[1]);
      expect(described).toEqual(["装到主屏幕", "像一个应用那样打开 Pogo，有自己的窗口和图标。"]);
    } finally {
      await installApp(); // the offer is used up: the next render has none
    }
    expect(await render("granted", true)).not.toContain("notify-install");
  });
});

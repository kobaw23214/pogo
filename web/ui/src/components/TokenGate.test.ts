import { beforeEach, describe, expect, it, vi } from "vitest";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import { attr, renderWithWords, textOf } from "./markupTesting";

// What the page knows about its own sign-in, set per case: the key it started
// with, whether that came from the link, and whether the server had accepted
// the sign-in before refusing it.
const page = vi.hoisted(() => ({ token: "", tokenFromLink: false, signedIn: false }));
vi.mock("@/api/client", () => ({
  get token() { return page.token; },
  get tokenFromLink() { return page.tokenFromLink; },
  wasSignedIn: () => page.signedIn,
  setToken: vi.fn(),
  api: { verifyAccessKey: vi.fn(), login: vi.fn(), logout: vi.fn() },
}));
import TokenGate from "./TokenGate.vue";

beforeEach(() => { setLocale("zh-CN"); Object.assign(page, { token: "", tokenFromLink: false, signedIn: false }); });

const gate = (props: Record<string, unknown> = {}) => renderWithWords(TokenGate, props);
const buttons = (html: string) => [...html.matchAll(/<button[^>]*>([\s\S]*?)<\/button>/g)].map((match) => textOf(match[1]!));
const alertText = (html: string) => textOf(/<p[^>]*role="alert"[^>]*>([\s\S]*?)<\/p>/.exec(html)?.[1] ?? "");

describe("arriving at the workbench without a key", () => {
  it("asks for one thing and says where it comes from", async () => {
    const html = await gate();
    expect(html).toContain(">回到你的工作空间</h1>");
    expect(textOf(html)).toContain("使用工作空间访问密钥继续。");
    expect(openingTags(html, "input")).toHaveLength(1);
    expect(html).toContain(">访问密钥</label>");
    expect(textOf(html)).toContain("密钥由管理员发给你。");
    expect(alertText(html)).toBe("");
    expect(buttons(html)).toEqual(["显示", "进入工作空间"]);
  });

  it("is a dialog named by its title, with a form that submits", async () => {
    const html = await gate();
    const dialog = openingTags(html, "dialog")[0];
    expect(attr(dialog, "aria-labelledby")).toBe("token-gate-title");
    expect(dialog).not.toContain("is-again");
    expect(html).toContain('<h1 id="token-gate-title">');
    expect(openingTags(html, "form")[0]).toContain("novalidate");
    expect(openingTags(html, "button").filter((tag) => attr(tag, "type") === "submit")).toHaveLength(1);
  });

  it("offers no second way in when the deployment has no accounts", async () => {
    expect(await gate()).not.toContain('role="radiogroup"');
  });

  it("offers the account and password beside the key where accounts exist, the key first", async () => {
    const html = await gate({ password: true });
    const group = openingTags(html, "div").find((tag) => tag.includes('role="radiogroup"'))!;
    expect(attr(group, "aria-label")).toBe("登录方式");
    const radios = openingTags(html, "button").filter((tag) => tag.includes('role="radio"'));
    expect(radios.map((tag) => attr(tag, "aria-checked"))).toEqual(["true", "false"]);
    expect(buttons(html).slice(0, 2)).toEqual(["访问密钥", "账号密码"]);
    expect(html).toContain(">访问密钥</label>");
  });

  it("greets a visitor to a published Agent in that page's own words", async () => {
    const html = await gate({ published: true });
    expect(html).toContain(">登录后开始对话</h1>");
    expect(textOf(html)).toContain("使用你的 Pogo 账号或访问密钥继续。");
  });
});

describe("arriving with a key the server would not take", () => {
  it("says the link's key has stopped working", async () => {
    Object.assign(page, { token: "old", tokenFromLink: true });
    const html = await gate({ rejected: true });
    expect(alertText(html)).toBe("链接里的密钥已经失效。输入新的密钥，或者请管理员重新发一个链接。");
    const input = openingTags(html, "input")[0];
    expect(attr(input, "aria-invalid")).toBe("true");
    expect(attr(input, "aria-describedby")).toBe("token-gate-problem");
    // Still the arriving card: the page behind it never worked.
    expect(html).toContain(">回到你的工作空间</h1>");
  });

  it("says so of a key the tab had kept, too", async () => {
    Object.assign(page, { token: "old", tokenFromLink: false });
    expect(alertText(await gate({ rejected: true }))).toBe("之前用的密钥已经失效。输入新的密钥，或者请管理员重新发一个。");
  });

  it("blames no key when none was presented: not signed in is not an error", async () => {
    const html = await gate({ rejected: true, password: true });
    expect(alertText(html)).toBe("");
    expect(attr(openingTags(html, "input")[0], "aria-invalid")).toBeUndefined();
  });
});

describe("a sign-in that stops working halfway through", () => {
  beforeEach(() => { Object.assign(page, { token: "k", signedIn: true }); });

  it("asks for the key again in a dialog over the page, and says nothing is lost", async () => {
    const html = await gate({ rejected: true });
    const dialog = openingTags(html, "dialog")[0];
    expect(dialog).toContain("is-again");
    expect(attr(dialog, "aria-describedby")).toBe("token-gate-lead");
    expect(html).toContain(">需要重新输入密钥</h1>");
    expect(textOf(html)).toContain("输入新的密钥就回到刚才的地方，没发出去的内容还在。");
  });

  it("offers to continue or to sign out, the way on last", async () => {
    const html = await gate({ rejected: true });
    expect(buttons(html)).toEqual(["显示", "退出登录", "继续"]);
    const submit = openingTags(html, "button").filter((tag) => attr(tag, "type") === "submit");
    expect(submit).toHaveLength(1);
    expect(submit[0]).toContain("pg-btn--solid");
  });

  it("names the one field on the field itself, and writes no line until a refusal", async () => {
    const html = await gate({ rejected: true });
    expect(openingTags(html, "label")).toEqual([]);
    const input = openingTags(html, "input")[0];
    expect(attr(input, "aria-label")).toBe("访问密钥");
    expect(attr(input, "placeholder")).toBe("访问密钥");
    expect(attr(input, "aria-invalid")).toBeUndefined();
    expect(textOf(html)).not.toContain("密钥由管理员发给你");
    expect(alertText(html)).toBe("");
  });

  it("asks for the account again when the page was signed in with one", async () => {
    Object.assign(page, { token: "" });
    const html = await gate({ rejected: true, password: true });
    expect(html).toContain(">需要重新登录</h1>");
    expect(textOf(html)).toContain("登录已经过期。");
    expect(openingTags(html, "input").map((tag) => attr(tag, "autocomplete"))).toEqual(["username", "current-password"]);
    const radios = openingTags(html, "button").filter((tag) => tag.includes('role="radio"'));
    expect(radios.map((tag) => attr(tag, "aria-checked"))).toEqual(["false", "true"]);
  });
});

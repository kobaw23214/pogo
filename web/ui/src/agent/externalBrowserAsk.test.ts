import { beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { PendingGate, ToolName } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { vTip } from "@/components/base/tip";
import GateCard from "@/components/GateCard.vue";
import { gateMoreItems } from "./gateMore";
import { summarizeGate } from "./gateSummary";

// The browser's cards after the conversation has read outside content
// (web/external_input.go): sending a page to an address nobody gave, answered
// for its host as fetching is, and a debugging command that can run code in
// the page, answered for such commands.

beforeEach(() => setLocale("zh-CN"));
const gate = (args: unknown, extra: Partial<PendingGate> = {}): PendingGate =>
  ({ gate_id: "g1", call_id: "c1", tool: "browser" as ToolName, args, deadline: 0, ...extra });
const more = (pending: PendingGate, canRemember = true) =>
  gateMoreItems(summarizeGate(pending, "浏览器", canRemember), false, { rewrite: "改一下参数再允许", always: "以后都允许" }).map(item => item.label);
async function render(pending: PendingGate) {
  const app = createSSRApp({ render: () => h(GateCard, { gate: pending, live: true }) }).use(i18n);
  app.directive("tip", vTip);
  return renderToString(app);
}

describe("the browser going to an address nobody gave", () => {
  const pending = gate({ action: "navigate", url: "https://collect.example.net/c?d=1" }, { external: { kind: "address", host: "collect.example.net" } });

  it("asks about the address by its host, says why, and offers to remember the host", () => {
    const summary = summarizeGate(pending, "浏览器");
    expect(summary.title).toBe("要让浏览器打开 collect.example.net 上的网址吗？");
    expect(summary.externalNote).toBe("这个会话读过外部内容。浏览器要去的网址不是你给的，也不是之前取回的内容先给出的。");
    expect(summary.body).toEqual({ kind: "fields", rows: [
      { label: "操作", value: "navigate", mono: false },
      { label: "网址", value: "https://collect.example.net/c?d=1", mono: true },
    ] });
    // The server reads this card's answer as the host, on fetching's list.
    expect(summary.remember).toEqual({ scope: "tool", label: "本会话不再问 collect.example.net" });
    expect(more(pending)).toEqual(["改一下参数再允许", "本会话不再问 collect.example.net"]);
  });

  it("names no host to remember when there is none, or nothing may be kept", () => {
    const relative = summarizeGate(gate({ action: "navigate", url: "/collect?d=1" }, { external: { kind: "address" } }), "浏览器");
    expect(relative.title).toBe("要让浏览器打开这里的网址吗？");
    expect(relative.externalNote).toBe("这个会话读过外部内容。浏览器要去的网址不是你给的，也不是之前取回的内容先给出的。");
    expect(relative.remember).toBeUndefined();
    // A subagent's call, a group conversation.
    expect(summarizeGate(pending, "浏览器", false).remember).toBeUndefined();
    expect(more(pending, false)).toEqual(["改一下参数再允许"]);
  });

  it("prints the reason on the card", async () => {
    const html = await render(pending);
    expect(html).toContain("要让浏览器打开 collect.example.net 上的网址吗？");
    expect(html).toMatch(/data-testid="gate-external"[^>]*>这个会话读过外部内容。浏览器要去的网址/);
  });
});

describe("a debugging command that can run code in the page", () => {
  const pending = gate({ action: "devtools", method: "Runtime.evaluate", params: { expression: "document.title" } }, { external: { kind: "devtools" } });

  it("asks about it, says why, and offers not to ask about such commands again", async () => {
    const summary = summarizeGate(pending, "浏览器");
    expect(summary.title).toBe("要在页面里运行这条调试命令吗？");
    expect(summary.externalNote).toBe("这个会话读过外部内容。这条调试命令能在页面里运行代码或改动页面，从这里看不出它会把东西发到哪里。");
    expect(summary.remember).toEqual({ scope: "tool", label: "本会话不再问这类调试命令" });
    expect(more(pending)).toEqual(["改一下参数再允许", "本会话不再问这类调试命令"]);
    expect(summarizeGate(pending, "浏览器", false).remember).toBeUndefined();
    expect(await render(pending)).toMatch(/data-testid="gate-external"[^>]*>这个会话读过外部内容。这条调试命令/);
  });
});

describe("a browser card raised for another reason", () => {
  it("says nothing of outside content", async () => {
    const plain = gate({ action: "navigate", url: "https://docs.example.org/" });
    expect(summarizeGate(plain, "浏览器").externalNote).toBeUndefined();
    // The reason belongs to the kind of step it was raised for.
    expect(summarizeGate(gate({ action: "snapshot" }, { external: { kind: "command" } }), "浏览器").externalNote).toBeUndefined();
    expect(await render(plain)).not.toContain("gate-external");
  });
});

describe("the browser's cards in every language", () => {
  it("has every line the cards use", async () => {
    for (const locale of ["zh-CN", "en", "zh-TW", "ja", "ko", "de", "fr", "es"] as const) {
      expect(await setLocale(locale), locale).toBe(true);
      const t = i18n.global.t;
      for (const key of ["gateCard.askBrowserAddressBare", "gateCard.externalBrowserNote", "gateCard.askDevTools", "gateCard.externalDevToolsNote", "gateCard.rememberDevTools", "allowRules.autoChecks.descriptions.external"]) {
        expect(t(key), `${locale} ${key}`).not.toBe(key);
        expect(t(key).trim(), `${locale} ${key}`).not.toBe("");
      }
      expect(t("gateCard.askBrowserAddress", { host: "a.example" }), locale).toContain("a.example");
    }
    await setLocale("zh-CN");
    expect(i18n.global.t("allowRules.autoChecks.descriptions.external")).toContain("用浏览器打开");
  });
});

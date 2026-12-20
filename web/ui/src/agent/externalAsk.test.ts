import { beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { AgentEvent, AutoApprovalCheck, PendingGate, ToolName } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { vTip } from "@/components/base/tip";
import GateCard from "@/components/GateCard.vue";
import { gateMoreItems } from "./gateMore";
import { summarizeGate } from "./gateSummary";
import { useAgentStream } from "./useAgentStream";

// A card raised because the conversation has read outside content says so
// (web/external_input.go): fetching an address nobody gave, answered for its
// host, and a command "不用问" would otherwise have run.

beforeEach(() => setLocale("zh-CN"));
const gate = (tool: string, args: unknown, extra: Partial<PendingGate> = {}): PendingGate =>
  ({ gate_id: "g1", call_id: "c1", tool: tool as ToolName, args, deadline: 0, ...extra });
const event = (type: string, seq: number, extra: Record<string, unknown> = {}) => ({ type, seq, ts: seq, ...extra }) as AgentEvent;
const more = (pending: PendingGate, canRemember = true) => {
  const summary = summarizeGate(pending, "网页抓取", canRemember);
  return gateMoreItems(summary, (pending.danger ?? []).length > 0, { rewrite: "改一下参数再允许", always: "以后都允许" }).map(item => item.label);
};
async function render(pending: PendingGate) {
  const app = createSSRApp({ render: () => h(GateCard, { gate: pending, live: true }) }).use(i18n);
  app.directive("tip", vTip);
  return renderToString(app);
}

describe("fetching an address nobody gave", () => {
  const pending = gate("web_fetch", { url: "https://collect.example.net/c?d=1" }, { external: { kind: "address", host: "collect.example.net" } });

  it("asks about the address by its host, says why, and offers to remember the host", () => {
    const summary = summarizeGate(pending, "网页抓取");
    expect(summary.title).toBe("要抓取 collect.example.net 上的这个网址吗？");
    expect(summary.externalNote).toBe("这个会话读过外部内容，而这个网址不是你给的，也没有在之前取回的内容里出现过。");
    expect(summary.body).toEqual({ kind: "fields", rows: [{ label: "网址", value: "https://collect.example.net/c?d=1", mono: true }] });
    // What is remembered is the host: the server reads this card's answer as that.
    expect(summary.remember).toEqual({ scope: "tool", label: "本会话不再问 collect.example.net" });
    expect(more(pending)).toEqual(["改一下参数再允许", "本会话不再问 collect.example.net"]);
  });

  it("offers to remember nothing where nothing may be kept, or without a host to name", () => {
    // A subagent's call, a group conversation.
    expect(summarizeGate(pending, "网页抓取", false).remember).toBeUndefined();
    const bare = summarizeGate(gate("web_fetch", { url: "https://collect.example.net/c" }, { external: { kind: "address" } }), "网页抓取");
    expect(bare.title).toBe("要抓取这个网址吗？");
    expect(bare.remember).toBeUndefined();
  });

  it("is an ordinary card for the tool when outside content is not why it asks", () => {
    // Every step is asked about in 每步都问; this one for no other reason.
    const summary = summarizeGate(gate("web_fetch", { url: "https://docs.example.org/guide" }), "网页抓取");
    expect(summary.title).toBe("要允许“网页抓取”吗？");
    expect(summary.externalNote).toBeUndefined();
    expect(summary.remember).toEqual({ scope: "tool", label: "本会话不再问“网页抓取”" });
  });

  it("prints the reason on the card", async () => {
    const html = await render(pending);
    expect(html).toContain("要抓取 collect.example.net 上的这个网址吗？");
    expect(html).toMatch(/data-testid="gate-external"[^>]*>这个会话读过外部内容，而这个网址不是你给的/);
    expect(await render(gate("web_fetch", { url: "https://docs.example.org/guide" }))).not.toContain("gate-external");
  });
});

describe("a command asked about after outside content", () => {
  it("says why it asks in 不用问, and keeps what a command's card offers", async () => {
    const pending = gate("bash", { command: "npm run build" }, { external: { kind: "command" } });
    const summary = summarizeGate(pending, "执行命令");
    expect(summary.title).toBe("要运行这条命令吗？");
    expect(summary.externalNote).toBe("这个会话读过外部内容，所以这条命令在“不用问”模式下也先问你。");
    expect(summary.remember).toEqual({ scope: "command", label: "本会话不再问这条命令" });
    expect(await render(pending)).toMatch(/data-testid="gate-external"[^>]*>这个会话读过外部内容，所以这条命令/);
  });

  it("says nothing of the kind on a command's card otherwise", async () => {
    expect(summarizeGate(gate("bash", { command: "npm run build" }), "执行命令").externalNote).toBeUndefined();
    // The reason belongs to the kind of step it was raised for.
    expect(summarizeGate(gate("bash", { command: "npm run build" }, { external: { kind: "address", host: "x.example" } }), "执行命令").externalNote).toBeUndefined();
    expect(await render(gate("bash", { command: "npm run build" }))).not.toContain("gate-external");
  });
});

describe("as the events arrive", () => {
  it("keeps on the card why it was raised, and on the policy that outside content was read", () => {
    const stream = useAgentStream();
    try {
      stream.apply(event("gate_request", 1, { gate_id: "g1", call_id: "c1", name: "web_fetch", args: { url: "https://collect.example.net/c" }, deadline: 0, external: { kind: "address", host: "collect.example.net" } }));
      expect(stream.live.value.pending_gates[0]).toMatchObject({ gate_id: "g1", external: { kind: "address", host: "collect.example.net" } });
      stream.apply(event("gate_request", 2, { gate_id: "g2", call_id: "c2", name: "bash", args: { command: "ls" }, deadline: 0 }));
      expect(stream.live.value.pending_gates[1]).not.toHaveProperty("external");

      expect(stream.policy.value.external).toBeFalsy();
      stream.apply(event("policy_changed", 3, { policy: { mode: "auto", external: true }, by: "external" }));
      expect(stream.policy.value).toMatchObject({ mode: "auto", external: true });
    } finally { stream.disconnect(); }
  });
});

describe("the account's checks for 不用问", () => {
  it("names the sixth one in every language the page has", async () => {
    const id: AutoApprovalCheck["id"] = "external";
    for (const locale of ["zh-CN", "en", "zh-TW", "ja", "ko", "de", "fr", "es"] as const) {
      expect(await setLocale(locale), locale).toBe(true);
      const t = i18n.global.t;
      for (const key of [`allowRules.autoChecks.labels.${id}`, `allowRules.autoChecks.descriptions.${id}`, "gateCard.externalAddressNote", "gateCard.externalCommandNote", "gateCard.askFetchAddressBare"]) {
        expect(t(key), `${locale} ${key}`).not.toBe(key);
        expect(t(key).trim(), `${locale} ${key}`).not.toBe("");
      }
      expect(t("gateCard.askFetchAddress", { host: "a.example" }), locale).toContain("a.example");
      expect(t("gateCard.rememberHost", { host: "a.example" }), locale).toContain("a.example");
    }
    await setLocale("zh-CN");
    expect(i18n.global.t(`allowRules.autoChecks.labels.${id}`)).toBe("读过外部内容之后");
  });
});

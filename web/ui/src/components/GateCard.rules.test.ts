import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { PendingGate, ToolName } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { vTip } from "./base/tip";
import GateCard from "./GateCard.vue";
import { summarizeGate } from "@/agent/gateSummary";
import { gateMoreItems } from "@/agent/gateMore";

const gate = (args: unknown, extra: Partial<PendingGate> = {}): PendingGate =>
  ({ gate_id: "g1", call_id: "c1", tool: "bash" as ToolName, args, deadline: Date.now() + 60_000, ...extra });
async function render(pending: PendingGate, props: Record<string, unknown> = {}) {
  setLocale("zh-CN");
  const app = createSSRApp({ render: () => h(GateCard, { gate: pending, live: true, ...props }) }).use(i18n);
  app.directive("tip", vTip);
  return renderToString(app);
}
const exact = { kind: "exact" as const, command: "go test ./...", label: "go test ./..." };
const prefix = { kind: "prefix" as const, prefix: ["go", "test"], label: "go test" };

// What "更多" holds: the rows of the card's menu (ux-decisions-20261114 #1, #2).
const more = (pending: PendingGate, canRemember = true) => {
  setLocale("zh-CN");
  const summary = summarizeGate(pending, "bash", canRemember);
  return gateMoreItems(summary, (pending.danger ?? []).length > 0, { rewrite: "改一下再运行", always: "以后都允许" }).map(item => [item.label, item.description ?? ""].filter(Boolean).join(" · "));
};

describe("the confirmation card and allow rules", () => {
  it("shows no countdown where the card waits for its person, and one where a run nobody is in will refuse it", async () => {
    // A conversation someone is in sends no deadline: the card waits until they answer.
    const waiting = await render(gate({ command: "go test ./..." }, { deadline: 0 }));
    expect(waiting).not.toContain("gate-clock");
    expect(waiting).not.toContain("NaN");
    // A scheduled task's card still has its five minutes.
    expect(await render(gate({ command: "go test ./..." }))).toContain("gate-clock");
  });

  it("has two answers and 更多; 以后都允许 is in the menu, one row per rule, after 本会话不再问", async () => {
    const html = await render(gate({ command: "go test ./..." }, { rule_options: [exact, prefix] }));
    // Nothing that remembers sits beside 允许 on the card itself.
    expect(html).not.toContain("本会话不再问这条命令");
    expect(html).not.toContain("以后都允许");
    expect(html).toMatch(/aria-haspopup="menu"[^>]*data-gate-more|data-gate-more[^>]*aria-haspopup="menu"/);
    expect(more(gate({ command: "go test ./..." }, { rule_options: [exact, prefix] }))).toEqual(["改一下再运行", "本会话不再问这条命令", "以后都允许 · 这条命令", "以后都允许 · 所有 go test … 命令"]);
  });

  it("offers nothing for good without a rule to save, on a risky command, or for someone who cannot decide", () => {
    expect(more(gate({ command: "go test ./..." }))).toEqual(["改一下再运行", "本会话不再问这条命令"]);
    // A risky command: changing it is all there is.
    expect(more(gate({ command: "rm -rf build" }, { rule_options: [exact], danger: ["rm -rf"] }))).toEqual(["改一下再运行"]);
    expect(more(gate({ command: "go test ./..." }, { rule_options: [exact] }), false)).toEqual(["改一下再运行"]);
  });

  it("shows why the model asks to leave the boundary, and offers to remember nothing", async () => {
    const html = await render(gate({ command: "ls ../", escalate: "需要看同一账号下的其他项目" }));
    expect(html).toContain("要在这个会话的边界之外运行吗？");
    expect(html).toContain("理由：需要看同一账号下的其他项目");
    expect(html).not.toContain("本会话不再问这条命令");
    expect(html).not.toContain("以后都允许");
    expect(more(gate({ command: "ls ../", escalate: "需要看同一账号下的其他项目" })).filter(row => /不再问|以后都允许/.test(row))).toEqual([]);
  });

  // The rows with "总是拒绝" too, as the card builds them; canDeny apart from canRemember.
  const all = (pending: PendingGate, canRemember = true, canDeny = canRemember) => {
    setLocale("zh-CN");
    const summary = summarizeGate(pending, "bash", canRemember, "", canDeny);
    return gateMoreItems(summary, (pending.danger ?? []).length > 0, { rewrite: "改一下再运行", always: "以后都允许", never: "总是拒绝" }).map(item => [item.label, item.description ?? ""].filter(Boolean).join(" · "));
  };
  const denyPush = [
    { kind: "exact" as const, command: "git push origin main", effect: "deny" as const, label: "git push origin main" },
    { kind: "prefix" as const, prefix: ["git", "push"], effect: "deny" as const, label: "git push" },
  ];

  it("offers 总是拒绝 after 以后都允许, in the same words, for a risky command and a subagent's too, not in a group", () => {
    const push = gate({ command: "git push origin main" }, { rule_options: [{ kind: "exact", command: "git push origin main", label: "git push origin main" }], deny_options: denyPush });
    expect(all(push)).toEqual(["改一下再运行", "本会话不再问这条命令", "以后都允许 · 这条命令", "总是拒绝 · 这条命令", "总是拒绝 · 所有 git push … 命令"]);
    // A risky command: nothing that allows for good, and denying it for good.
    expect(all(gate({ command: "git push --force" }, { danger: ["git push --force"], deny_options: [denyPush[1]!] }))).toEqual(["改一下再运行", "总是拒绝 · 所有 git push … 命令"]);
    // A subagent's call may not be allowed for good, and may be denied.
    expect(all(gate({ command: "git push" }, { origin: "helper", deny_options: [denyPush[1]!] }), false, true)).toEqual(["改一下再运行", "总是拒绝 · 所有 git push … 命令"]);
    // A group conversation keeps no rule at all.
    expect(all(gate({ command: "git push" }, { deny_options: [denyPush[1]!] }), false, false)).toEqual(["改一下再运行"]);
    // The rule the card sends back is the deny rule as offered.
    expect(summarizeGate(push, "bash").denies?.[1]?.rule).toEqual({ kind: "prefix", prefix: ["git", "push"], effect: "deny" });
  });

  it("says which 总是先问 rule raised the card, and offers nothing that would not stop it asking", async () => {
    const asked = gate({ command: "npm publish --dry-run" }, {
      ask_rule: "npm publish",
      rule_options: [{ kind: "exact", command: "npm publish --dry-run", label: "npm publish --dry-run" }],
      deny_options: [{ kind: "prefix", prefix: ["npm", "publish"], effect: "deny", label: "npm publish" }],
    });
    const html = await render(asked);
    expect(html).toContain("这一步要先问你，因为你存了“总是先问”：所有 npm publish … 命令");
    // Read out with the card, as its description.
    expect(html).toMatch(/aria-describedby="([^"]+)-ask"/);
    expect(all(asked)).toEqual(["改一下再运行", "总是拒绝 · 所有 npm publish … 命令"]);
    // An exact rule is the command itself.
    expect(await render(gate({ command: "npm publish" }, { ask_rule: "npm publish" }))).toContain("因为你存了“总是先问”：npm publish</p>");
    // A card no rule raised says nothing of the kind.
    expect(await render(gate({ command: "npm publish" }))).not.toContain("总是先问");
  });

  it("says when the command sends something off this machine", async () => {
    const html = await render(gate({ command: "git push origin main" }, { outbound: ["git push"] }));
    expect(html).toContain("这条命令会把东西送出这台机器：git push");
  });
});

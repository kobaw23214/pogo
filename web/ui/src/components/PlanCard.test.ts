import { describe, expect, it } from "vitest";
import { computed, createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { PendingUserInput, PlanDecisionDetails, PolicyState } from "@/api/types";
import { approveAnswer, planPolicyKey, PLAN_TEXT } from "@/agent/planDecision";
import { i18n, setLocale } from "@/i18n";
import PlanCard from "./PlanCard.vue";
import PlanResult from "./tools/PlanResult.vue";

const option = (label: string) => ({ label, description: "" });
const request = (options = 3): PendingUserInput & { plan: { title?: string; plan: string } } => ({
  request_id: "r1", call_id: "c1", revision: 1, deadline: 0,
  questions: [{ id: "plan_decision", header: "计划", question: "【补测试入口】… 同意这份计划吗？", multi_select: false, options: Array.from({ length: options }, (_, i) => option(`o${i}`)) }],
  plan: { title: "补测试入口", plan: "## 步骤\n\n1. 读 `Makefile`\n2. 加 `test` 目标" },
});
async function card(props: Record<string, unknown> = {}, policy?: PolicyState) {
  setLocale("zh-CN");
  const app = createSSRApp({ render: () => h(PlanCard, { request: request(), ...props }) }).use(i18n);
  if (policy) app.provide(planPolicyKey, computed(() => policy));
  return renderToString(app);
}
const result = (details: PlanDecisionDetails) => { setLocale("zh-CN"); return renderToString(createSSRApp({ render: () => h(PlanResult, { details }) }).use(i18n)); };

describe("a plan waiting for a decision", () => {
  it("shows the plan as it was written, not the host's one-line question", async () => {
    const html = await card();
    expect(html).toContain('data-testid="plan-card"');
    expect(html).toContain("补测试入口");
    // Markdown, with the plan's "##" under the card's own name.
    expect(html).toMatch(/<h4[^>]*>步骤/);
    expect(html).toContain("<code>Makefile</code>");
    expect(html).not.toContain("同意这份计划吗");
    expect(html).toContain("同意之后才会动手。");
  });

  it("offers to approve, to ask for changes, and to decide later", async () => {
    const html = await card();
    expect(html).toMatch(/data-testid="plan-approve"[^>]*>[\s\S]*?同意[\s\S]*?<kbd/);
    expect(html).toContain("要求修改");
    expect(html).toContain("先不决定");
  });

  it("continues in the level the conversation was in before plan mode, unless only yes and no are offered", async () => {
    expect(await card({}, { mode: "plan" as never, plan_return: "strict" })).toContain("同意后：每步都问");
    expect(await card({}, { mode: "auto" })).toContain("同意后：不用问");
    expect(await card()).toContain("同意后：只问命令");
    const plain = await card({ request: request(2) }, { mode: "plan" as never, plan_return: "strict" });
    expect(plain).not.toContain("同意后：");
  });

  it("offers to edit the plan's text in place, and sends the edited version with the approval (parity 2.1)", async () => {
    const html = await card();
    expect(html).toMatch(/data-testid="plan-edit"[^>]*>[\s\S]*?编辑计划/);
    expect(html).toContain('aria-pressed="false"');
    expect(html).not.toContain('data-testid="plan-edited"');
    // The answer: the decision, and the text only when it differs.
    expect(approveAnswer("standard")).toEqual({ plan_decision: ["approve:standard"] });
    expect(approveAnswer(null, "  1. 只读 Makefile  ")).toEqual({ plan_decision: ["approve"], [PLAN_TEXT]: ["1. 只读 Makefile"] });
    expect(approveAnswer(null, "   ")).toEqual({ plan_decision: ["approve"] });
  });

  it("says in every language that a plan can be edited, and that it was", async () => {
    for (const locale of ["en", "zh-TW", "ja", "ko", "de", "fr", "es"] as const) {
      setLocale(locale);
      const html = await renderToString(createSSRApp({ render: () => h(PlanCard, { request: request() }) }).use(i18n));
      expect(html, locale).toContain('data-testid="plan-edit"');
      expect(html, locale).not.toContain("planCard.");
      const done = await renderToString(createSSRApp({ render: () => h(PlanResult, { details: { plan: "x", status: "approved", edited: true } }) }).use(i18n));
      expect(done, locale).toContain('data-testid="plan-result-edited"');
      expect(done, locale).not.toContain("planCard.");
    }
    setLocale("zh-CN");
  });

  it("shows what the server said when the decision could not be sent", async () => {
    expect(await card({ error: "这张卡已经过期" })).toMatch(/role="alert"[^>]*>这张卡已经过期/);
  });
});

describe("a plan that was decided, in the work", () => {
  it("says it was approved and the level that follows", async () => {
    const html = await result({ plan: "## 步骤", title: "补测试入口", status: "approved", mode: "standard" });
    expect(html).toContain("已同意计划");
    expect(html).toContain("补测试入口");
    expect(html).toContain("之后：只问命令");
    expect(html).toContain("查看计划");
    // Folded until asked for.
    expect(html).not.toContain("步骤");
  });

  it("says an approved plan was the person's edited version", async () => {
    const html = await result({ title: "补测试入口", plan: "1. 只读 Makefile", status: "approved", mode: "standard", edited: true });
    expect(html).toMatch(/data-testid="plan-result-edited"[^>]*>你改过</);
    expect(await result({ plan: "x", status: "approved" })).not.toContain("plan-result-edited");
    // A plan sent back is not "edited": the person's words are its feedback.
    expect(await result({ plan: "x", status: "rejected", feedback: "先别动", edited: true })).not.toContain("plan-result-edited");
  });

  it("says it was not approved, with what was written back", async () => {
    const html = await result({ plan: "## 步骤", status: "rejected", feedback: "先别动 README" });
    expect(html).toContain("没有同意计划");
    expect(html).toContain("你的意见：先别动 README");
    expect(html).not.toContain("之后：");
  });

  it("says a plan was put aside in the words of the button, and keeps the plan one click away", async () => {
    const html = await result({ plan: "## 步骤", title: "补测试入口", status: "undecided" });
    expect(html).toContain('data-status="undecided"');
    expect(html).toContain("先不决定");
    expect(html).toContain("补测试入口");
    expect(html).toContain("查看计划");
    expect(html).not.toContain("没有同意计划");
    expect(html).not.toContain("已同意计划");
    expect(html).not.toContain("你的意见");
  });
});

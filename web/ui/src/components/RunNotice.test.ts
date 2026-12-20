import { describe, expect, it } from "vitest";
import { computed, createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import RunNotice from "./RunNotice.vue";
import type { RunOutcome } from "@/agent/runOutcome";
import { runActionsKey } from "@/agent/runActions";

setLocale("zh-CN");
const render = (outcome: RunOutcome, extra: Record<string, unknown> = {}) =>
  renderToString(createSSRApp({ render: () => h(RunNotice, { outcome, canAct: true, models: [{ id: "a" }, { id: "b" }], currentModel: "a", ...extra }) }).use(i18n));
const retry = { attempt: 2, max: 7, delayMs: 4000, reason: "503 upstream", kind: "status", status: 503, serverDelay: false, at: 0 };

describe("how a turn's run went, at the end of the turn", () => {
  it("is one line while a request is being made again, which attempt and how long, with Stop", async () => {
    const html = await render({ kind: "retrying", retry });
    expect(html).toContain("模型服务过载，正在重试");
    expect(html).toContain("第 2 次，共 7 次 · 4 秒后");
    expect(html).toContain(">停止<");
    // The provider's own words are not the sentence.
    expect(html).not.toContain("503 upstream");
  });

  it("is a card when the run did not finish: what happened, why, and that nothing is lost", async () => {
    const html = await render({ kind: "failed", reason: { key: "overloaded", attempts: 3 }, detail: "after 4 attempts: 503" });
    expect(html).toContain("这一轮没有完成");
    expect(html).toContain("模型服务繁忙，重试 3 次后仍未成功。你的消息和已经保存的结果都在。");
    expect(html).toMatch(/>重试</);
    expect(html).toContain("换个模型重试");
    expect(html).toContain("技术详情");
    // Behind the toggle until asked for.
    expect(html).not.toContain("after 4 attempts: 503</pre>");
  });

  it("explains a rejected computer command and offers a new instruction instead of replay or model settings", async () => {
    const outcome: RunOutcome = { kind: "failed", reason: { key: "computerDecision" }, detail: "computer_decision/validation" };
    const app = createSSRApp({ render: () => h(RunNotice, { outcome, canAct: true, modelSettings: true, models: [{ id: "a" }, { id: "b" }] }) }).use(i18n);
    app.provide(runActionsKey, { canAct: computed(() => true), models: computed(() => []),
      currentModel: computed(() => "a"), stop() {}, retryWith() {}, focusComposer() {} });
    const html = await renderToString(app);
    expect(html).toContain("下一步电脑操作未通过校验，未发送到电脑");
    expect(html).toContain("补充指令");
    expect(html).toContain("技术详情");
    expect(html).not.toMatch(/computer_decision\/validation|重试|模型设置|模型服务/);
    const unknown = await render({ kind: "failed", reason: { key: "computerUnknown" }, detail: "" });
    expect(unknown).toContain("上一步操作的结果尚未确认");
    expect(unknown).not.toMatch(/未发送|重试|模型设置|模型服务/);
  });

  it("distinguishes an unsent key from the effects of earlier actions", async () => {
    const html = await render({ kind: "failed", reason: { key: "computerKey" }, detail: "computer_decision/key_unavailable" });
    expect(html).toContain("最后一组按键不可用，未发送。之前的操作可能已经生效");
    expect(html).not.toMatch(/全部完成|重试|确认保存|key_unavailable/);
  });

  it("explains an incompatible vision model without leaking raw data or blindly retrying", async () => {
    const failure: RunOutcome = { kind: "failed", reason: { key: "computerModelSchema" }, detail: "sensitive provider error" };
    const html = await render(failure, { modelSettings: true });
    expect(html).toContain("所选模型不接受电脑工具的参数结构");
    expect(html).toContain("更换视觉模型。这一步未发送到电脑。");
    expect(html).toContain("去看模型设置");
    expect(html).not.toMatch(/连不上模型服务|重试|技术详情|sensitive provider error/);
    const viewer = await render(failure, { canAct: false });
    expect(viewer).toContain("更换视觉模型");
    expect(viewer).not.toContain("去看模型设置");
  });

  it("says plainly that the account is out of balance, and that a used-up limit lifts at its time", async () => {
    expect(await render({ kind: "failed", reason: { key: "balance" }, detail: "402 Payment Required: Insufficient Balance" })).toContain("模型服务的账户余额不足，充值后才能继续。");
    expect(await render({ kind: "failed", reason: { key: "usageLimit" }, detail: "" })).toContain("模型服务的用量额度用完了，服务商没有说什么时候恢复。");
    const at = new Date(2026, 10, 16, 15, 45).getTime();
    expect(await render({ kind: "failed", reason: { key: "usageLimitUntil", params: { at } }, detail: "" })).toMatch(/模型服务的用量额度用完了，[^<]*15:45 恢复。/);
    expect(await render({ kind: "failed", reason: { key: "providerWait", params: { at } }, detail: "" })).toMatch(/模型服务要求等到 [^<]*15:45 才能重试。/);
  });

  it("names the limit a run reached", async () => {
    const html = await render({ kind: "failed", reason: { key: "limit", params: { limit: "turn_limit" } }, detail: "" });
    expect(html).toContain("达到轮数上限，已经停下。");
  });

  it("offers 立即重试 before 停止 while there is a wait left to end (board 17)", async () => {
    const html = await render({ kind: "retrying", retry });
    expect(html).toMatch(/<button type="button" class="link" data-testid="run-retry-now"[^>]*>立即重试<\/button>/);
    expect(html.indexOf(">立即重试<")).toBeLessThan(html.indexOf(">停止<"));
    // A retry that goes at once has no wait to end.
    const atOnce = await render({ kind: "retrying", retry: { ...retry, delayMs: 0 } });
    expect(atOnce).not.toContain('data-testid="run-retry-now"');
    expect(atOnce).toContain(">停止<");
    // A reader who cannot act here gets neither.
    const viewer = await render({ kind: "retrying", retry }, { canAct: false });
    expect(viewer).not.toContain('data-testid="run-retry-now"');
    expect(viewer).not.toContain(">停止<");
  });

  it("says the wait was ended as asked, in place of the countdown, and does not offer it again", async () => {
    const html = await render({ kind: "retrying", retry: { ...retry, delayMs: 0, skippedBy: "user" } });
    expect(html).toContain("第 2 次，共 7 次 · 按你的要求立即重试");
    expect(html).not.toContain('data-testid="run-retry-now"');
    expect(html).toContain(">停止<");
  });

  it("says when a used-up limit's conversation goes on by itself, with 取消 (core-finish 9ea4ad7b)", async () => {
    const at = new Date().setHours(15, 45, 0, 0);
    const usage = { kind: "failed" as const, reason: { key: "usageLimitUntil", params: { at } }, detail: "429 Usage limit reached" };
    const html = await render(usage, { resume: { at, kind: "usage" } });
    expect(html).toMatch(/data-testid="run-resume"[\s\S]*?额度用完，15:45 自动继续/);
    expect(html).toMatch(/aria-label="取消 15:45 的自动继续"[^>]*data-testid="run-resume-cancel"[^>]*>取消</);
    // Retrying now is still there.
    expect(html).toMatch(/data-testid="run-retry-button"[^>]*>[\s\S]*?重试/);
    // Another kind of wait: no "额度用完".
    expect(await render(usage, { resume: { at, kind: "wait" } })).toMatch(/data-testid="run-resume"[\s\S]*?<span class="resume-text"[^>]*>15:45 自动继续</);
    // A reader who cannot act sees when, and no 取消.
    const viewer = await render(usage, { resume: { at, kind: "usage" }, canAct: false });
    expect(viewer).toContain("额度用完，15:45 自动继续");
    expect(viewer).not.toContain("run-resume-cancel");
    // Nothing planned: no line.
    expect(await render(usage)).not.toContain('data-testid="run-resume"');
  });

  it("says when going on at the time failed, with the server's words behind the details", async () => {
    const html = await render({ kind: "failed", reason: { key: "usageLimit" }, detail: "" }, { resumeFailed: "the conversation is busy" });
    expect(html).toMatch(/data-testid="run-resume-failed"[\s\S]*?到点没能自动继续/);
    expect(html).toContain("技术详情");
    expect(html).not.toContain("the conversation is busy</pre>");
  });

  it("goes on from a step that was waiting for a confirmation: 继续, not 重试 (the same action)", async () => {
    // The button's own words, up to its end.
    const button = (html: string) => (html.match(/data-testid="run-retry-button"[^>]*>((?:(?!<\/button>)[\s\S])*)<\/button>/)?.[1] ?? "").replace(/<[^>]+>/g, "").trim();
    const html = await render({ kind: "failed", reason: { key: "unconfirmed" }, detail: "" });
    expect(html).toContain("这一步没有确认，已停下");
    expect(button(html)).toBe("继续");
    expect(button(await render({ kind: "failed", reason: { key: "busy" }, detail: "" }))).toBe("重试");
  });

  it("has the words in every language", async () => {
    for (const locale of ["en", "zh-TW", "ja", "ko", "de", "fr", "es"] as const) {
      setLocale(locale);
      const waiting = await render({ kind: "retrying", retry });
      const skipped = await render({ kind: "retrying", retry: { ...retry, delayMs: 0, skippedBy: "user" } });
      expect(waiting, locale).toContain('data-testid="run-retry-now"');
      expect(waiting, locale).not.toContain("runNotice.");
      expect(skipped, locale).not.toContain("runNotice.");
      expect(skipped, locale).not.toContain("按你的要求");
      // At a limit: the time it goes on, 取消, a failed resume, and 继续 for an unconfirmed step.
      const at = Date.now() + 3_600_000;
      const limited = await render({ kind: "failed", reason: { key: "usageLimitUntil", params: { at } }, detail: "x" }, { resume: { at, kind: "usage" } });
      const other = await render({ kind: "failed", reason: { key: "providerWait", params: { at } }, detail: "x" }, { resume: { at, kind: "wait" } });
      const failedResume = await render({ kind: "failed", reason: { key: "usageLimit" }, detail: "" }, { resumeFailed: "busy" });
      const unconfirmed = await render({ kind: "failed", reason: { key: "unconfirmed" }, detail: "" });
      const unreachable = await render({ kind: "failed", reason: { key: "connect" }, detail: "" }, { modelSettings: true });
      const computer = await render({ kind: "failed", reason: { key: "computerDecision" }, detail: "" });
      for (const html of [limited, other, failedResume, unconfirmed, unreachable, computer]) expect(html, locale).not.toContain("runNotice.");
      expect(unreachable, locale).toContain('data-testid="run-model-settings"');
      expect(limited, locale).toContain('data-testid="run-resume-cancel"');
      expect(failedResume, locale).toContain('data-testid="run-resume-failed"');
    }
    setLocale("zh-CN");
  });

  it("gives an administrator the way to the model settings when the service could not be reached or refused the key (board 65)", async () => {
    const button = 'data-testid="run-model-settings"';
    for (const reason of [{ key: "connect", attempts: 2 }, { key: "transport" }, { key: "noResponse" }, { key: "serverError", params: { status: 401 } }, { key: "serverError", params: { status: 404 } }]) {
      const html = await render({ kind: "failed", reason, detail: "dial tcp 10.20.0.5:8443: connect: connection refused" }, { modelSettings: true });
      expect(html, JSON.stringify(reason)).toContain(button);
      expect(html, JSON.stringify(reason)).toContain(">去看模型设置<");
      // Not for anyone else.
      expect(await render({ kind: "failed", reason, detail: "" }), JSON.stringify(reason)).not.toContain(button);
    }
    // Not where the settings are not the cause: a busy or broken service, a limit, the conversation itself.
    for (const reason of [{ key: "busy" }, { key: "overloaded" }, { key: "serverError", params: { status: 500 } }, { key: "balance" }, { key: "interrupted" }, { key: "contextOverflow" }]) {
      expect(await render({ kind: "failed", reason, detail: "" }, { modelSettings: true }), JSON.stringify(reason)).not.toContain(button);
    }
    // An administrator who cannot send here still gets the way to the settings.
    expect(await render({ kind: "failed", reason: { key: "connect" }, detail: "" }, { modelSettings: true, canAct: false })).toContain(button);
  });

  it("offers no action to a reader who cannot act here", async () => {
    const html = await render({ kind: "failed", reason: { key: "emptyReply" }, detail: "" }, { canAct: false });
    expect(html).toContain("模型两次都没有给出回答。");
    expect(html).not.toContain("换个模型重试");
    expect(html).not.toContain('data-testid="run-retry-button"');
  });

  it("says 'stopped' when someone stopped it, with Continue as a button at the end of the line", async () => {
    const html = await render({ kind: "stopped" });
    expect(html).toContain(">已停止<");
    expect(html).toMatch(/data-testid="run-continue"[^>]*>[\s\S]*?继续/);
    expect(html).toContain("stop-mark");
  });

  it("says which step a stopped run was on, when it had taken any", async () => {
    expect(await render({ kind: "stopped" }, { step: 4 })).toContain("已停止，停在第 4 步");
    expect(await render({ kind: "stopped" }, { step: undefined })).not.toContain("停在第");
  });

  it("says the restart stopped it, not the person, when the server stopped under the run — and Continue goes on", async () => {
    const html = await render({ kind: "stopped", byRestart: true }, { step: 3 });
    expect(html).toContain("服务重启打断了这次运行，停在第 3 步");
    expect(html).not.toContain("已停止");
    expect(html).toMatch(/data-testid="run-continue"[^>]*>[\s\S]*?继续/);
    expect(await render({ kind: "stopped", byRestart: true })).toContain(">服务重启打断了这次运行<");
  });

  it("leaves a stopped run without its button for a reader who cannot act", async () => {
    const html = await render({ kind: "stopped" }, { canAct: false, step: 2 });
    expect(html).toContain("已停止，停在第 2 步");
    expect(html).not.toContain("run-continue");
  });
});

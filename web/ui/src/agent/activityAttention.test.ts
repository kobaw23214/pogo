import { afterEach, describe, expect, it } from "vitest";
import { effectScope, nextTick, ref } from "vue";
import { setLocale } from "@/i18n";
import { createActivityAttention, formatActivityAttention, useActivityAttention, type ActivityAttentionInput } from "./activityAttention";

const pending = (extra: Partial<ActivityAttentionInput> = {}): ActivityAttentionInput => ({ sessionId: "s1", enabled: true, approvalIds: [], answerIds: [], ...extra });
setLocale("zh-CN");
afterEach(() => setLocale("zh-CN"));

describe("activity attention title", () => {
  it("counts unique pending requests and distinguishes approvals, answers and mixed attention", () => {
    expect(formatActivityAttention("pogo", pending({ approvalIds: ["g1", "g1", "", "  "] }))).toBe("(1) 等你确认 · pogo");
    expect(formatActivityAttention("pogo", pending({ answerIds: ["q1", "q2", "q1"] }))).toBe("(2) 等你回答 · pogo");
    expect(formatActivityAttention("pogo", pending({ approvalIds: ["g1", "g1"], answerIds: ["q1"] }))).toBe("(2) 有事等你 · pogo");
  });

  it("counts other things waiting on the user as needing them", () => {
    expect(formatActivityAttention("pogo", pending({ otherIds: ["a1:w3:needs_user:r1"] }))).toBe("(1) 有事等你 · pogo");
    expect(formatActivityAttention("pogo", pending({ approvalIds: ["g1"], otherIds: ["a1:w3:needs_user:r1", "a1:w3:needs_user:r1"] }))).toBe("(2) 有事等你 · pogo");
  });

  it("merges every caller on a target into one prefix, counting a request once", async () => {
    const target = { title: "pogo" };
    const view = ref(pending({ approvalIds: ["g1"] }));
    const assistant = ref(pending({ sessionId: "assistant", approvalIds: ["g1", "g2"], otherIds: ["a1:w3:needs_user:r1"] }));
    const first = effectScope(), second = effectScope();
    first.run(() => useActivityAttention(() => view.value, target));
    second.run(() => useActivityAttention(() => assistant.value, target));
    expect(target.title).toBe("(3) 有事等你 · pogo");
    assistant.value = { ...assistant.value, otherIds: [] }; await nextTick();
    // g1 is this conversation's; g2 only the assistant knows of, so it is
    // another conversation's: two conversations wait, which is the app's news.
    expect(target.title).toBe("(2) 有事等你 · pogo");
    first.stop();
    expect(target.title).toBe("(2) 等你确认 · pogo");
    target.title = "Other page · pogo";
    assistant.value = { ...assistant.value, approvalIds: ["g2"] }; await nextTick();
    expect(target.title).toBe("(1) 等你确认 · Other page");
    second.stop();
    expect(target.title).toBe("Other page · pogo");
    // A later caller starts afresh.
    const third = effectScope();
    third.run(() => useActivityAttention(() => pending({ answerIds: ["q1"] }), target));
    expect(target.title).toBe("(1) 等你回答 · Other page");
    third.stop();
    expect(target.title).toBe("Other page · pogo");
  });

  // Board 42, the tab's title: what the page is called when nothing waits, the
  // page by name for one kind of request, the app for anything more.
  it("names the page for one kind of request, and the app for several kinds or several conversations", () => {
    const page = "代码讲解 · pogo";
    expect(formatActivityAttention(page, pending())).toBe("代码讲解 · pogo");
    expect(formatActivityAttention(page, pending({ approvalIds: ["g1"] }))).toBe("(1) 等你确认 · 代码讲解");
    expect(formatActivityAttention(page, pending({ answerIds: ["q1"] }))).toBe("(1) 等你回答 · 代码讲解");
    expect(formatActivityAttention(page, pending({ approvalIds: ["g1"], answerIds: ["q1", "q2"] }))).toBe("(3) 有事等你 · pogo");
    // Three confirmations in three conversations are not this page's alone.
    expect(formatActivityAttention(page, pending({ approvalIds: ["g1", "g2", "g3"], conversations: 3 }))).toBe("(3) 有事等你 · pogo");
    expect(formatActivityAttention(page, pending({ approvalIds: ["g1", "g2"], conversations: 1 }))).toBe("(2) 等你确认 · 代码讲解");
    // A title that is the app's name alone, or not of that shape, is kept whole.
    expect(formatActivityAttention("pogo", pending({ approvalIds: ["g1"] }))).toBe("(1) 等你确认 · pogo");
    expect(formatActivityAttention("pogo · shared answer", pending({ answerIds: ["q1"] }))).toBe("(1) 等你回答 · pogo · shared answer");
  });

  it("counts another caller as another conversation only for what it alone reports", async () => {
    const target = { title: "代码讲解 · pogo" };
    const view = ref(pending({ approvalIds: ["g1"] }));
    const assistant = ref(pending({ sessionId: "assistant", approvalIds: ["g1"] }));
    const first = effectScope(), second = effectScope();
    first.run(() => useActivityAttention(() => view.value, target));
    second.run(() => useActivityAttention(() => assistant.value, target));
    // The same request seen twice is one request, here.
    expect(target.title).toBe("(1) 等你确认 · 代码讲解");
    assistant.value = { ...assistant.value, approvalIds: ["g1", "g2"] }; await nextTick();
    expect(target.title).toBe("(2) 有事等你 · pogo");
    assistant.value = { ...assistant.value, approvalIds: [] }; await nextTick();
    expect(target.title).toBe("(1) 等你确认 · 代码讲解");
    first.stop(); second.stop();
    expect(target.title).toBe("代码讲解 · pogo");
  });

  it("leaves titles untouched when disabled, unbound, or no longer waiting", () => {
    for (const input of [pending(), pending({ enabled: false, approvalIds: ["g1"] }), pending({ sessionId: undefined, answerIds: ["q1"] })]) {
      expect(formatActivityAttention("(1) 用户命名的标题", input)).toBe("(1) 用户命名的标题");
    }
  });

  it("recomputes on session changes and removes its own prefix when pending requests resolve", () => {
    const target = { title: "pogo" }, attention = createActivityAttention(target);
    attention.update(pending({ approvalIds: ["g1", "g2"] }));
    attention.refresh(); attention.refresh();
    expect(target.title).toBe("(2) 等你确认 · pogo");
    attention.update(pending({ sessionId: "s2", answerIds: ["q1"] }));
    expect(target.title).toBe("(1) 等你回答 · pogo");
    attention.update(pending({ sessionId: "s2" }));
    expect(target.title).toBe("pogo");
    attention.dispose();
  });

  it("preserves external title replacements and suffix edits rather than restoring an obsolete title", () => {
    const target = { title: "First · pogo" }, attention = createActivityAttention(target);
    attention.update(pending({ approvalIds: ["g1"] }));
    target.title = "Second · pogo";
    attention.refresh();
    expect(target.title).toBe("(1) 等你确认 · Second");
    // Someone else writes after ours: what follows our prefix is theirs, and
    // is kept as it is — never prefixed a second time.
    target.title += " *";
    attention.refresh();
    expect(target.title).toBe("(1) 等你确认 · Second *");
    attention.refresh();
    expect(target.title).toBe("(1) 等你确认 · Second *");
    attention.dispose();
    expect(target.title).toBe("Second *");
    attention.refresh();
    expect(target.title).toBe("Second *");
  });

  it("does not overwrite a route title set immediately before disposal", () => {
    const target = { title: "pogo" }, attention = createActivityAttention(target);
    attention.update(pending({ answerIds: ["q1"] }));
    target.title = "Shared report · pogo";
    attention.dispose();
    expect(target.title).toBe("Shared report · pogo");
  });

  it("tracks reactive pending facts and locale, then cleans up on scope disposal", async () => {
    const target = { title: "pogo" };
    const facts = ref(pending({ approvalIds: ["g1"] }));
    const scope = effectScope();
    scope.run(() => useActivityAttention(() => facts.value, target));
    expect(target.title).toBe("(1) 等你确认 · pogo");
    setLocale("en"); await nextTick();
    expect(target.title).toBe("(1) Confirm needed · pogo");
    facts.value.answerIds = [...facts.value.answerIds, "q1"]; await nextTick();
    expect(target.title).toBe("(2) Waiting for you · pogo");
    facts.value = pending({ sessionId: "s2" }); await nextTick();
    expect(target.title).toBe("pogo");
    facts.value.answerIds = [...facts.value.answerIds, "q2"]; await nextTick();
    expect(target.title).toBe("(1) Answer needed · pogo");
    scope.stop();
    expect(target.title).toBe("pogo");
  });
});

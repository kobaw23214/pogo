import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import {
  DEFAULT_PREFS, FINISHED_AFTER_MS, MERGE_WINDOW_MS, answerGist, approvalText, clip, conversationAddress, createNotifier, gateSubject, lastAnswerText, mentionNotice, mergedNotice, notifyAllowed,
  outcomeOf, readPrefs, runEndNotice, shouldOffer, taskRunNotice, tookWords, waitingNotice, type Notice, type NotifyPrefs, type RunEnd,
  answerTaskNotifyOffer, noteTaskCreated, notifyPermission, notifyPrefs, taskNotifyOffer, taskOfferShown,
} from "./notifications";
import { SUPPORTED_LOCALES } from "@/i18n";
import type { Message } from "@/api/types";

beforeEach(() => { setLocale("zh-CN"); });

const run = (extra: Partial<RunEnd> = {}): RunEnd => ({ sessionId: "s1", agentName: "代码讲解", title: "梳理登录模块", startedAt: 0, endedAt: 45_000, outcome: "done", ...extra });
const on: NotifyPrefs = { on: true, kinds: { ...DEFAULT_PREFS.kinds } };

describe("what a run's end says", () => {
  it("tells a finished run that took more than thirty seconds, while the tab is not in front", () => {
    const notice = runEndNotice(run({ detail: "改了 4 个文件，测试全部通过。", runId: "r1" }), false)!;
    expect(notice).toMatchObject({ key: "run:s1:r1", kind: "finished", title: "代码讲解 · 已完成", body: "梳理登录模块：改了 4 个文件，测试全部通过。", sessionId: "s1" });
  });

  it("says nothing of a run the user was still waiting for", () => {
    expect(runEndNotice(run({ endedAt: FINISHED_AFTER_MS }), false)).toBeNull();
    expect(runEndNotice(run({ endedAt: 12_000 }), false)).toBeNull();
  });

  it("says nothing while the user is looking", () => {
    expect(runEndNotice(run(), true)).toBeNull();
    expect(runEndNotice(run({ outcome: "failed" }), true)).toBeNull();
  });

  it("tells a run that stopped on an error however short it was, and never a run the user stopped", () => {
    expect(runEndNotice(run({ endedAt: 3_000, outcome: "failed", detail: "模型没有回应" }), false)).toMatchObject({ title: "代码讲解 · 出错停下了", body: "梳理登录模块：模型没有回应" });
    expect(runEndNotice(run({ outcome: "stopped" }), false)).toBeNull();
  });

  it("falls back to the conversation and how long it took, and keeps the body to two lines", () => {
    expect(runEndNotice(run(), false)!.body).toBe("梳理登录模块：用了 45 秒");
    expect(runEndNotice(run({ title: "" }), false)!.body).toBe("用了 45 秒");
    expect(runEndNotice(run({ outcome: "failed" }), false)!.body).toBe("梳理登录模块 没跑完");
    expect(runEndNotice(run({ outcome: "failed", title: " " }), false)!.body).toBe("没跑完");
    expect(clip("一".repeat(200))).toHaveLength(90);
    expect(clip("a\n\n b")).toBe("a b");
  });

  it("tells a run whose start the page never saw, however long it was", () => {
    expect(runEndNotice(run({ startedAt: undefined, endedAt: 5_000 }), false)).toMatchObject({ body: "梳理登录模块", key: "run:s1:5000" });
  });

  it("names what waits on the user", () => {
    expect(waitingNotice({ sessionId: "s1", agentName: "代码讲解", id: "g1", kind: "approval", detail: "要运行命令 npm test，允许吗？", title: "t" }, false)).toMatchObject({ title: "代码讲解 · 等你确认", body: "要运行命令 npm test，允许吗？", kind: "waiting" });
    expect(waitingNotice({ sessionId: "s1", agentName: "代码讲解", id: "q1", kind: "question", title: "梳理" }, false)!.title).toBe("代码讲解 · 等你回答");
    expect(waitingNotice({ sessionId: "s1", agentName: "a", id: "g", kind: "approval", title: "t" }, true)).toBeNull();
  });
});

describe("whether anything is sent", () => {
  it("needs the permission, the switch and the kind", () => {
    expect(notifyAllowed("finished", on, "granted")).toBe(true);
    expect(notifyAllowed("finished", on, "default")).toBe(false);
    expect(notifyAllowed("finished", on, "denied")).toBe(false);
    expect(notifyAllowed("finished", { ...on, on: false }, "granted")).toBe(false);
    expect(notifyAllowed("finished", { on: true, kinds: { ...on.kinds, finished: false } }, "granted")).toBe(false);
    expect(notifyAllowed("task", on, "granted")).toBe(false);
  });

  it("is off until turned on, and reads an old assistant switch as on", () => {
    const store = (values: Record<string, string>) => ({ getItem: (key: string) => values[key] ?? null, setItem: () => {} });
    expect(readPrefs(store({}))).toEqual(DEFAULT_PREFS);
    expect(readPrefs(store({ "pogo:assistant-notify": "1" })).on).toBe(true);
    expect(readPrefs(store({ "pogo:notify": JSON.stringify({ on: true, kinds: { finished: false } }) }))).toEqual({ on: true, kinds: { ...DEFAULT_PREFS.kinds, finished: false } });
    expect(readPrefs(store({ "pogo:notify": "{broken" }))).toEqual(DEFAULT_PREFS);
  });
});

describe("sending", () => {
  let now = 0;
  const timers: { at: number; run: () => void }[] = [];
  const notice = (key: string, sessionId = "s1", what = "已完成"): Notice => ({ key, kind: "finished", what, title: `代码讲解 · ${what}`, body: key, sessionId });
  function make(allowed = true) {
    const shown: { title: string; body: string; tag: string; sessionId: string }[] = [];
    const notifier = createNotifier({
      show: (n) => shown.push(n), now: () => now,
      later: (run, ms) => { const timer = { at: now + ms, run }; timers.push(timer); return timer; },
      cancel: (handle) => { const at = timers.indexOf(handle as never); if (at >= 0) timers.splice(at, 1); },
      allowed: () => allowed,
    });
    return { notifier, shown };
  }
  function advance(ms: number) {
    now += ms;
    const due = timers.filter((t) => t.at <= now);
    for (const timer of due) timers.splice(timers.indexOf(timer), 1);
    for (const timer of due) timer.run();
  }
  afterEach(() => { now = 0; timers.splice(0); });

  it("tells each thing once", () => {
    const { notifier, shown } = make();
    expect(notifier.push(notice("a"))).toBe(true);
    expect(notifier.push(notice("a"))).toBe(false);
    expect(shown).toHaveLength(1);
  });

  it("sends nothing when not allowed", () => {
    const { notifier, shown } = make(false);
    notifier.push(notice("a"));
    expect(shown).toHaveLength(0);
  });

  it("sends the first at once and merges what follows within ten seconds", () => {
    setLocale("zh-CN");
    const { notifier, shown } = make();
    notifier.push(notice("a", "s1"));
    expect(shown).toHaveLength(1);
    advance(2_000); notifier.push(notice("b", "s2"));
    advance(1_000); notifier.push(notice("c", "s3", "等你确认"));
    expect(shown).toHaveLength(1);
    advance(MERGE_WINDOW_MS);
    expect(shown).toHaveLength(2);
    expect(shown[1]).toMatchObject({ title: "2 个会话有新进展", body: "1 个已完成，1 个等你确认。", sessionId: "s3" });
    // After a quiet window, the next goes out at once again.
    advance(MERGE_WINDOW_MS + 1);
    notifier.push(notice("d"));
    expect(shown).toHaveLength(3);
    expect(shown[2]!.title).toBe("代码讲解 · 已完成");
  });

  it("sends one that arrived alone in the window by itself", () => {
    const { notifier, shown } = make();
    notifier.push(notice("a")); advance(1_000); notifier.push(notice("b"));
    advance(MERGE_WINDOW_MS);
    expect(shown.map((n) => n.body)).toEqual(["a", "b"]);
  });

  it("counts conversations in a merged one, in English with its plural", () => {
    setLocale("en");
    expect(mergedNotice([notice("a", "s1", "Done"), notice("b", "s2", "Done")])).toMatchObject({ title: "2 conversations have news", body: "2 Done." });
  });
});

// Board 42's rules table, fourth and fifth rows.
describe("a mention in a group conversation, and a background task's run", () => {
  it("a mention: the group and what happened, then who said what", () => {
    const n = mentionNotice({ sessionId: "r1", room: "产品周会", from: "bob", text: "@alice 周五前能给我吗？", line: "l7" }, false)!;
    expect(n).toMatchObject({ key: "mention:l7", kind: "mention", title: "产品周会 · 有人 @ 你", body: "bob：@alice 周五前能给我吗？", sessionId: "r1" });
    expect(mentionNotice({ sessionId: "r1", room: "", from: "bob", text: "", line: "l8" }, false)).toMatchObject({ title: "群聊 · 有人 @ 你", body: "bob" });
    expect(mentionNotice({ sessionId: "r1", room: "产品周会", from: "bob", text: "x", line: "l9" }, true)).toBeNull();
  });

  it("a background task: the Agent and how it ended, then the task and what it said", () => {
    const done = taskRunNotice({ sessionId: "s9", agentName: "代码讲解", task: "每天的行业简报", runId: "r9", outcome: "done", detail: "今天值得看的三条消息。" }, false)!;
    expect(done).toMatchObject({ key: "task:r9", kind: "task", title: "代码讲解 · 后台任务已完成", body: "每天的行业简报：今天值得看的三条消息。", sessionId: "s9" });
    expect(taskRunNotice({ sessionId: "s9", agentName: "代码讲解", task: "月度账单核对", runId: "r8", outcome: "failed", detail: "模型没有回应" }, false))
      .toMatchObject({ title: "代码讲解 · 后台任务没跑成", body: "月度账单核对：模型没有回应" });
    expect(taskRunNotice({ sessionId: "s9", agentName: "代码讲解", task: "每天的行业简报", runId: "r7", outcome: "done" }, false)!.body).toBe("每天的行业简报");
    expect(taskRunNotice({ sessionId: "s9", agentName: "代码讲解", task: "每天的行业简报", runId: "r7", outcome: "done" }, true)).toBeNull();
  });

  it("are off or on by the user's own kinds: mentions on from the start, background tasks off until asked for", () => {
    expect(notifyAllowed("mention", on, "granted")).toBe(true);
    expect(notifyAllowed("task", on, "granted")).toBe(false);
    expect(notifyAllowed("task", { on: true, kinds: { ...DEFAULT_PREFS.kinds, task: true } }, "granted")).toBe(true);
  });

  it("count in a merged notice in words that read: 条 for messages, 个 for the rest", () => {
    const mention = (seq: number) => mentionNotice({ sessionId: "r1", room: "产品周会", from: "bob", text: "x", line: `l${seq}` }, false)!;
    const task = taskRunNotice({ sessionId: "s9", agentName: "代码讲解", task: "简报", runId: "r9", outcome: "done" }, false)!;
    expect(mergedNotice([mention(1), mention(2), task])).toMatchObject({ title: "2 个会话有新进展", body: "2 条 @ 你的消息，1 个后台任务已完成。" });
    setLocale("en");
    const one = mentionNotice({ sessionId: "r1", room: "Weekly", from: "bob", text: "x", line: "l1" }, false)!;
    const two = mentionNotice({ sessionId: "r2", room: "Weekly", from: "bob", text: "x", line: "l2" }, false)!;
    expect(mergedNotice([one, two]).body).toBe("2 mentions.");
    expect(one.title).toBe("Weekly · You were mentioned");
  });

  it("have their words in every language, with the @ written as itself", () => {
    for (const locale of SUPPORTED_LOCALES) {
      setLocale(locale);
      const m = mentionNotice({ sessionId: "r1", room: "", from: "bob", text: "hi", line: "l1" }, false)!;
      const t = taskRunNotice({ sessionId: "s", agentName: "A", task: "T", runId: "r", outcome: "failed", detail: "why" }, false)!;
      for (const text of [m.title, m.body, t.title, t.body, mergedNotice([m, m, t]).body]) expect(text, locale).not.toMatch(/notify\.|\{|\}/);
    }
  });
});

describe("the one offer", () => {
  it("comes after a long run that ended while the user was away, if nothing is decided yet", () => {
    const prefs = { ...DEFAULT_PREFS };
    expect(shouldOffer({ tookMs: 120_000, endedHidden: true }, prefs, "default", false)).toBe(true);
    expect(shouldOffer({ tookMs: 120_000, endedHidden: false }, prefs, "default", false)).toBe(false);
    expect(shouldOffer({ tookMs: 20_000, endedHidden: true }, prefs, "default", false)).toBe(false);
    expect(shouldOffer({ tookMs: 120_000, endedHidden: true }, prefs, "default", true)).toBe(false);
    expect(shouldOffer({ tookMs: 120_000, endedHidden: true }, { ...prefs, on: true }, "granted", false)).toBe(false);
    expect(shouldOffer({ tookMs: 120_000, endedHidden: true }, prefs, "denied", false)).toBe(false);
    expect(shouldOffer({ tookMs: 120_000, endedHidden: true }, prefs, "unsupported", false)).toBe(false);
  });
});

describe("the words", () => {
  it("reads how a run ended", () => {
    expect(outcomeOf("completed", null)).toBe("done");
    expect(outcomeOf(undefined, null)).toBe("done");
    expect(outcomeOf("aborted", null)).toBe("stopped");
    expect(outcomeOf("cancelled", null)).toBe("stopped");
    expect(outcomeOf("waiting_human", null)).toBe("waiting");
    expect(outcomeOf("waiting_confirmation", null)).toBe("waiting");
    for (const reason of ["transport_error", "turn_limit", "time_budget", "context_overflow", "empty_reply", "interrupted"]) expect(outcomeOf(reason, null)).toBe("failed");
    expect(outcomeOf("completed", "boom")).toBe("failed");
  });

  it("says how long something took as a sentence would", () => {
    expect([999, 45_000, 89_000, 120_000, 4_800_000, 7_200_000].map((ms) => tookWords(ms))).toEqual(["1 秒", "45 秒", "1 分钟", "2 分钟", "1 小时 20 分钟", "2 小时"]);
    setLocale("en");
    expect([1_000, 60_000, 180_000, 3_600_000].map((ms) => tookWords(ms))).toEqual(["1 second", "1 minute", "3 minutes", "1 hour"]);
  });

  it("picks the sentence of an answer worth showing", () => {
    expect(answerGist("## 结论\n\n**改了 4 个文件**，测试全部通过。\n\n细节……")).toBe("改了 4 个文件，测试全部通过。");
    expect(answerGist("```bash\nnpm test\n```\n- 看了 [登录模块](src/login.ts) 的调用链")).toBe("看了 登录模块 的调用链");
    expect(answerGist("# 只有标题")).toBe("只有标题");
    expect(answerGist("---\n\n1. 第一步")).toBe("第一步");
    expect(answerGist("")).toBe("");
    expect(answerGist(undefined)).toBe("");
  });

  it("says what an approval is about", () => {
    expect(approvalText("bash", "npm test")).toBe("要运行命令 npm test，允许吗？");
    expect(approvalText("edit", "src/a.go")).toBe("要改动 src/a.go，允许吗？");
    expect(approvalText("web_fetch", "https://example.com")).toBe("要打开 https://example.com，允许吗？");
    expect(approvalText("mcp__github__create_issue", "x")).toBe("有一步要你确认。");
    expect(approvalText("bash")).toBe("有一步要你确认。");
    expect(gateSubject({ command: "npm   test\n" })).toBe("npm test");
    expect(gateSubject({ content: "x" })).toBeUndefined();
    expect(gateSubject("npm test")).toBeUndefined();
  });

  it("reads the last run's answer and nothing older", () => {
    const say = (role: "user" | "assistant", text: string): Message => ({ id: text, role, content: [{ type: "text", text }] });
    expect(lastAnswerText([say("user", "q1"), say("assistant", "a1"), say("user", "q2"), { id: "x", role: "assistant", content: [] }])).toBe("");
    expect(lastAnswerText([say("user", "q"), say("assistant", "  答案  ")])).toBe("答案");
  });
});

describe("the question when the first task is made (first-use list #25)", () => {
  const store = () => { const kept = new Map<string, string>(); return { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => { kept.set(k, v); }, kept }; };
  beforeEach(() => {
    notifyPrefs.value = { on: false, kinds: { ...DEFAULT_PREFS.kinds } };
    notifyPermission.value = "default";
    taskNotifyOffer.value = false;
  });

  it("asks after the first task only, and once", () => {
    const s = store();
    noteTaskCreated(false, s);
    expect(taskNotifyOffer.value).toBe(false);
    noteTaskCreated(true, s);
    expect(taskNotifyOffer.value).toBe(true);
    expect(taskOfferShown()).toBe(true);
    answerTaskNotifyOffer(false, s);
    expect(taskOfferShown()).toBe(false);
    noteTaskCreated(true, s);
    expect(taskNotifyOffer.value).toBe(false);
    expect(s.kept.get("pogo:notify:task-offer")).toBe("done");
  });

  it("closing the line is a no: nothing is turned on", () => {
    const s = store();
    noteTaskCreated(true, s);
    answerTaskNotifyOffer(false, s);
    expect(notifyPrefs.value.kinds.task).toBe(false);
  });

  it("打开 ticks background tasks", () => {
    const s = store();
    noteTaskCreated(true, s);
    answerTaskNotifyOffer(true, s);
    expect(notifyPrefs.value.kinds.task).toBe(true);
    expect(taskOfferShown()).toBe(false);
  });

  it("does not ask when the browser cannot say yes, or when it is on already", () => {
    expect(taskOfferShown(true, notifyPrefs.value, "denied")).toBe(false);
    expect(taskOfferShown(true, notifyPrefs.value, "unsupported")).toBe(false);
    expect(taskOfferShown(true, { on: true, kinds: { ...DEFAULT_PREFS.kinds, task: true } }, "granted")).toBe(false);
    const s = store();
    notifyPrefs.value = { on: true, kinds: { ...DEFAULT_PREFS.kinds, task: true } };
    notifyPermission.value = "granted";
    noteTaskCreated(true, s);
    expect(taskNotifyOffer.value).toBe(false);
    expect(s.kept.get("pogo:notify:task-offer")).toBe("done");
  });
});

describe("where a notification shown through the service worker leads", () => {
  // Clicked with no page of the app left (a phone's tray keeps it): this page's address, for that conversation.
  it("is this page's own address with the conversation in it, and nothing after a #", () => {
    expect(conversationAddress("s2", "https://pogo.example.test/manage/agents/ag_1/chat?c=s1&x=1#end")).toBe("https://pogo.example.test/manage/agents/ag_1/chat?c=s2&x=1");
    expect(conversationAddress("s3", "https://pogo.example.test/manage")).toBe("https://pogo.example.test/manage?c=s3");
    expect(conversationAddress("s3", "")).toBe("");
  });
});

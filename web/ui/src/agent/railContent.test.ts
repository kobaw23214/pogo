import { describe, expect, it } from "vitest";
import { emptyLive, type CompactionView, type Message } from "@/api/types";
import { buildConversationExchanges, buildExchanges } from "./exchanges";
import { buildTimeline, type TurnItem } from "./timeline";
import { isRailQuestion, railMessages, railAnswerPreview, RAIL_ANSWER_MAX_CHARS } from "./railContent";

const user = (id: string, text = "这次的问题"): Message => ({ id, role: "user", content: [{ type: "text", text }] });
const turn = (text: string, streaming = false): TurnItem => ({ kind: "turn", id: "answer", index: 1, text, thinking: "", calls: [], streaming });
const ids = (messages: Message[], active = true) => railMessages(buildExchanges(buildTimeline(messages, {}, emptyLive()), active)).map(item => item.user.id);

const taskNotice = `<task-notification>
[SYSTEM NOTIFICATION - NOT USER INPUT] A background subagent has finished.
Task: child-1 (mode "explore") — 天安门介绍网页
Status: completed
Result:
网页已经完成。
</task-notification>`;

describe("which user-role messages are the person's questions", () => {
  it.each([
    ["a background subagent completion", taskNotice],
    ["a background command receipt", '<task-notification>\nTask: shell_one\nStatus: completed\nCommand: "npm test"\nWorking directory: "/workspace"\nExit code: 0\n</task-notification>'],
    ["an assistant work result", '<task-notification>\nWork item: w1\nStatus: done\nTitle: "天安门介绍网页"\nSummary: "已完成"\n</task-notification>'],
    ["batched completions", `${taskNotice}\n\n${taskNotice}`],
    ["an unknown or incomplete notification", "<task-notification>\nunknown host notice"],
    ["a harness nudge", "[pogo] Continue the unfinished task."],
  ])("excludes %s even though it has the user role", (_name, text) => {
    expect(isRailQuestion({ text })).toBe(false);
    expect(ids([user("notice", text)], false)).toEqual([]);
  });

  it.each(["work-w1-1", "brief-w1", "followup-s2-1", "shell-job:shell_one:1"])("excludes host-delivered input marked by inbox id %s", inboxId => {
    const message = { ...user("host", "天安门介绍网页"), inbox_id: inboxId };
    expect(isRailQuestion({ text: "天安门介绍网页", inboxId })).toBe(false);
    expect(ids([message])).toEqual([]);
  });

  it.each([
    "普通问题",
    "/skill:sites 天安门介绍网页",
    '<skill name="sites" location="/skills/sites/SKILL.md">\nBuild the page.\n</skill>\n\n天安门介绍网页',
    "请解释 <task-notification> 的用途",
  ])("keeps the person's request: %s", text => {
    expect(isRailQuestion({ text, inboxId: "inbox-person" })).toBe(true);
    expect(ids([user("question", text)], false)).toEqual(["question"]);
  });

  it("excludes the generated retry line", () => {
    expect(ids([{ ...user("retry", "继续"), retry: true }])).toEqual([]);
  });
});

describe("the transcript's messages in the turn rail", () => {
  it("includes the running question before any answer has arrived", () => {
    expect(ids([user("running")])).toEqual(["running"]);
  });

  it("counts an optimistic question once before and once after its server echo replaces it", () => {
    // The stream retires pendingUser on client_id before appending the server's message.
    const settled = [user("older")];
    const pending = [user("client-id")];
    expect(ids([...settled, ...pending])).toEqual(["older", "client-id"]);
    expect(ids([...settled, user("server-id")])).toEqual(["older", "server-id"]);
    expect(ids([...settled, user("server-id")], false)).toEqual(["older", "server-id"]);
  });

  it("deduplicates message ids without merging questions with identical words", () => {
    expect(ids([user("a"), user("a"), user("b")])).toEqual(["a", "b"]);
  });

  it("keeps questions after a compaction divider, including the live one", () => {
    const compaction: CompactionView = { id: "compact", after: 0, before: 12, ts: 1000, summary: "之前的 12 条消息已压缩成摘要", before_tokens: 900, after_tokens: 100 };
    const timeline = buildTimeline([user("surviving"), user("running")], {}, emptyLive());
    const exchanges = buildConversationExchanges(timeline, [compaction], true);
    expect(exchanges[0].compaction).toBe(compaction);
    expect(railMessages(exchanges).map(item => item.user.id)).toEqual(["surviving", "running"]);
  });

  it("includes delivered steering once, with only the answer that followed it", () => {
    const exchanges = buildExchanges([
      { kind: "user", id: "opening", text: "原问题" },
      { ...turn("先前的回答"), id: "before" },
      { kind: "user", id: "steering", text: "补充要求", steering: true },
      { ...turn("补充的回答", true), id: "after" },
    ], true);
    const messages = railMessages(exchanges);
    expect(messages.map(item => item.user.id)).toEqual(["opening", "steering"]);
    expect(railAnswerPreview(messages[1].turns)).toBe("补充的回答");
  });

  it("uses only personal questions for ticks, rows and their count, including live steering after a notice", () => {
    const exchanges = buildExchanges([
      { kind: "user", id: "opening", text: "原问题" },
      turn("原回答"),
      { kind: "user", id: "notice", text: taskNotice },
      { kind: "user", id: "notice-steering", text: taskNotice, steering: true },
      { kind: "user", id: "delegated-steering", text: "助理转交的要求", inboxId: "followup-w1-1", steering: true },
      { kind: "user", id: "skill", text: "/skill:sites 天安门介绍网页", steering: true },
      { kind: "user", id: "running", text: "再补一问", steering: true },
    ], true);
    const messages = railMessages(exchanges);
    expect(messages.map(item => item.user.id)).toEqual(["opening", "skill", "running"]);
    expect(messages).toHaveLength(3);
    expect(messages[2].turns).toEqual([]);
  });

  it("does not turn a harness notice or an orphan answer into a question", () => {
    expect(railMessages(buildExchanges([{ kind: "notice", id: "notice", text: "系统提示" }, turn("回答")], true))).toEqual([]);
  });
});

describe("the answer's plain-text opening", () => {
  it("removes headings, emphasis, links, quotes, lists and inline-code marks", () => {
    expect(railAnswerPreview([turn("# 结论\n\n**完成**了 *检查*，看[报告](https://example.invalid)。\n\n> 引用\n\n- `make test`\n- ~~旧办法~~")])).toBe("结论 完成了 检查，看报告。 引用 make test 旧办法");
  });

  it("omits fenced and indented code blocks, including an unfinished streaming fence", () => {
    expect(railAnswerPreview([turn("```ts\nconst hidden = 1;\n```\n\n这是正文\n\n    hidden code")])).toBe("这是正文");
    expect(railAnswerPreview([turn("```ts\n正在生成代码", true)])).toBe("");
  });

  it("preserves formula source, including Markdown-sensitive subscripts and escapes", () => {
    const source = "公式 $a_i * b_j$、\\(x_i \\times y_j\\)，以及 $$x_1 + x_2$$。";
    expect(railAnswerPreview([turn(source)])).toBe(source);
  });

  it("caps the preview by Unicode code point, with an ellipsis inside the limit", () => {
    const preview = railAnswerPreview([turn("😀汉".repeat(5000))]);
    expect(Array.from(preview)).toHaveLength(RAIL_ANSWER_MAX_CHARS);
    expect(preview.endsWith("…")).toBe(true);
    expect(preview).not.toContain("\uFFFD");
    expect(railAnswerPreview([turn("刚好四字")], 4)).toBe("刚好四字");
    expect(railAnswerPreview([turn("超过四个汉字")], 4)).toBe("超过四…");
  });

  it("returns nothing before the answer or when only tools and reasoning exist", () => {
    expect(railAnswerPreview([])).toBe("");
    const toolsOnly: TurnItem = { ...turn(""), thinking: "不能作为回答", calls: [{ callId: "tool", name: "read", args: { path: "notes.txt" }, running: true, orphaned: false }] };
    expect(railAnswerPreview([toolsOnly])).toBe("");
  });

  it("uses the streaming answer currently on the page and updates with the next words", () => {
    const live = { ...emptyLive(), active: true, message_id: "live", text: "**正在写**" };
    const project = () => railMessages(buildExchanges(buildTimeline([user("u")], {}, live), true))[0];
    expect(railAnswerPreview(project().turns)).toBe("正在写");
    live.text += "，已经到这里";
    expect(railAnswerPreview(project().turns)).toBe("正在写，已经到这里");
  });

  it("takes the first available answer text across turns and decodes entities as text", () => {
    expect(railAnswerPreview([turn(""), turn("开头 &amp; <strong>正文</strong>"), turn("后续")])).toBe("开头 & 正文 后续");
  });

  it("bounds the source before parsing a long code block", () => {
    expect(railAnswerPreview([turn("```\n" + "a".repeat(100_000) + "\n```\n很后面的文字")])).toBe("");
  });
});

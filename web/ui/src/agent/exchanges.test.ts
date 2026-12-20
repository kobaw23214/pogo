import { describe, expect, it } from "vitest";
import { buildTimeline } from "./timeline";
import { buildConversationExchanges, buildExchanges, exchangeAfter, firstWords, foldable, latestTurnIndex, spanStartLabel } from "./exchanges";
import { emptyLive, type Message, type ToolResult } from "@/api/types";

// Fixture helpers mirror timeline.test.ts: buildTimeline is the real input
// pipeline, so the grouping is tested against what the view actually renders.
const user = (id: string, text: string, ts?: number): Message => ({
  id,
  role: "user",
  content: [{ type: "text", text }],
  ts,
});

const assistant = (id: string, content: Message["content"], ts?: number): Message => ({
  id,
  role: "assistant",
  content,
  ts,
});

const result = (callId: string, over: Partial<ToolResult> = {}): ToolResult => ({
  call_id: callId,
  text: "ok",
  ...over,
});

describe("buildExchanges", () => {
  it("anchors mixed notices and steering in their original timeline order", () => {
    const [exchange] = buildExchanges([
      { kind: "user", id: "u", text: "原任务" },
      { kind: "notice", id: "early", text: "开始前提示" },
      { kind: "turn", id: "m", index: 1, text: "处理中", thinking: "", calls: [], streaming: false, sources: [] },
      { kind: "notice", id: "n1", text: "提示一" },
      { kind: "user", id: "s", text: "补充", steering: true },
      { kind: "notice", id: "n2", text: "提示二" },
    ], true);
    expect(exchange.notices.map(item => [item.id, item.afterTurnId, item.timelineOrder])).toEqual([
      ["early", undefined, 1], ["n1", "m", 3], ["n2", "m", 5],
    ]);
    expect(exchange.steering?.[0]).toMatchObject({ id: "s", afterTurnId: "m", timelineOrder: 4 });
  });
  it("keeps delivered steering in the original task with continuous turn numbering", () => {
    const followup = { ...user("u2", "补充要求", 1200), steering: true, inbox_id: "i1", run_id: "r1" };
    const items = buildTimeline([user("u1", "原任务", 1000), assistant("m1", [{ type: "text", text: "正在处理" }]), followup, assistant("m2", [{ type: "text", text: "一起完成" }])], {}, emptyLive());
    const [exchange] = buildExchanges(items, true);
    expect(buildExchanges(items, true)).toHaveLength(1);
    expect(exchange.finished).toBe(false);
    expect(exchange.turns.map(turn => turn.index)).toEqual([1, 2]);
    expect(exchange.steering?.[0]).toMatchObject({ id: "u2", inboxId: "i1", afterTurnId: "m1" });
    expect(buildExchanges(items, false)[0].answer?.text).toBe("一起完成");
  });

  it("starts an ordinary queued follow-up as a new exchange after the run", () => {
    const items = buildTimeline([user("u1", "原任务"), assistant("m1", [{ type: "text", text: "完成" }]), { ...user("u2", "下一任务"), inbox_id: "i2", run_id: "r2" }], {}, emptyLive());
    expect(buildExchanges(items, true).map(ex => ex.finished)).toEqual([true, false]);
  });

  it("keeps materials consulted before steering attached to the continuing task", () => {
    const source = { label: "S1", type: "file", title: "资料", locator: "notes.txt", call_id: "c1", excerpt: "facts", hash: "hash", ts: 1 };
    const items = buildTimeline([
      user("u1", "阅读资料"),
      assistant("m1", [{ type: "tool_use", id: "c1", name: "read", input: { path: "notes.txt" } }]),
      { ...user("u2", "继续补充分析"), steering: true },
      assistant("m2", [{ type: "text", text: "已完成分析" }]),
    ], { c1: result("c1", { source }) }, emptyLive());
    expect(buildExchanges(items, false)[0]?.answer?.sources?.map(item => item.label)).toEqual(["S1"]);
  });

  it("groups turns under their question, restarting at each user message", () => {
    const items = buildTimeline(
      [
        user("u1", "第一问"),
        assistant("m1", [{ type: "text", text: "答一" }]),
        user("u2", "第二问"),
        assistant("m2", [{ type: "text", text: "答二" }]),
      ],
      {},
      emptyLive(),
    );
    const exs = buildExchanges(items, false);
    expect(exs.map((e) => e.id)).toEqual(["u1", "u2"]);
    expect(exs[0].turns.map((t) => t.index)).toEqual([1]);
    expect(exs[1].answer?.text).toBe("答二");
  });

  it("puts turns before any user message into a head exchange", () => {
    const items = buildTimeline([assistant("m1", [{ type: "text", text: "hi" }])], {}, emptyLive());
    const exs = buildExchanges(items, false);
    expect(exs).toHaveLength(1);
    expect(exs[0].id).toBe("head");
    expect(exs[0].user).toBeUndefined();
  });

  it("marks only the last exchange unfinished while a run is active", () => {
    const items = buildTimeline(
      [user("u1", "a"), assistant("m1", [{ type: "text", text: "A" }]), user("u2", "b")],
      {},
      emptyLive(),
    );
    const running = buildExchanges(items, true);
    expect(running.map((e) => e.finished)).toEqual([true, false]);
    const idle = buildExchanges(items, false);
    expect(idle.map((e) => e.finished)).toEqual([true, true]);
  });

  it("folds only exchanges that are finished and have a conclusion", () => {
    const withAnswer = buildTimeline(
      [user("u1", "a"), assistant("m1", [{ type: "text", text: "A" }])],
      {},
      emptyLive(),
    );
    expect(foldable(buildExchanges(withAnswer, false)[0])).toBe(true);

    // A run that died without ever answering stays flat: there is no
    // conclusion to keep outside the fold, so the work is all there is.
    const silent = buildTimeline(
      [
        user("u1", "a"),
        assistant("m1", [{ type: "tool_use", id: "c1", name: "read", input: { path: "x" } }]),
      ],
      { c1: result("c1") },
      emptyLive(),
    );
    expect(foldable(buildExchanges(silent, false)[0])).toBe(false);
  });

  it("counts calls, failures and the files that changed", () => {
    const items = buildTimeline(
      [
        user("u1", "a"),
        assistant("m1", [
          { type: "tool_use", id: "c1", name: "edit", input: { path: "a.ts" } },
          { type: "tool_use", id: "c2", name: "write", input: { path: "b.ts" } },
          { type: "tool_use", id: "c3", name: "edit", input: { path: "a.ts" } },
          { type: "tool_use", id: "c4", name: "bash", input: { command: "go build" } },
        ]),
        assistant("m2", [{ type: "text", text: "done" }]),
      ],
      { c1: result("c1"), c2: result("c2", { is_error: true }), c3: result("c3"), c4: result("c4") },
      emptyLive(),
    );
    const ex = buildExchanges(items, false)[0];
    // b.ts was never written: its write failed.
    expect(ex.stats).toEqual({ calls: 4, failed: 1, files: 1, tools: { bash: 1, edit: 2, write: 1 } });
  });

  it("does not count a write plan mode turned away as a touched file", () => {
    const items = buildTimeline(
      [user("u1", "a"), assistant("m1", [{ type: "tool_use", id: "c1", name: "write", input: { path: "notes.md" } }]), assistant("m2", [{ type: "text", text: "done" }])],
      { c1: { ...result("c1", { is_error: true }), text: "Plan mode is on: nothing may be changed yet, so this call was not run." } },
      emptyLive(),
    );
    expect(buildExchanges(items, false)[0].stats.files).toBe(0);
  });

  it("reads the duration off message timestamps and tolerates their absence", () => {
    const items = buildTimeline(
      [
        user("u1", "a", 1000),
        assistant("m1", [{ type: "text", text: "A" }], 61_000),
        user("u2", "b"),
        assistant("m2", [{ type: "text", text: "B" }]),
      ],
      {},
      emptyLive(),
    );
    const exs = buildExchanges(items, false);
    expect(exs[0].startedAt).toBe(1000);
    expect(exs[0].endedAt).toBe(61_000);
    expect(exs[1].startedAt).toBeUndefined();
    expect(exs[1].endedAt).toBeUndefined();
  });

  it("keeps a harness nudge inside the exchange it interrupted", () => {
    const items = buildTimeline(
      [
        user("u1", "do x"),
        assistant("m1", [{ type: "tool_use", id: "c1", name: "read", input: {} }]),
        user("u2", "[pogo] Turn checkpoint: this run has used 10 turn(s) (soft cap 10, hard cap 50)."),
        assistant("m2", [{ type: "text", text: "还差数据" }]),
      ],
      { c1: result("c1") },
      emptyLive(),
    );
    const exs = buildExchanges(items, false);
    // One exchange, not two: the checkpoint did not split it, and the second
    // turn kept counting from where the first stopped.
    expect(exs).toHaveLength(1);
    expect(exs[0].turns.map((t) => t.index)).toEqual([1, 2]);
    expect(exs[0].notices).toHaveLength(1);
    expect(exs[0].notices[0].text).toContain("Turn checkpoint");
  });

  it("gives a nudge before any user message the synthetic head exchange", () => {
    const items = buildTimeline(
      [user("u0", "[pogo] Your task list still has 1 item(s) in progress"), assistant("m1", [{ type: "text", text: "ok" }])],
      {},
      emptyLive(),
    );
    const exs = buildExchanges(items, false);
    expect(exs).toHaveLength(1);
    expect(exs[0].id).toBe("head");
    expect(exs[0].notices).toHaveLength(1);
    expect(exs[0].turns).toHaveLength(1);
  });

  it("inserts persistent compaction cards at stable transcript boundaries", () => {
    const items = buildTimeline([
      user("u1", "first"), assistant("m1", [{ type: "text", text: "one" }]),
      user("u2", "second"), assistant("m2", [{ type: "text", text: "two" }]),
    ], {}, emptyLive());
    const card = (id: string, after: number) => ({ id, after, ts: after, summary: `summary ${id}`, before: 4, before_tokens: 100, after_tokens: 20 });
    const nodes = buildConversationExchanges(items, [card("second", 4), card("first", 2), card("legacy", 0)], false);
    expect(nodes.map(node => node.id)).toEqual(["compaction:legacy", "u1", "compaction:first", "u2", "compaction:second"]);
    expect(nodes[1].user?.text).toBe("first");
    expect(nodes[2].compaction?.summary).toBe("summary first");
    expect(nodes[2].turns).toHaveLength(0);
  });

  it("keeps the answer above a tidy-up marker as the newest turn", () => {
    const items = buildTimeline([
      user("u1", "first"), assistant("m1", [{ type: "text", text: "one" }]),
      user("u2", "second"), assistant("m2", [{ type: "text", text: "two" }]),
    ], {}, emptyLive());
    const card = (id: string, after: number) => ({ id, after, ts: after, summary: "s", before: 4, before_tokens: 100, after_tokens: 20 });
    // No marker: the last entry is the newest turn.
    expect(latestTurnIndex(buildConversationExchanges(items, [], false))).toBe(1);
    // The conversation was tidied after the second answer: the marker is the
    // last entry, and the second turn is still the newest.
    const tidied = buildConversationExchanges(items, [card("end", 4)], false);
    expect(tidied.map(node => node.id)).toEqual(["u1", "u2", "compaction:end"]);
    expect(latestTurnIndex(tidied)).toBe(1);
    // Tidied twice in a row, and a list of markers only.
    expect(latestTurnIndex(buildConversationExchanges(items, [card("a", 4), card("b", 4)], false))).toBe(1);
    expect(latestTurnIndex(buildConversationExchanges([], [card("only", 0)], false))).toBe(-1);
    expect(latestTurnIndex([])).toBe(-1);
  });
});

// A compaction the person aimed at one of their messages (docs/compact-at.md).
describe("the line an aimed compaction leaves", () => {
  const items = buildTimeline([
    user("u1", "先看一下 parser 的结构"), assistant("m1", [{ type: "text", text: "one" }]),
    user("u2", "把登录  和注册都改成\n新的接口，旧的先别删，等我确认"), assistant("m2", [{ type: "text", text: "two" }]),
    user("u3", "再跑一遍测试"), assistant("m3", [{ type: "text", text: "three" }]),
  ], {}, emptyLive());
  const card = (over: { id: string; after: number; scope: "from" | "upto"; from?: number }) =>
    ({ ts: 1, summary: "s", before: 2, before_tokens: 100, after_tokens: 20, ...over });

  it("puts 'up to here' above the message it was aimed at", () => {
    // The second message was aimed at: two visible messages come before it,
    // and they are what the summary stands for.
    const nodes = buildConversationExchanges(items, [card({ id: "upto", after: 2, scope: "upto" })], false);
    expect(nodes.map(node => node.id)).toEqual(["u1", "compaction:upto", "u2", "u3"]);
    expect(nodes[1].compaction?.scope).toBe("upto");
    expect(latestTurnIndex(nodes)).toBe(3);
  });

  it("puts 'from here' where the summarised part ends and knows where it began", () => {
    const nodes = buildConversationExchanges(items, [card({ id: "from", after: 6, scope: "from", from: 2 })], false);
    expect(nodes.map(node => node.id)).toEqual(["u1", "u2", "u3", "compaction:from"]);
    expect(exchangeAfter(nodes, 2)?.id).toBe("u2");
    // Counted the same with an earlier marker in the list.
    const twice = buildConversationExchanges(items, [card({ id: "upto", after: 2, scope: "upto" }), card({ id: "from", after: 6, scope: "from", from: 4 })], false);
    expect(twice.map(node => node.id)).toEqual(["u1", "compaction:upto", "u2", "u3", "compaction:from"]);
    expect(exchangeAfter(twice, 4)?.id).toBe("u3");
    expect(exchangeAfter(twice, 0)?.id).toBe("u1");
    // Nothing begins in the middle of an exchange, or past the end.
    expect(exchangeAfter(nodes, 3)).toBeUndefined();
    expect(exchangeAfter(nodes, 6)).toBeUndefined();
  });

  it("quotes the first words of the message the part began at", () => {
    const nodes = buildConversationExchanges(items, [card({ id: "from", after: 6, scope: "from", from: 2 })], false);
    // White space folded, sixteen characters, then an ellipsis.
    expect(spanStartLabel(nodes, 2)).toBe("把登录 和注册都改成 新的接口，…");
    expect(spanStartLabel(nodes, 4)).toBe("再跑一遍测试");
    // Counted by character, not by UTF-16 unit.
    const emoji = buildConversationExchanges(buildTimeline([
      user("a", "first"), assistant("b", [{ type: "text", text: "one" }]),
      user("c", "😀".repeat(20)), assistant("d", [{ type: "text", text: "two" }]),
    ], {}, emptyLive()), [], false);
    expect(spanStartLabel(emoji, 2)).toBe(`${"😀".repeat(16)}…`);
    expect(firstWords("  保留\t测试命令 \n")).toBe("保留 测试命令");
    expect(firstWords(undefined)).toBe("");
    // No such message, or none named: the line does without.
    expect(spanStartLabel(nodes, 3)).toBe("");
    expect(spanStartLabel(nodes, undefined)).toBe("");
    expect(spanStartLabel(nodes, 0)).toBe("");
  });
});

describe("the files a turn changed", () => {
  it("does not count a file written back with what it already said", () => {
    const items = buildTimeline(
      [user("u1", "a"), assistant("m1", [
        { type: "tool_use", id: "c1", name: "write", input: { path: "Makefile" } },
        { type: "tool_use", id: "c2", name: "edit", input: { path: "README.md" } },
      ]), assistant("m2", [{ type: "text", text: "done" }])],
      {
        // What the tool records for a rewrite that changed nothing: no counts, a patch of its two header lines.
        c1: { ...result("c1"), details: { path: "/w/Makefile", bytes: 80, created: false, patch: "--- a/Makefile\n+++ b/Makefile\n" } as never },
        c2: { ...result("c2"), details: { path: "/w/README.md", edits: 1, diff: "-a\n+b", patch: "", added: 1, removed: 1 } as never },
      },
      emptyLive(),
    );
    expect(buildExchanges(items, false)[0].stats.files).toBe(1);
  });
});

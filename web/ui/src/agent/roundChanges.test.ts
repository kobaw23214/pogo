import { describe, expect, it } from "vitest";
import type { TimelineItem } from "./timeline";
import { collectRounds } from "./roundChanges";

const user = (id: string, text: string, undone = false) => ({ kind: "user", id, text, undone }) as unknown as TimelineItem;
const turn = (calls: unknown[]) => ({ kind: "turn", id: "t", index: 1, thinking: "", text: "", streaming: false, calls, incoming: [] }) as unknown as TimelineItem;
const write = (path: string, created: boolean, added = 5) => ({ callId: `w-${path}-${added}`, name: "write", args: { path }, running: false, result: { call_id: path, text: "", details: { path, created, added, removed: 0, bytes: 1 } } });
const edit = (path: string, added = 14, removed = 2) => ({ callId: `e-${path}-${added}`, name: "edit", args: { path }, running: false, result: { call_id: path, text: "", details: { path, edits: 1, added, removed, diff: "+1 x" } } });

describe("changes by round", () => {
  it("is one row per file for everything the Agent did in answer to one message", () => {
    const rounds = collectRounds([user("u1", "写一份评估"), turn([write("report.md", true)]), turn([edit("README.md")]), turn([edit("report.md", 2, 1)])]);
    expect(rounds).toHaveLength(1);
    expect(rounds[0]).toMatchObject({ userId: "u1", ask: "写一份评估", latest: true, undone: false });
    expect(rounds[0]!.files.map((f) => [f.path, f.status, f.added, f.removed, f.calls.length])).toEqual([
      ["report.md", "added", 7, 1, 2],
      ["README.md", "modified", 14, 2, 1],
    ]);
  });

  it("keeps rounds apart, and marks the one the conversation is in", () => {
    const rounds = collectRounds([user("u1", "第一件事"), turn([write("a.md", true)]), user("u2", "第二件事"), turn([edit("a.md")])]);
    expect(rounds.map((r) => [r.userId, r.latest, r.files[0]!.status])).toEqual([["u1", false, "added"], ["u2", true, "modified"]]);
  });

  it("offers nothing to take back when the latest round changed nothing", () => {
    const rounds = collectRounds([user("u1", "改一下"), turn([edit("a.md")]), user("u2", "讲讲为什么"), turn([])]);
    expect(rounds.map((r) => [r.userId, r.latest])).toEqual([["u1", false]]);
  });

  it("leaves out rounds without changes and calls that changed nothing", () => {
    expect(collectRounds([user("u1", "你好"), turn([{ callId: "x", name: "bash", args: {}, running: false, result: { call_id: "x", text: "ok" } }])])).toEqual([]);
    expect(collectRounds([])).toEqual([]);
  });

  it("takes each round's undo state from its user message, with none before the first message", () => {
    const rounds = collectRounds([
      turn([edit("before.md")]),
      user("u1", "第一件事", true), turn([write("a.md", true)]),
      user("u2", "第二件事"), turn([edit("a.md")]),
    ]);
    expect(rounds.map(round => [round.userId, round.undone])).toEqual([[null, false], ["u1", true], ["u2", false]]);
  });

  it("leaves out a round whose only write left the file unchanged", () => {
    expect(collectRounds([user("u1", "写文件"), turn([write("report.md", false, 0)])])).toEqual([]);
    const rounds = collectRounds([
      user("u1", "改一下"), turn([edit("a.md")]),
      user("u2", "再写一遍"), turn([write("a.md", false, 0)]),
    ]);
    expect(rounds.map(round => [round.userId, round.latest])).toEqual([["u1", false]]);
  });
});

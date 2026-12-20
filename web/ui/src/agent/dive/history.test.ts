import { describe, expect, it } from "vitest";
import { buildExchanges } from "../exchanges";
import type { TurnItem, UserItem } from "../timeline";
import { diveHistory } from "./history";

const user = (id: string, text: string, more: Partial<UserItem> = {}): UserItem =>
  ({ kind: "user", id, text, ...more });
const reply = (id: string, text: string, more: Partial<TurnItem> = {}): TurnItem =>
  ({ kind: "turn", index: 1, id, text, calls: [], thinking: "not for display", streaming: false, ...more });

describe("Dive history", () => {
  it("keeps the request, steering and final Markdown but excludes notices and intermediate work", () => {
    const rows = diveHistory(buildExchanges([
      user("a", "Look"), reply("1", "Draft."),
      { kind: "notice", id: "system", text: "checkpoint" },
      user("b", "Look again", { steering: true }), reply("2", "- **Window**"),
      user("c", "<task-notification>private"), reply("3", "internal"),
      user("d", "Check"), reply("4", "unsent", { calls: [{ name: "computer", callId: "c", args: {}, running: false, orphaned: false }] }),
      user("e", "Pending", { local: { key: "temp", pending: true, sentAt: 2 } }),
    ], false));
    expect(rows.map(r => r.text)).toEqual(["Look", "Look again", "- **Window**", "Check"]);
    expect(rows.every(r => r.id < 0)).toBe(true);
  });

  it("uses attachment labels instead of paths and never includes an unfinished draft", () => {
    const rows = diveHistory(buildExchanges([
      user("ask", "Read", { files: [{ name: "sample.pdf", path: "private/sample.pdf" }] }),
      reply("answer", "Draft", { streaming: true }),
    ], true));
    expect(rows.map(row => row.text)).toEqual(["〔sample.pdf〕Read"]);
  });
});

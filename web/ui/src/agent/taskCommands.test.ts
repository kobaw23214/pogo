import { describe, expect, it } from "vitest";
import type { ShellJobRecord } from "@/api/types";
import { panelCommands } from "./taskCommands";

const at = (h: number, m: number) => new Date(2026, 10, 15, h, m).getTime();
const record = (over: Partial<ShellJobRecord>): ShellJobRecord => ({
  task_id: "shell_a", command: "sleep 40 && echo done", workdir: "/w", status: "running", started_at: at(10, 42),
  output_tail: "", output_bytes: 0, output_truncated: false, revision: 1, background: true, ...over,
});

describe("a conversation's background commands in the task panel (first-use list #42)", () => {
  it("lists background commands only, running first, then the most recent", () => {
    const list = panelCommands({
      a: record({ task_id: "a", status: "completed", started_at: at(9, 0), ended_at: at(9, 1), exit_code: 0 }),
      b: record({ task_id: "b", status: "running", started_at: at(8, 0) }),
      c: record({ task_id: "c", status: "failed", started_at: at(10, 0), ended_at: at(10, 1), exit_code: 1 }),
      d: record({ task_id: "d", background: false }),
    });
    expect(list.map((cmd) => cmd.task_id)).toEqual(["b", "c", "a"]);
    const many = Object.fromEntries(Array.from({ length: 12 }, (_, i) => [String(i), record({ task_id: String(i) })]));
    expect(panelCommands(many)).toHaveLength(12);
  });
});

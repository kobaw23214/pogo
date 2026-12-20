import { describe, expect, it } from "vitest";
import { emptyLive, type Message, type ToolResult } from "@/api/types";
import { buildTimeline, type TurnItem } from "./timeline";

const NOTE = "\n\n[Stored result: R1; kind=log; original_status=error; text_complete=true. Use tool_result with result_id to search text, inspect fields or read byte ranges without repeating the action.]";
const messages: Message[] = [
  { role: "user", id: "u1", content: [{ type: "text", text: "run it" }] } as Message,
  { role: "assistant", id: "m1", content: [{ type: "tool_use", id: "c1", name: "bash", input: { command: "make test" } }] } as Message,
];
const turnOf = (results: Record<string, ToolResult>) => buildTimeline(messages, results, emptyLive()).find((item): item is TurnItem => item.kind === "turn")!;

describe("a result as the reader sees it", () => {
  it("has no note to the model at its end, in the work log or anywhere that reads the call", () => {
    const results = { c1: { call_id: "c1", text: "make: *** No rule to make target 'test'.  Stop." + NOTE, is_error: true, duration_ms: 40 } as ToolResult };
    const call = turnOf(results).calls[0];
    expect(call.result?.text).toBe("make: *** No rule to make target 'test'.  Stop.");
    // Everything else about the result is as it was.
    expect(call.result?.is_error).toBe(true);
    expect(call.result?.duration_ms).toBe(40);
  });

  it("does not repeat a failed command's exit code under its output: the step's row says it", () => {
    const details = { command: "make test", exit_code: 2, duration_ms: 40 };
    const text = "make: *** No rule to make target 'test'.  Stop.\n\n\nCommand exited with code 2" + NOTE;
    const call = turnOf({ c1: { call_id: "c1", text, is_error: true, details } as ToolResult }).calls[0];
    expect(call.result?.text).toBe("make: *** No rule to make target 'test'.  Stop.");
    // A command that succeeded and printed those words keeps them.
    const fine = turnOf({ c1: { call_id: "c1", text: "Command exited with code 2", details: { command: "echo", exit_code: 0 } } as ToolResult }).calls[0];
    expect(fine.result?.text).toBe("Command exited with code 2");
  });

  it("is the same object from one rebuild to the next, so nothing under it is redrawn", () => {
    const results = { c1: { call_id: "c1", text: "ok" + NOTE } as ToolResult };
    expect(turnOf(results).calls[0].result).toBe(turnOf(results).calls[0].result);
    // A result with no note is passed through untouched.
    const plain = { c1: { call_id: "c1", text: "ok" } as ToolResult };
    expect(turnOf(plain).calls[0].result).toBe(plain.c1);
  });
});

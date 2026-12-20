import { describe, expect, it, afterEach } from "vitest";
import { type DiveTiming, emptyLive, type Message } from "@/api/types";
import { diveReport, formatDiveMs } from "@/agent/diveTiming";
import { buildExchanges } from "@/agent/exchanges";
import { buildTimeline } from "@/agent/timeline";
import { worklogExpandAll } from "@/agent/worklogPrefs";
import { setLocale } from "@/i18n";
import { renderWithWords, textOf } from "./markupTesting";
import WorkLog from "./WorkLog.vue";

const timing: DiveTiming = {
  run_id: "r", total_ms: 2400, steps: [
    { kind: "observe", at_ms: 0, duration_ms: 390, capture_ms: 290, call_id: "cu_0" },
    { kind: "model", at_ms: 400, duration_ms: 410, status: "rejected" },
    { kind: "model", at_ms: 810, duration_ms: 820, status: "accepted", call_id: "cu_1",
      ttft_ms: 150, attempt_ms: 520, http_attempts: 2, usage_reported: true, output: 10 },
    { kind: "act", at_ms: 1630, duration_ms: 70, call_id: "cu_1" },
    { kind: "pause", at_ms: 1640, duration_ms: 460 },
    { kind: "model", at_ms: 2100, duration_ms: 275, status: "finish" },
  ],
};
function projected(record?: DiveTiming) {
  const messages: Message[] = [
    { role: "user", content: [{ type: "text", text: "test" }], ts: 1000, id: "u", run_id: "r", dive_timing: record },
    { role: "assistant", id: "a", ts: 1390, content: [{ type: "tool_use", name: "computer", id: "cu_0", input: { action: "observe" } }] },
    { role: "assistant", id: "b", ts: 2700, content: [{ type: "tool_use", name: "computer", id: "cu_1", input: { action: "act", op: { kind: "click" } } }] },
    { role: "assistant", id: "c", ts: 3400, content: [{ type: "text", text: "done" }] },
  ];
  const results = {
    cu_0: { call_id: "cu_0", duration_ms: 390, text: "" },
    cu_1: { call_id: "cu_1", duration_ms: 70, text: "" },
  };
  return buildExchanges(buildTimeline(messages, results, emptyLive()), false)[0];
}
afterEach(() => { worklogExpandAll.value = false; });
describe("Dive in the conversation work log", () => {
  it("pairs only linked decisions and counts paused time once", () => {
    const ex = projected(timing);
    const report = diveReport(ex)!;
    expect(report).toMatchObject({ modelMs: 1505, observeMs: 390, actMs: 70, pauseMs: 400, otherMs: 35, firstMs: 150, afterMs: 370, modelCalls: 3, partial: false });
    expect(report.steps.map(s => s.kind)).toEqual(["observe", "decision", "act", "pause", "finish"]);
    expect(report.steps[2]).toMatchObject({ totalMs: 890, modelMs: 820, httpAttempts: 2, executionMs: 70 });
    expect(diveReport({ ...ex, finished: false })).toBeUndefined();
    expect(diveReport({ ...ex, user: undefined, turns: [] })).toBeUndefined();
  });
  it("uses the latest per-task counters and counts each zoomed read once", async () => {
    setLocale("zh-CN");
    const ex = projected();
    const reads = ex.turns.flatMap(t => t.calls);
    for (const c of reads) {
      c.args = { action: "observe" };
      Object.assign(c.result!, { details: { full_desktop: true, static_reads: 2, motion_reads: -1,
        coalesced_reads: 1, zoomed_view: true, repeat_reads: c === reads[0] ? 1 : 2 } });
    }
    const r = diveReport(ex)!;
    expect(r.views).toEqual({ repeat_reads: 2, coalesced_reads: 1, static_reads: 2, zoomed_view: 2 });
    expect(r.steps[0].label).toBe("读取局部放大画面");
    worklogExpandAll.value = true;
    expect(textOf(await renderWithWords(WorkLog, { exchange: ex, runActive: false }))).toContain("局部放大 2");
  });
  it("does not borrow model timing from another run or estimate it from gaps", () => {
    for (const record of [undefined, { ...timing, run_id: "previous" }]) {
      expect(diveReport(projected(record))).toMatchObject({ legacy: true, modelMs: 0, observeMs: 390, actMs: 70, otherMs: 1940 });
    }
  });
  it("renders the report once, before the answer, with the tool and retry breakdown", async () => {
    setLocale("zh-CN");
    worklogExpandAll.value = true;
    const html = await renderWithWords(WorkLog, { exchange: projected(timing), runActive: false });
    expect(html.match(/data-testid="dive-timing"/g)).toHaveLength(1);
    const text = textOf(html);
    expect(text).toContain("耗时分析");
    expect(text).toContain("未通过校验");
    expect(text).toContain("HTTP 尝试 2 次");
    expect(text).toContain("单击");
    expect(text).toContain("模型耗时 " + formatDiveMs(820));
    expect(text).toContain("执行 " + formatDiveMs(70));
    expect(text.indexOf("逐步明细")).toBeLessThan(text.lastIndexOf("done"));
  });
});

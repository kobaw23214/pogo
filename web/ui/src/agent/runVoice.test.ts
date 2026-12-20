import { describe, expect, it } from "vitest";
import { i18n, SUPPORTED_LOCALES } from "@/i18n";
import type { Exchange } from "./exchanges";
import { runEndKind, runEndOf, runEndVoice, type RunEnd } from "./runVoice";

const voice = (end: RunEnd, locale = "zh-CN") =>
  runEndVoice((key, values = {}, count) => (count === undefined ? i18n.global.t(key, values, { locale }) : i18n.global.t(key, values, { plural: count, locale })), end);

describe("what is said when a run ends (ui-details 46)", () => {
  it("says a normal end politely, with how long it took and what it changed", () => {
    expect(voice({ duration: "16 秒", files: 1 })).toEqual({ text: "已完成，用了 16 秒，改动 1 个文件", now: false });
    expect(voice({ duration: "3 秒" })).toEqual({ text: "已完成，用了 3 秒", now: false });
    expect(voice({})).toEqual({ text: "已完成", now: false });
    expect(voice({ duration: "16s", files: 2 }, "en")).toEqual({ text: "Done in 16s, 2 files changed", now: false });
    expect(voice({ duration: "16s", files: 1 }, "en")?.text).toBe("Done in 16s, 1 file changed");
  });

  it("says what plan mode held back, so a plan turn does not sound like finished work", () => {
    expect(voice({ duration: "5 秒", held: 2 })).toEqual({ text: "已完成，用了 5 秒，2 项计划档没有执行", now: false });
    expect(voice({ held: 1 }, "en")).toEqual({ text: "Done, 1 not run in plan mode", now: false });
    const refused = { id: "c1", name: "write_file", args: {}, result: { is_error: true, text: "Plan mode is on: writing is held until the plan is approved." } };
    const ran = { id: "c2", name: "read_file", args: {}, result: { text: "ok" } };
    const turns = [{ calls: [refused, ran] }, { calls: [refused] }] as unknown as Exchange["turns"];
    const stats = { calls: 3, failed: 2, files: 0, tools: {} };
    expect(runEndOf(undefined, { stats, turns }).held).toBe(2);
    expect(runEndOf(undefined, { stats, turns: [{ calls: [ran] }] as unknown as Exchange["turns"] })).not.toHaveProperty("held");
  });

  it("says an error at once, with the reason and that it can be retried", () => {
    expect(voice({ reason: "transport_error", duration: "4 秒" })).toEqual({ text: "出错停下了：模型连接断开。可以重试", now: true });
    expect(runEndKind("tool_protocol")).toBe("error");
    expect(runEndKind("not_started")).toBe("error");
  });

  it("announces an unsent step separately from an interruption, without suggesting a replay", () => {
    expect(voice({ reason: "computer_decision" })).toEqual({ text: "下一步电脑操作未发送", now: true });
    expect(voice({ reason: "computer_control" })).toEqual({ text: "电脑控制已中断", now: true });
  });

  it("says a stop at a limit at once, without saying it stopped twice", () => {
    expect(voice({ reason: "turn_limit" })).toEqual({ text: "停下了：达到轮数上限", now: true });
    expect(voice({ reason: "stagnation" })).toEqual({ text: "多次没有进展，已停下", now: true });
  });

  it("says a run the person stopped quietly, and nothing for one waiting on them", () => {
    expect(voice({ reason: "aborted", duration: "9 秒" })).toEqual({ text: "已停止", now: false });
    expect(voice({ reason: "waiting_human" })).toBeNull();
  });

  it("takes the length and the files from the exchange the run answered", () => {
    const stats = { calls: 2, failed: 0, files: 1, tools: {} };
    expect(voice(runEndOf("completed", { startedAt: 1_000, endedAt: 17_400, stats }, "zh-CN"))).toEqual({ text: "已完成，用了 16 秒，改动 1 个文件", now: false });
    expect(voice(runEndOf("transport_error", { startedAt: 0, endedAt: 56_000, stats: { ...stats, files: 0 } }, "zh-CN"))?.now).toBe(true);
    // Under a second, or with no times, the length is left out.
    expect(runEndOf(undefined, { startedAt: 0, endedAt: 400, stats }).duration).toBe("");
    expect(runEndOf(undefined, undefined)).toEqual({ reason: undefined, duration: "", files: undefined });
  });

  it("treats a reason it does not know as a normal end", () => {
    expect(runEndKind("something_new")).toBe("done");
    expect(runEndKind(undefined)).toBe("done");
  });

  it("has every sentence in every language, with no separator or placeholder left in", () => {
    const ends: RunEnd[] = [{ duration: "5", files: 1 }, { duration: "5", files: 3 }, {}, { reason: "aborted" }, { reason: "transport_error" }, { reason: "computer_decision" }, { reason: "computer_control" }, { reason: "turn_limit" }];
    for (const locale of SUPPORTED_LOCALES) for (const end of ends) {
      const text = voice(end, locale)!.text;
      expect(text, `${locale} ${JSON.stringify(end)}`).not.toMatch(/[|{}]|a11y\.|activityRun\./);
    }
  });
});

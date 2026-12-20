import { describe, expect, it } from "vitest";
import type { Exchange } from "./exchanges";
import type { TurnItem } from "./timeline";
import { draftAnswerIds } from "./draftAnswers";

const turn = (id: string, text: string, calls = 0): TurnItem => ({
  kind: "turn", id, index: 1, thinking: "", text, streaming: false,
  calls: Array.from({ length: calls }, (_, i) => ({ callId: `${id}-c${i}`, name: "bash", args: {}, running: false, orphaned: false })),
});
const exchange = (turns: TurnItem[], notices: { text: string; afterTurnId?: string }[]): Pick<Exchange, "turns" | "notices" | "answer"> => ({
  turns, answer: [...turns].reverse().find(item => item.text.trim()),
  notices: notices.map((notice, index) => ({ kind: "notice" as const, id: `n${index}`, ...notice })),
});

describe("an answer the run went on from", () => {
  it("is the text the host's nudge followed, when a later answer exists", () => {
    const ex = exchange(
      [turn("m1", "改好了，两处都处理了。"), turn("m2", "", 1), turn("m3", "核对过了：测试通过，两处都改好了。")],
      [{ text: "[pogo] Completion audit: before you finish, verify…", afterTurnId: "m1" }],
    );
    expect([...draftAnswerIds(ex)]).toEqual(["m1"]);
  });

  it("is not the answer the run ended on, nor a step that called tools, nor text no nudge followed", () => {
    // The nudge came after the last answer and nothing followed: it is the answer.
    expect(draftAnswerIds(exchange([turn("m1", "改好了。")], [{ text: "[pogo] Completion audit: …", afterTurnId: "m1" }])).size).toBe(0);
    // A turn that also called a tool was a step, not an answer.
    expect(draftAnswerIds(exchange([turn("m1", "先跑测试", 1), turn("m2", "好了")], [{ text: "[pogo] Your task list still has…", afterTurnId: "m1" }])).size).toBe(0);
    // Ordinary text between steps.
    expect(draftAnswerIds(exchange([turn("m1", "先看结构"), turn("m2", "", 1), turn("m3", "结论")], [])).size).toBe(0);
    // A person's own note is not the host's.
    expect(draftAnswerIds(exchange([turn("m1", "改好了"), turn("m2", "又改了")], [{ text: "顺便把 README 也改了", afterTurnId: "m1" }])).size).toBe(0);
  });
});

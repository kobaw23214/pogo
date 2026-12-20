import { describe, expect, it } from "vitest";
import { i18n } from "@/i18n";
import { composerHintKey, nextStepText } from "./composerText";

const idle = { gates: 0, risky: false, question: false, draftEmpty: true, busy: false };
const say = (key: string, n = 1) => i18n.global.t(`agentView.composer.${key}`, { n, name: "代码讲解" }, { plural: n, locale: "zh-CN" });

describe("the next step offered in the empty composer", () => {
  const chip = { title: "继续找照片", prompt: "继续找照片，找三张不同角度的" };
  const offer = { chip, draftEmpty: true, busy: false, waiting: false, dismissed: false };

  it("is the first follow-up's prompt while the box is empty and nothing waits", () => {
    expect(nextStepText(offer)).toBe("继续找照片，找三张不同角度的");
    expect(nextStepText({ ...offer, chip: { title: "只有标题" } })).toBe("只有标题");
  });

  it("is nothing without a follow-up, with something drafted, during a run, with a card waiting, or once put away", () => {
    expect(nextStepText({ ...offer, chip: null })).toBe("");
    expect(nextStepText({ ...offer, draftEmpty: false })).toBe("");
    expect(nextStepText({ ...offer, busy: true })).toBe("");
    expect(nextStepText({ ...offer, waiting: true })).toBe("");
    expect(nextStepText({ ...offer, dismissed: true })).toBe("");
  });

  it("names its key in the line under the composer, and is read as the box's description", () => {
    expect(say("hintNextStep")).toBe("Tab 填入建议");
    expect(i18n.global.t("agentView.composer.nextStepDesc", { text: "继续找照片" }, { locale: "zh-CN" })).toBe("建议：继续找照片，按 Tab 填入");
    // Said once it is filled in: the focus stays put, so nothing else tells a screen reader.
    expect(i18n.global.t("agentView.composer.nextStepFilled", { text: "继续找照片" }, { locale: "zh-CN" })).toBe("已填入：继续找照片");
  });
});

describe("the line under the composer", () => {
  it("names what Enter does with a message when nothing is waiting", () => {
    expect(composerHintKey(idle)).toBe("hint");
    expect(composerHintKey({ ...idle, busy: true })).toBe("hintBusy");
    expect(say("hintBusy")).toBe("Enter 追发 · Shift+Enter 换行");
  });

  it("names the card's keys while a confirmation waits and the box is empty", () => {
    expect(composerHintKey({ ...idle, busy: true, gates: 1 })).toBe("hintGate");
    expect(say("hintGate")).toBe("有一条确认在等你 · Enter 允许 · Esc 拒绝 · Shift+Tab 到确认卡上看细节");
    expect(say("hintGate", 3)).toBe("有 3 条确认在等你 · Enter 允许 · Esc 拒绝 · Shift+Tab 到确认卡上看细节");
    // A risky one: Enter declines, and the line must not promise otherwise.
    expect(composerHintKey({ ...idle, busy: true, gates: 1, risky: true })).toBe("hintGateRisky");
    expect(say("hintGateRisky")).toContain("Enter 或 Esc 拒绝");
    expect(say("hintGateRisky")).not.toContain("允许");
  });

  it("does not promise Enter to the card once something is drafted", () => {
    const key = composerHintKey({ ...idle, busy: true, gates: 1, draftEmpty: false });
    expect(key).toBe("hintGateDraft");
    expect(say(key)).toBe("有一条确认在等你 · Shift+Tab 到确认卡上处理 · Enter 发送你写的这句");
    // Risky or not makes no difference then: Enter is the draft's.
    expect(composerHintKey({ ...idle, busy: true, gates: 2, risky: true, draftEmpty: false })).toBe("hintGateDraft");
  });

  it("points at a question with the one key that reaches it, after any confirmation", () => {
    expect(composerHintKey({ ...idle, busy: true, question: true })).toBe("hintQuestion");
    expect(say("hintQuestion")).toBe("有一个问题在等你 · Shift+Tab 到问题上回答");
    // A plan waiting there is a decision, not a question.
    expect(composerHintKey({ ...idle, busy: true, question: true, plan: true })).toBe("hintPlan");
    expect(say("hintPlan")).toBe("有一份计划在等你决定 · Shift+Tab 到计划上");
    // A confirmation still comes first, plan or not.
    expect(composerHintKey({ ...idle, gates: 1, question: true, plan: true })).toBe("hintGate");
    expect(composerHintKey({ ...idle, busy: true, question: true, gates: 1 })).toBe("hintGate");
  });
});

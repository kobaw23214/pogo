import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import SideQuestionPanel from "./SideQuestionPanel.vue";
import { attr, renderWithWords, textOf } from "./markupTesting";

// The side question's panel as it opens (parity 4): what it is and is not, a
// question to ask with one click, and a field to ask in. Asking, answering
// and closing are walked through in the trial's e2e (walkthrough "side-question").

beforeEach(() => { setLocale("zh-CN"); });

describe("the side question, opened", () => {
  it("says what it is not, offers one question, and has a field to ask in", async () => {
    const html = await renderWithWords(SideQuestionPanel, { modelValue: true, sessionId: "s1" });
    expect(textOf(html)).toBe("旁问 不进对话记录，Agent 也看不到 问进展、改了什么、为什么这样做。关掉就丢，不打断 Agent。 刚才做了什么？");
    const region = openingTags(html, "section")[0];
    expect(attr(region, "role")).toBe("region");
    expect(attr(region, "aria-label")).toBe("旁问");
    const field = openingTags(html, "textarea")[0];
    expect(attr(field, "aria-label")).toBe("问一句这场对话的事…");
    expect(attr(field, "maxlength")).toBe("2000");
    // Its buttons have names; the icons are not read out.
    const names = openingTags(html, "button").map((tag) => attr(tag, "aria-label")).filter(Boolean);
    expect(names).toEqual(["关闭旁问", "问"]);
  });

  it("speaks the reader's language", async () => {
    setLocale("en");
    const html = await renderWithWords(SideQuestionPanel, { modelValue: true, sessionId: "s1" });
    expect(textOf(html)).toContain("What did it just do?");
    expect(textOf(html)).toContain("Not kept in the conversation; the Agent never sees it");
  });
});

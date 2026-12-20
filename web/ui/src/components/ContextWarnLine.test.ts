import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import ContextRing from "./ContextRing.vue";
import ContextWarnLine from "./ContextWarnLine.vue";
import { attr, renderWithWords, textOf } from "./markupTesting";

beforeEach(() => { setLocale("zh-CN"); });

describe("the line above the input when the context is nearly full", () => {
  it("says what is about to happen and offers both ways out", async () => {
    const html = await renderWithWords(ContextWarnLine, { percent: 93 });
    expect(attr(openingTags(html, "div")[0], "role")).toBe("status");
    expect(textOf(html)).toBe("上下文快满了，再聊几轮会自动压缩 现在压缩 开新会话");
    expect(openingTags(html, "button")).toHaveLength(2);
  });

  it("does not promise what will not happen when nothing compacts by itself", async () => {
    const html = await renderWithWords(ContextWarnLine, { percent: 93, automatic: false });
    expect(textOf(html)).toContain("上下文快满了，压缩一下或者开个新会话，不然这一轮可能跑不完");
  });

  it("cannot compact while a run is going, and says it is compacting while it is", async () => {
    const busy = openingTags(await renderWithWords(ContextWarnLine, { percent: 93, busy: true }), "button")[0]!;
    expect(busy).toContain("disabled");
    const compacting = openingTags(await renderWithWords(ContextWarnLine, { percent: 93, compacting: true }), "button")[0]!;
    expect(attr(compacting, "aria-busy")).toBe("true");
  });
});

describe("the ring", () => {
  it("is decoration beside a number that says the same", async () => {
    const html = await renderWithWords(ContextRing, { percent: 50 });
    const svg = openingTags(html, "svg")[0];
    expect(attr(svg, "aria-hidden")).toBe("true");
    expect(attr(svg, "width")).toBe("14");
    expect(html).toMatch(/stroke-dasharray="17\.28 34\.56"/);
  });
});

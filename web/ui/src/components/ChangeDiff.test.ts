import { setLocale } from "@/i18n";
import { beforeEach, describe, expect, it } from "vitest";
import { openingTags } from "./base/testing";
import { attr, renderWithWords, textOf } from "./markupTesting";
import ChangeDiff from "./ChangeDiff.vue";
import { parseDisplayDiff } from "@/agent/displayDiff";

beforeEach(() => setLocale("zh-CN"));

describe("a difference, drawn", () => {
  it("is number, sign and text per line, and can be reached to scroll", async () => {
    const html = await renderWithWords(ChangeDiff, { lines: parseDisplayDiff(" 1 a\n-2 b\n+2 c\n   … 12 unchanged line(s)"), label: "README.md 的改动" });
    const rows = openingTags(html, "div").find((tag) => attr(tag, "role") === "group");
    expect(attr(rows, "tabindex")).toBe("0");
    expect(attr(rows, "aria-label")).toBe("README.md 的改动");
    expect(textOf(html)).toBe("1 a 2 − b 2 + c 12 行没有变化");
    expect(html).toMatch(/class="del line"/);
    expect(html).toMatch(/class="add line"/);
  });

  it("starts folded when long and says how much more there is", async () => {
    const lines = parseDisplayDiff(Array.from({ length: 50 }, (_, i) => `+${i + 1} line`).join("\n"));
    const html = await renderWithWords(ChangeDiff, { lines, label: "x", collapseOver: 40 });
    expect(textOf(html)).toContain("再显示 10 行");
    expect(html).not.toContain(">41<");
    expect(attr(openingTags(html, "button")[0], "aria-expanded")).toBe("false");
  });
});

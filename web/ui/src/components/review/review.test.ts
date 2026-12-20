import { beforeEach, describe, expect, it } from "vitest";
import { computed, defineComponent, h, provide, type Component } from "vue";
import { setLocale } from "@/i18n";
import { openingTags } from "@/components/base/testing";
import { parseDisplayDiff } from "@/agent/displayDiff";
import { addReviewComment, clearReviewComments, reviewActionsKey } from "@/agent/reviewComments";
import ChangeDiff from "../ChangeDiff.vue";
import SideBySideDiff from "../SideBySideDiff.vue";
import ReviewSubmitBar from "./ReviewSubmitBar.vue";
import { attr, renderWithWords, textOf } from "../markupTesting";

// Comments on the changes, line by line (parity list #5), as the right panel
// draws them: a "+" against each line that can take one, the comments under
// their lines, and the bar that sends them.

beforeEach(() => {
  setLocale("zh-CN");
  clearReviewComments("s1");
});

/** The component on a page that can send comments (or cannot). */
function onPage(component: Component, canComment = true): Component {
  return defineComponent({
    inheritAttrs: false,
    setup(_, { attrs }) {
      provide(reviewActionsKey, { canComment: computed(() => canComment), submit: async () => true });
      return () => h(component, attrs);
    },
  });
}

const diff = parseDisplayDiff(" 1 import x\n-2 export function login(user) {\n+2 export function login(user: string) {\n 3   return x;\n… 4 unchanged line(s)");
const review = { sessionId: "s1", path: "src/auth.ts" };
const addButtons = (html: string) => openingTags(html, "button").filter((tag) => tag.includes("review-add"));

describe("a difference that takes comments", () => {
  it("puts a named “+” on each line of the file, kept or removed, and none on a fold", async () => {
    const html = await renderWithWords(onPage(ChangeDiff), { lines: diff, label: "改动：auth.ts", review });
    expect(addButtons(html).map((tag) => attr(tag, "aria-label"))).toEqual([
      "在第 1 行写评论", "在删去的第 2 行写评论", "在第 2 行写评论", "在第 3 行写评论",
    ]);
  });

  it("has one of them in the tab order: the arrows go between the lines", async () => {
    const html = await renderWithWords(onPage(ChangeDiff), { lines: diff, label: "改动：auth.ts", review });
    expect(addButtons(html).map((tag) => attr(tag, "tabindex"))).toEqual(["0", "-1", "-1", "-1"]);
    expect(addButtons(html).every((tag) => attr(tag, "type") === "button")).toBe(true);
  });

  it("offers none without a conversation, or on a page that cannot send them", async () => {
    expect(addButtons(await renderWithWords(onPage(ChangeDiff), { lines: diff, label: "x" }))).toEqual([]);
    expect(addButtons(await renderWithWords(onPage(ChangeDiff, false), { lines: diff, label: "x", review }))).toEqual([]);
    expect(addButtons(await renderWithWords(ChangeDiff, { lines: diff, label: "x", review }))).toEqual([]);
  });

  it("shows a comment under the line it was written on, the removed line apart from the kept one", async () => {
    addReviewComment("s1", { path: "src/auth.ts", side: "old", line: 2, text: "export function login(user) {" }, "旧的签名要留着兼容");
    addReviewComment("s1", { path: "src/other.ts", side: "new", line: 2, text: "export function login(user: string) {" }, "别的文件的");
    const html = await renderWithWords(onPage(ChangeDiff), { lines: diff, label: "x", review });
    const text = textOf(html);
    // Highlight spans touch inside identifiers and punctuation. Read their
    // actual text without introducing whitespace between tokens.
    expect(html.replace(/<[^>]*>/g, "")).toContain("export function login(user) {旧的签名要留着兼容");
    expect(text).not.toContain("别的文件的");
    expect(openingTags(html, "button").filter((tag) => /aria-label="(改这条评论|删除这条评论)"/.test(tag))).toHaveLength(2);
  });

  it("takes them side by side too: a removed line on the left, the others on the right", async () => {
    const patch = "--- a/src/auth.ts\n+++ b/src/auth.ts\n@@ -1,3 +1,3 @@\n import x\n-export function login(user) {\n+export function login(user: string) {\n   return x;\n";
    const html = await renderWithWords(onPage(SideBySideDiff), { patch, review });
    expect(addButtons(html).map((tag) => attr(tag, "aria-label"))).toEqual([
      "在第 1 行写评论", "在删去的第 2 行写评论", "在第 2 行写评论", "在第 3 行写评论",
    ]);
  });
});

describe("the comments waiting to be sent", () => {
  it("are counted at the foot with the way to send them and the way to drop them", async () => {
    addReviewComment("s1", { path: "src/auth.ts", side: "new", line: 2, text: "x" }, "一");
    addReviewComment("s1", { path: "src/auth.ts", side: "new", line: 3, text: "y" }, "二");
    const html = await renderWithWords(onPage(ReviewSubmitBar), { sessionId: "s1" });
    expect(textOf(html)).toBe("2 条评论待发送 清空评论 发给 Agent");
    expect(openingTags(html, "span").some((tag) => attr(tag, "role") === "status")).toBe(true);
  });

  it("say nothing when there are none, or on a page that cannot send them", async () => {
    expect(await renderWithWords(onPage(ReviewSubmitBar), { sessionId: "s1" })).not.toContain("review-bar");
    addReviewComment("s1", { path: "a", side: "new", line: 1, text: "x" }, "一");
    expect(await renderWithWords(onPage(ReviewSubmitBar, false), { sessionId: "s1" })).not.toContain("review-bar");
    expect(await renderWithWords(onPage(ReviewSubmitBar), { sessionId: "s2" })).not.toContain("review-bar");
  });

  it("are counted in each language's own way", async () => {
    addReviewComment("s1", { path: "a", side: "new", line: 1, text: "x" }, "一");
    setLocale("en");
    expect(textOf(await renderWithWords(onPage(ReviewSubmitBar), { sessionId: "s1" }))).toBe("1 comment ready to send Clear comments Send to agent");
    addReviewComment("s1", { path: "a", side: "new", line: 2, text: "y" }, "二");
    setLocale("de");
    expect(textOf(await renderWithWords(onPage(ReviewSubmitBar), { sessionId: "s1" }))).toBe("2 Kommentare noch nicht gesendet Kommentare verwerfen An Agent senden");
  });
});

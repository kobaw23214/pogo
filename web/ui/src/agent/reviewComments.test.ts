import { beforeEach, describe, expect, it } from "vitest";
import {
  COMMENTS_MAX, COMMENT_MAX, addReviewComment, anchorKey, clearReviewComments, removeReviewComment, reviewComments,
  reviewMessage, updateReviewComment, removeReviewedDrafts, type ReviewComment,
} from "./reviewComments";

// Comments on the changes, line by line (parity list #5): kept per
// conversation until sent, and sent as one message that says, for each, the
// file, the line, the line itself and the comment.

const words = {
  head: (n: number) => `请按下面这 ${n} 条对改动的评论修改：`,
  at: (c: ReviewComment) => (c.side === "old" ? `${c.path} 原来的第 ${c.line} 行（这一行已删去）` : `${c.path} 第 ${c.line} 行`),
  emptyLine: "（空行）",
};

beforeEach(() => {
  clearReviewComments("s1");
  clearReviewComments("s2");
});

describe("the comments a conversation holds", () => {
  it("keeps feedback on identical lines in different turns separate, including edits made during send", () => {
    const line = { path: "index.html", side: "new" as const, line: 8, text: "<h1>Title</h1>" };
    const first = addReviewComment("s1", { ...line, turnId: "u1" }, "Keep")!;
    const second = addReviewComment("s1", { ...line, turnId: "u2" }, "Change")!;
    expect(anchorKey(first)).not.toEqual(anchorKey(second));
    const sent = [...reviewComments("s1")];
    updateReviewComment("s1", second.id, "Keep the heading, change its size");
    removeReviewedDrafts("s1", sent);
    expect(reviewComments("s1")).toMatchObject([{ turnId: "u2", body: "Keep the heading, change its size" }]);
  });
  it("keeps each conversation's own, in the order they were written", () => {
    addReviewComment("s1", { path: "src/a.ts", side: "new", line: 12, text: "export function login() {" }, "这里别改接口");
    addReviewComment("s2", { path: "b.md", side: "new", line: 1, text: "# 标题" }, "标题太长");
    addReviewComment("s1", { path: "./src/a.ts", side: "old", line: 30, text: "return token;" }, " 这一行要留着 ");
    expect(reviewComments("s1").map((c) => [c.path, c.side, c.line, c.body])).toEqual([
      ["src/a.ts", "new", 12, "这里别改接口"],
      ["src/a.ts", "old", 30, "这一行要留着"],
    ]);
    expect(reviewComments("s2")).toHaveLength(1);
    expect(reviewComments(null)).toEqual([]);
  });

  it("refuses a blank comment, cuts a long one, and stops at the most one message should carry", () => {
    const at = { path: "a.ts", side: "new" as const, line: 1, text: "x" };
    expect(addReviewComment("s1", at, "  \n ")).toBeNull();
    expect(addReviewComment("s1", at, "长".repeat(COMMENT_MAX + 50))!.body).toHaveLength(COMMENT_MAX);
    for (let i = 1; i < COMMENTS_MAX; i++) expect(addReviewComment("s1", { ...at, line: i + 1 }, `第 ${i} 条`)).not.toBeNull();
    expect(reviewComments("s1")).toHaveLength(COMMENTS_MAX);
    expect(addReviewComment("s1", { ...at, line: 999 }, "再多一条")).toBeNull();
  });

  it("rewrites one, removes one when it is rewritten blank, and clears them all", () => {
    const a = addReviewComment("s1", { path: "a.ts", side: "new", line: 1, text: "x" }, "一")!;
    const b = addReviewComment("s1", { path: "a.ts", side: "new", line: 2, text: "y" }, "二")!;
    updateReviewComment("s1", a.id, "改过的一");
    expect(reviewComments("s1").map((c) => c.body)).toEqual(["改过的一", "二"]);
    updateReviewComment("s1", b.id, "   ");
    expect(reviewComments("s1").map((c) => c.id)).toEqual([a.id]);
    removeReviewComment("s1", a.id);
    expect(reviewComments("s1")).toEqual([]);
    addReviewComment("s1", { path: "a.ts", side: "new", line: 3, text: "z" }, "三");
    clearReviewComments("s1");
    expect(reviewComments("s1")).toEqual([]);
  });

  it("puts the same line of a file in two views under one key, and a removed line apart from a kept one", () => {
    const kept = { path: "src/a.ts", side: "new" as const, line: 5, text: "x" };
    expect(anchorKey(kept)).toBe(anchorKey({ ...kept, path: "./src/a.ts" }));
    expect(anchorKey(kept)).not.toBe(anchorKey({ ...kept, side: "old" }));
    expect(anchorKey(kept)).not.toBe(anchorKey({ ...kept, text: "y" }));
  });
});

describe("the message they are sent as", () => {
  it("says, for each, the file, the line, the line itself and the comment — by file, then down the file", () => {
    addReviewComment("s1", { path: "src/b.ts", side: "new", line: 40, text: "  const retries = 3;  " }, "改成 5");
    addReviewComment("s1", { path: "src/a.ts", side: "new", line: 12, text: "export function login(user: string) {" }, "这里别改接口");
    addReviewComment("s1", { path: "src/b.ts", side: "old", line: 8, text: "return token;" }, "这一行要留着\n删掉它调用方会出错");
    addReviewComment("s1", { path: "src/b.ts", side: "new", line: 3, text: "" }, "这里要空两行");
    expect(reviewMessage(reviewComments("s1"), words)).toBe([
      "请按下面这 4 条对改动的评论修改：",
      "1. src/b.ts 第 3 行\n   > （空行）\n   这里要空两行",
      "2. src/b.ts 原来的第 8 行（这一行已删去）\n   > return token;\n   这一行要留着\n   删掉它调用方会出错",
      "3. src/b.ts 第 40 行\n   >   const retries = 3;\n   改成 5",
      "4. src/a.ts 第 12 行\n   > export function login(user: string) {\n   这里别改接口",
    ].join("\n\n"));
  });

  it("quotes a long line by its start, not whole", () => {
    addReviewComment("s1", { path: "min.js", side: "new", line: 1, text: "x".repeat(500) }, "别压缩");
    const message = reviewMessage(reviewComments("s1"), words);
    expect(message).toContain(`> ${"x".repeat(200)}…`);
    expect(message).not.toContain("x".repeat(201));
  });
});

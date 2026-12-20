import { describe, expect, it } from "vitest";
import { narrow, PALETTE_FOUND_MAX, paletteGroups, paletteScore, plainQuote, quoteAround, type PaletteItem } from "./commandPalette";

// Walkthrough 25: the sidebar's search results quote what was said the way the
// palette does, without Markdown's marks in the line.
describe("a quoted passage", () => {
  it("is read without a heading's marks, backticks and stars, on one line", () => {
    expect(plainQuote("## 很长的回答\n### 第 1 节 用 `pnpm build` **打包**")).toBe("很长的回答 第 1 节 用 pnpm build 打包");
    expect(plainQuote("issue #12 stays")).toBe("issue #12 stays");
  });
});

const item = (id: string, label = id): PaletteItem => ({ id, label });

describe("narrowing the palette", () => {
  it("puts words found in order ahead of letters scattered through a title", () => {
    expect(paletteScore("登录", "梳理登录模块的调用链")).toBeGreaterThan(paletteScore("登录", "登记一下录音")!);
    expect(paletteScore("par", "parse_args 的边界")).toBeGreaterThan(paletteScore("par", "compare parts")!);
    expect(paletteScore("xyz", "解释 parse_args")).toBeNull();
    expect(paletteScore("", "anything")).toBe(0);
  });

  it("shows the first few as they come with nothing typed, and the best matches once something is", () => {
    const items = ["a1", "b2", "c3", "d4", "e5", "f6"].map((id) => item(id));
    expect(narrow("", items, 5, 8).map((x) => x.id)).toEqual(["a1", "b2", "c3", "d4", "e5"]);
    expect(narrow("3", items, 5, 8).map((x) => x.id)).toEqual(["c3"]);
  });

  it("filters sessions and actions together and drops a group left empty", () => {
    const sessions = { id: "sessions", heading: "会话", items: [item("s1", "评估这个工作区"), item("s2", "梳理登录模块")] };
    const actions = { id: "actions", heading: "操作", items: [item("newSession", "新会话"), item("theme", "换一套皮肤")] };
    expect(paletteGroups("", sessions, actions).map((g) => g.items.length)).toEqual([2, 2]);
    expect(paletteGroups("皮肤", sessions, actions).map((g) => g.id)).toEqual(["actions"]);
    expect(paletteGroups("登录", sessions, actions).map((g) => g.id)).toEqual(["sessions"]);
    expect(paletteGroups("会话", sessions, actions).flatMap((g) => g.items.map((x) => x.id))).toEqual(["newSession"]);
    expect(paletteGroups("zzz", sessions, actions)).toEqual([]);
  });

  it("lists sessions found by what was said in them after those found by name, and before the actions", () => {
    const sessions = { id: "sessions", heading: "会话", items: [item("s1", "评估这个工作区"), item("s2", "梳理登录模块")] };
    const actions = { id: "actions", heading: "操作", items: [item("newSession", "新会话")] };
    const found = { id: "found", heading: "会话里说过的", items: [{ ...item("s2", "梳理登录模块"), quote: "登录失败时会重试三次" }, { ...item("s3", "周报"), quote: "登录模块这周改完了" }] };
    // s2 is already there by its name; s3 is found by what was said.
    expect(paletteGroups("登录", sessions, actions, found).map((g) => [g.id, g.items.map((x) => x.id)])).toEqual([["sessions", ["s2"]], ["found", ["s3"]]]);
    // Nothing typed: nothing was searched, whatever the owner still holds.
    expect(paletteGroups("", sessions, actions, found).map((g) => g.id)).toEqual(["sessions", "actions"]);
    // What no name answers is still found by what was said.
    expect(paletteGroups("重试三次", sessions, actions, found).map((g) => [g.id, g.items.map((x) => x.id)])).toEqual([["found", ["s2", "s3"]]]);
    const many = { ...found, items: Array.from({ length: 9 }, (_, i) => ({ ...item(`f${i}`, `会话 ${i}`), quote: "说过 zzz" })) };
    expect(paletteGroups("zzz", sessions, actions, many)[0]!.items).toHaveLength(PALETTE_FOUND_MAX);
  });

  it("cuts a quoted passage so the match is near the front, without Markdown's marks", () => {
    expect(quoteAround("十二步都做完了：结构清楚，入口在 `src/app.py`。", "入口")).toBe("十二步都做完了：结构清楚，入口在 src/app.py。");
    expect(quoteAround("## 很长的回答\n\n下面一共 24 节，每节两段。 ### 第 1 节 这一段用来测很长的回答：正文要保持合适的行宽", "行宽", 6)).toBe("…要保持合适的行宽");
    expect(quoteAround("**结论**：可以上线", "结论")).toBe("结论：可以上线");
    expect(quoteAround("没有这个词", "别的")).toBe("没有这个词");
  });
});

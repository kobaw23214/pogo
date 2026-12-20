import { beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { TodoItem, TodoStatus } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "../base/testing";
import TodoResult from "./TodoResult.vue";

const item = (task: string, status: TodoStatus): TodoItem => ({ task, status });
const render = async (todos: TodoItem[] | null, previous?: TodoItem[]) =>
  tidy(await renderToString(createSSRApp({ render: () => h(TodoResult, { details: { todos }, previous }) }).use(i18n)));
/** Each item as one line of its words, the way it reads: the state's mark left out. */
const lines = (html: string) => [...html.matchAll(/<li[^>]*>([\s\S]*?)<\/li>/g)]
  .map((m) => m[1].replace(/<span[^>]*todo-mark[^>]*>[\s\S]*?<\/span>/, "").replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim());

beforeEach(() => setLocale("zh-CN"));

describe("a task-list update, opened", () => {
  it("shows the list it left and, beside each item it changed, from what to what", async () => {
    const html = await render(
      [item("读接口文档", "completed"), item("拿线上真实值核对", "blocked"), item("写检查清单 README", "in_progress")],
      [item("读接口文档", "completed"), item("拿线上真实值核对", "in_progress"), item("写检查清单 README", "pending")],
    );
    expect(lines(html)).toEqual(["读接口文档", "拿线上真实值核对 进行中 → 受阻", "写检查清单 README 待开始 → 进行中"]);
    // The new state in its own ink; the unchanged item steps back.
    expect(html).toMatch(/class="blocked to"[^>]*>受阻</);
    expect(html).toMatch(/<li class="completed"/);
    expect(html).toMatch(/<li class="blocked changed"/);
  });

  it("marks what was added, and keeps what was dropped at the end, struck through", async () => {
    const html = await render([item("a", "completed"), item("new", "pending")], [item("a", "completed"), item("old", "in_progress")]);
    expect(lines(html)).toEqual(["a", "new 新增", "old 移除"]);
    expect(html).toMatch(/<li class="changed removed"/);
  });

  it("is just the list when it starts the plan", async () => {
    const html = await render([item("a", "in_progress"), item("b", "pending")]);
    expect(lines(html)).toEqual(["a", "b"]);
    expect(html).not.toContain("compared");
    expect(html).not.toContain("change");
  });

  it("names each item's state for a screen reader, since the shape says nothing to one", async () => {
    const html = await render([item("a", "completed"), item("b", "blocked")]);
    expect(html).toMatch(/role="img" aria-label="已完成"/);
    expect(html).toMatch(/role="img" aria-label="受阻"/);
    // Nothing on a record of an update moves.
    expect(html).not.toContain("pg-dot");
  });

  it("shows what a clear took away", async () => {
    expect(lines(await render(null, [item("a", "completed"), item("b", "pending")]))).toEqual(["a 移除", "b 移除"]);
  });

  it("says it in English too", async () => {
    setLocale("en");
    expect(lines(await render([item("a", "completed"), item("b", "pending")], [item("a", "in_progress")]))).toEqual(["a In progress → Completed", "b Added"]);
  });
});

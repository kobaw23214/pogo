import { readFileSync } from "node:fs";
import { beforeEach, describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { TodoItem, TodoStatus } from "@/api/types";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "./base/testing";
import TodoBar from "./TodoBar.vue";

const item = (task: string, status: TodoStatus): TodoItem => ({ task, status });
const render = async (todos: TodoItem[], busy = false) => tidy(await renderToString(createSSRApp({ render: () => h(TodoBar, { todos, busy }) }).use(i18n)));
const words = (html: string) => html.replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim();
const segments = (html: string) => [...html.matchAll(/class="([^"]*\bseg\b[^"]*)"/g)].map((m) => m[1].split(" ").filter((c) => c !== "seg").join(" "));

beforeEach(() => setLocale("zh-CN"));

describe("the plan above the composer", () => {
  it("draws one segment per step, each in its state", async () => {
    const html = await render([item("a", "completed"), item("b", "in_progress"), item("c", "pending"), item("d", "blocked"), item("e", "cancelled")], true);
    expect(segments(html)).toEqual(["done", "live", "todo", "blocked", "cancelled"]);
  });

  it("fills a done step with the skin's success colour and only half of the live one", () => {
    // A done step was the regular ink: near white on a dark skin, where it read
    // as an empty one (user, 2026-12-04).
    const style = readFileSync(new URL("./TodoBar.vue", import.meta.url), "utf8").split("<style")[1];
    expect(style).toMatch(/&\.done \{\s*background: var\(--el-color-success\);/);
    expect(style).toMatch(/&\.live \{\s*background: linear-gradient\(90deg, var\(--el-color-primary\) 50%, var\(--el-fill-color-dark\) 50%\);/);
    expect(style).not.toContain("--el-text-color-regular);\n  }\n\n  &.live");
  });

  it("names the step being worked on, with a quiet count of what is blocked", async () => {
    const html = await render([item("first", "blocked"), item("second", "in_progress"), item("third", "pending")], true);
    expect(words(html)).toContain("second 1 项受阻 0 / 3");
    expect(html).toContain("pg-dot");
    expect(html).not.toContain("等你决定");
  });

  it("puts a run that ended with a blocked step to the person, without an alarm", async () => {
    // The bar the user sent (2026-12-04): "! 没有进行中的步骤 · 1 项受阻 · 2/3".
    const html = await render([item("读接口文档", "completed"), item("拿线上真实值核对", "blocked"), item("写 README", "completed")]);
    expect(words(html)).toContain("拿线上真实值核对 等你决定 2 / 3");
    expect(html).toContain('class="held ring"');
    expect(html).toMatch(/class="ask badge"[^>]*>等你决定</);
    expect(html).not.toContain("没有进行中的步骤");
    expect(html).not.toContain("1 项受阻");
    expect(html).not.toContain(">!<");
    expect(html).not.toContain("warn");
  });

  it("counts several blocked steps, and waits for the answer to finish before asking", async () => {
    expect(words(await render([item("a", "blocked"), item("b", "blocked"), item("c", "completed")]))).toContain("2 项受阻 等你决定 1 / 3");
    const answering = await render([item("a", "completed"), item("b", "blocked")], true);
    expect(words(answering)).toContain("b 1 / 2");
    expect(answering).not.toContain("等你决定");
    expect(answering).not.toContain("1 项受阻");
  });

  it("calls a plan finished when every step is done or dropped", async () => {
    const all = await render([item("a", "completed"), item("b", "completed"), item("c", "completed")], true);
    expect(words(all)).toContain("3 步全部完成");
    expect(all).toContain("tick");
    const dropped = await render([item("a", "completed"), item("b", "cancelled"), item("c", "completed")], true);
    expect(words(dropped)).toContain("完成 2 步 · 取消 1 步");
    expect(dropped).not.toContain("没有进行中的步骤");
    // Nothing completed at all is not a success.
    const none = await render([item("a", "cancelled"), item("b", "cancelled")], true);
    expect(words(none)).toContain("没有进行中的步骤");
    expect(none).not.toContain("tick");
  });

  it("does not draw a plan that was already finished when it arrived", async () => {
    expect(await render([item("a", "completed"), item("b", "cancelled")])).not.toContain("todo-bar");
    expect(await render([item("a", "completed"), item("b", "blocked")])).toContain("todo-bar");
  });

  it("says it in every language it ships", async () => {
    setLocale("en");
    expect(words(await render([item("Check live values", "blocked"), item("Write the README", "completed")]))).toContain("Check live values Your call 1 / 2");
    expect(words(await render([item("a", "completed"), item("b", "cancelled")], true))).toContain("1 done · 1 cancelled");
  });
});

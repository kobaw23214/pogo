import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { defineComponent, h } from "vue";
import PgEmpty from "./PgEmpty.vue";
import { renderBase, tidy } from "./testing";

const Mark = defineComponent({ setup: () => () => h("svg", { "data-mark": "" }) });

describe("an empty place", () => {
  it("is a mark, a title, a sentence and an action, in that order", async () => {
    const { html } = await renderBase(PgEmpty, { icon: Mark, title: "还没有快捷方式", body: "把常用的指令存在这里。" }, { action: () => h("button", "新建") });
    const markup = tidy(html);
    expect(markup).toContain('<span class="pg-empty__mark" aria-hidden="true"><svg data-mark></svg></span>');
    expect(markup).toContain('<h2 class="pg-empty__title">还没有快捷方式</h2>');
    expect(markup).toContain('<p class="pg-empty__body">把常用的指令存在这里。</p>');
    expect(markup).toContain('<div class="pg-empty__action"><button>新建</button></div>');
    expect(markup.indexOf("pg-empty__mark")).toBeLessThan(markup.indexOf("pg-empty__title"));
    expect(markup.indexOf("pg-empty__title")).toBeLessThan(markup.indexOf("pg-empty__body"));
    expect(markup.indexOf("pg-empty__body")).toBeLessThan(markup.indexOf("pg-empty__action"));
  });

  it("draws only the parts it is given: a sentence alone is enough", async () => {
    const markup = tidy((await renderBase(PgEmpty, { body: "当前会话未启用技能。" })).html);
    expect(markup).toBe('<div class="pg-empty"><p class="pg-empty__body">当前会话未启用技能。</p></div>');
  });

  it("takes the sentence from its slot when it has a link in it", async () => {
    const markup = tidy((await renderBase(PgEmpty, { title: "没有连上" }, { default: () => ["请", h("a", { href: "#" }, "重试")] })).html);
    expect(markup).toContain('<p class="pg-empty__body">请<a href="#">重试</a></p>');
  });

  // Someone moving through the page by headings finds the place by its title; under a panel that has a heading of its own it is one level down.
  it("writes its title as a heading, at the level it is given", async () => {
    expect(tidy((await renderBase(PgEmpty, { title: "这里还没有文件" })).html)).toContain('<h2 class="pg-empty__title">这里还没有文件</h2>');
    expect(tidy((await renderBase(PgEmpty, { title: "这个会话还没有后台任务", level: 3 })).html)).toContain('<h3 class="pg-empty__title">这个会话还没有后台任务</h3>');
  });

  it("marks a place that could not be loaded in the danger colours", async () => {
    const markup = tidy((await renderBase(PgEmpty, { icon: Mark, tone: "danger", title: "没有读到" })).html);
    expect(markup).toContain('class="pg-empty__mark pg-empty__mark--danger"');
  });

  it("passes a role and a test id through to its root", async () => {
    const markup = tidy((await renderBase(PgEmpty, { body: "没有", role: "status", "data-testid": "files-empty" })).html);
    expect(markup).toMatch(/^<div class="pg-empty" (?:role="status" data-testid="files-empty"|data-testid="files-empty" role="status")>/);
  });

  // ui-details 40 and 41: no frame, 16 from the left, the mark 32 square, title 10 under it, sentence 4, action 12.
  it("is drawn where the first row would be, to the boards' numbers", () => {
    const css = readFileSync(new URL("./PgEmpty.vue", import.meta.url), "utf8").split("<style scoped>")[1].replace(/\s+/g, " ");
    expect(css).toContain(".pg-empty { display: flex; flex-direction: column; align-items: flex-start; padding: 12px 16px 16px; }");
    expect(css).toMatch(/\.pg-empty__mark \{[^}]*width: 32px; height: 32px; margin-bottom: 10px; border-radius: var\(--pg-radius-control\);/);
    expect(css).toContain(".pg-empty__title + .pg-empty__body { margin-top: 4px; }");
    expect(css).toContain(".pg-empty__action { margin-top: 12px; }");
    expect(css).not.toContain("text-align: center");
  });
});

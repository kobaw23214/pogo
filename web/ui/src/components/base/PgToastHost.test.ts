import { describe, expect, it } from "vitest";
import type { Component } from "vue";
import PgToastHost from "./PgToastHost.vue";
import { renderBase } from "./testing";
import { createToastStore } from "./toastStore";

function setup() {
  const store = createToastStore({ set: () => 0, clear: () => {}, now: () => 0 });
  const render = async () => (await renderBase(PgToastHost as Component, { store })).html;
  return { store, render };
}

describe("the toast host", () => {
  it("is a polite live region that is there before any toast is", async () => {
    const { render } = setup();
    const html = await render();
    expect(html).toContain('class="pg-toast-host"');
    expect(html).toContain('role="status"');
    expect(html).toContain('aria-live="polite"');
    expect(html).toContain('aria-atomic="true"');
    expect(html).not.toContain("pg-toast__text");
  });

  it("shows the message", async () => {
    const { store, render } = setup();
    store.show("已复制");
    const html = await render();
    expect(html).toContain('class="is-plain pg-toast"');
    expect(html).toContain("已复制");
    expect(html).not.toContain("<button");
    expect(html).not.toContain("<svg");
  });

  it("draws a tick for a success", async () => {
    const { store, render } = setup();
    store.show("已保存", { tone: "success" });
    const html = await render();
    expect(html).toContain("is-success");
    expect(html).toContain('aria-hidden="true"');
    expect(html).toContain("M5 12.5l4.5 4.5L19 7.5");
  });

  it("carries one action as a real button", async () => {
    const { store, render } = setup();
    store.show("会话已删除", { action: { label: "撤销", run: () => {} } });
    const html = await render();
    expect(html).toContain("has-action");
    expect(html.match(/<button/g)).toHaveLength(1);
    expect(html).toMatch(/<button type="button" class="pg-toast__action"[^>]*>撤销<\/button>/);
  });

  it("announces an error at once", async () => {
    const { store, render } = setup();
    store.show("没有保存成功", { tone: "error", action: { label: "重试", run: () => {} } });
    const html = await render();
    expect(html).toContain('role="alert"');
    expect(html).toContain('aria-live="assertive"');
    expect(html).toContain("is-error");
  });

  it("only ever draws one", async () => {
    const { store, render } = setup();
    store.show("已复制");
    store.show("会话已删除");
    const html = await render();
    expect(html.match(/pg-toast__text/g)).toHaveLength(1);
    expect(html).toContain("会话已删除");
    expect(html).not.toContain("已复制");
  });
});

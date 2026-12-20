import { describe, expect, it } from "vitest";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import JumpToLatest from "./JumpToLatest.vue";

const render = (props: Record<string, unknown>) => { setLocale("zh-CN"); return renderToString(createSSRApp({ render: () => h(JumpToLatest as Component, props) }).use(i18n)); };

describe("the way back to the newest words", () => {
  it("says a run is still going, and for how long", async () => {
    const html = await render({ working: true, startedAt: Date.now() - 12_400 });
    expect(html).toContain("仍在工作 · 12 秒");
    expect(html).toContain("pg-dot");
    expect(html).not.toContain("回到底部");
  });

  it("has no time to say in the run's first second", async () => {
    const html = await render({ working: true, startedAt: Date.now() - 300 });
    expect(html).toMatch(/>仍在工作</);
  });

  it("reads the run's start on the server's clock", async () => {
    // The server is 60 seconds ahead of this browser: the run began 5 seconds ago, not −55.
    const html = await render({ working: true, startedAt: Date.now() + 60_000 - 5_200, serverOffset: 60_000 });
    expect(html).toContain("仍在工作 · 5 秒");
  });

  it("is just the way back when nothing is running", async () => {
    const html = await render({ working: false });
    expect(html).toContain("回到底部");
    expect(html).not.toContain("pg-dot");
  });
});

import { describe, expect, it } from "vitest";
import { createSSRApp, h, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { vTip } from "@/components/base/tip";
import BashResult from "./BashResult.vue";
import type { BashDetails } from "@/api/types";

const render = (details: Partial<BashDetails>, text = "ok\n", extra: Record<string, unknown> = {}) => {
  setLocale("zh-CN");
  const app = createSSRApp({ render: () => h(BashResult as Component, { result: { call_id: "c1", text }, details: { command: "make", ...details }, ...extra }) }).use(i18n);
  app.directive("tip", vTip);
  return renderToString(app);
};

describe("what a command's row opens", () => {
  it("is only the output when the command ran and exited 0: the row already says how long it took", async () => {
    const html = await render({ exit_code: 0, duration_ms: 2100 });
    expect(html).not.toContain('class="meta"');
    expect(html).not.toContain("退出码");
    expect(html).toContain("ok");
  });

  it("keeps a success inside the boundary as quiet as any other", async () => {
    expect(await render({ exit_code: 0, duration_ms: 2100, sandboxed: true })).not.toContain('class="meta"');
  });

  it("says the code and the time of a command that failed, and that it ran inside the boundary", async () => {
    const html = await render({ exit_code: 1, duration_ms: 2100, sandboxed: true }, "permission denied\n");
    expect(html).toContain("退出码 1");
    expect(html).toContain("2 秒");
    expect(html).toContain("sandboxed");
  });

  it("does not say the code again when the step's row above already does (board 17)", async () => {
    // Nothing else to report: no line at all, only the output.
    const bare = await render({ exit_code: 2, duration_ms: 400 }, "make: *** No rule to make target `test'.  Stop.\n", { rowSaysCode: true });
    expect(bare).not.toContain('class="meta"');
    expect(bare).not.toContain("退出码");
    expect(bare).toContain("No rule to make target");
    // What the row does not say stays: how long it took, that it ran inside the boundary.
    const more = await render({ exit_code: 1, duration_ms: 2100, sandboxed: true }, "permission denied\n", { rowSaysCode: true });
    expect(more).not.toContain("退出码");
    expect(more).toContain("2 秒");
    expect(more).toContain("sandboxed");
    // A command still in the background has no code yet; its state is said as before.
    expect(await render({ background: true, status: "running" }, "", { rowSaysCode: true })).toContain('class="meta"');
  });

  it("says where a command ran when that was not the session's own directory, even when it worked", async () => {
    const html = await render({ exit_code: 0, duration_ms: 900, workdir: "services/api" });
    expect(html).toContain("退出码 0");
    expect(html).toContain("services/api");
  });

  it("says a timeout, a cut-off output and a command still in the background", async () => {
    expect(await render({ exit_code: 0, timed_out: true })).toContain('class="meta"');
    expect(await render({ exit_code: 0, truncated: true, full_output_path: "/tmp/out.txt" })).toContain("/tmp/out.txt");
    expect(await render({ background: true, status: "running" })).toContain('class="meta"');
  });
});

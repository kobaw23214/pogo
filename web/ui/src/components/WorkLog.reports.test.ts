import { describe, expect, it } from "vitest";
import { createSSRApp, h } from "vue";
import { renderToString } from "vue/server-renderer";
import type { TurnItem } from "@/agent/timeline";
import type { WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import { i18n } from "@/i18n";
import WorkLog from "./WorkLog.vue";

const scope = { conversationId: "s1", cwd: "/home/pogo/alice/project", root: "/home/pogo", workspace: "alice/project" };
const reply: TurnItem = { id: "answer", index: 2, kind: "turn", text: "Done", thinking: "", calls: [], streaming: false };
const saved: TurnItem = {
  ...reply, id: "save", index: 1, text: "",
  calls: [{
    name: "report_page", callId: "c", running: false, orphaned: false, args: {},
    result: { call_id: "c", text: "Saved", details: { path: "reports/daily.html", title: "Daily report" } },
  }],
};

async function render(assistantReportScope: WorkspaceFileScope | null) {
  const exchange = {
    id: "turn", notices: [], finished: true, answer: reply, turns: [saved, reply],
    stats: { calls: 1, files: 0, failed: 0, tools: { report_page: 1 } },
  };
  const app = createSSRApp({ render: () => h(WorkLog, { exchange, runActive: false, assistantReportScope }) });
  app.component("ElIcon", { render: () => h("i") });
  return renderToString(app.use(i18n));
}

describe("saved assistant HTML reports", () => {
  it("shows the standard report card even when the answer left out its preview and the log is folded", async () => {
    const html = await render(scope);
    expect(html).toContain('aria-expanded="false"');
    expect(html).toContain('class="html-artifact report-card"');
    expect(html).toContain("Daily report");
    expect(html).toContain("alice%2Fproject%2Freports%2Fdaily.html");
    expect(html).toContain('download="daily.html"');
  });

  it("does not attach reports from a different workspace while the conversation switches", async () => {
    expect(await render(null)).not.toContain("report-card");
  });
});

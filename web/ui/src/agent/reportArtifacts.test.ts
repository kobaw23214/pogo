import { describe, expect, it } from "vitest";
import type { TimelineCall } from "./timeline";
import { previewSpecs, reportArtifacts } from "./reportArtifacts";

const scope = { conversationId: "s1", cwd: "/home/pogo/alice/project", root: "/home/pogo", workspace: "alice/project" };
const spec = { path: "reports/2026-12-16-日报.html", title: "今日报告" };
const source = JSON.stringify(spec);
const fence = ["```html-preview", source, "```"].join("\n");
const saved: TimelineCall = {
  name: "report_page", callId: "c", running: false, orphaned: false, args: {},
  result: { call_id: "c", text: "Saved", details: spec },
};

describe("assistant report receipts", () => {
  it("exposes the saved report once under its workspace, including older text receipts", () => {
    const legacy = { ...saved, result: { call_id: "c", text: "Saved.\n" + fence } };
    const card = { path: "alice/project/" + spec.path, source };
    expect(reportArtifacts([saved], "", scope)).toEqual([card]);
    expect(reportArtifacts([legacy, saved], "done", scope)).toEqual([card]);
    expect(reportArtifacts([legacy], "", scope)).toEqual([card]);
  });

  it("only skips cards already drawn as top-level previews in the conclusion", () => {
    expect(reportArtifacts([saved], fence, scope)).toEqual([]);
    expect(reportArtifacts([saved], fence.replace("reports/", "./reports/"), scope)).toEqual([]);
    expect(reportArtifacts([saved], fence.replace("日报", "其他"), scope)).toHaveLength(1);
    expect(reportArtifacts([saved], fence.replace(/^/gm, "> "), scope)).toHaveLength(1);
    expect(reportArtifacts([saved], "````text\n" + fence + "\n````", scope)).toHaveLength(1);
    const lines: [number, number][] = [];
    expect(previewSpecs("Report\n" + fence + "\nDone", (_, range) => lines.push(range))).toEqual([spec]);
    expect(lines).toEqual([[1, 4]]);
  });

  it("ignores unrelated, running, failed and untrusted receipts", () => {
    const calls = [
      { ...saved, name: "bash" }, { ...saved, running: true }, { ...saved, args: spec, result: undefined },
      { ...saved, result: { ...saved.result!, is_error: true } },
      ...["reports/../a.html", "reports/a.svg", "https://example.invalid/a.html", "other/a.html", "reports/%2Fa.html"].map(path =>
        ({ ...saved, result: { ...saved.result!, details: { ...spec, path } } })),
    ];
    expect(reportArtifacts(calls, "", scope)).toEqual([]);
  });
});

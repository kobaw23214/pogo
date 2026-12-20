import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import type { PendingGate, ToolName, ToolResult } from "@/api/types";
import { summarizeGate } from "./gateSummary";
import { parseTaskNotification, type TimelineCall } from "./timeline";
import { askStepOutcome, askTitle, askVersionNote, WEB_SERVICE_REQUEST } from "./webServiceAsks";
import { proposalSettled, proposedVersion, swapTitle, webServiceOutcome, WEB_SERVICE_SWAP } from "./webServiceSteps";
import { swapLine } from "@/components/web-service-steps/swapLine";

// What a conversation shows of a standing service's versions: since versions have labels
// (components/web-services/versionLabel.ts) an Agent and the cards name them v2.1.0, and a
// conversation from before, which named them by number, reads as it did, its numbers called vN.0.0.
beforeEach(() => setLocale("zh-CN"));

const done = (details: Record<string, unknown>): ToolResult => ({ call_id: "c", text: JSON.stringify(details), is_error: false, details } as unknown as ToolResult);
const propose = (reply: Record<string, unknown>, args: Record<string, unknown> = {}): TimelineCall =>
  ({ callId: "c_p", name: "web_service" as ToolName, args: { action: "propose", project_root: "copy", message: "加了导出", ...args }, running: false, orphaned: false, result: done(reply) });
const swapCard = (over: Record<string, unknown> = {}) => ({
  service_id: "wu_1", name: "订单", service_version: 4, service_version_label: "v2.1.0", current_version: 3, current_version_label: "v2.0.0", based_on: 3, based_on_label: "v2.0.0",
  request_id: "wr_1", message: "加了导出", files: { added: 1, modified: 0, deleted: 0 }, changes: [], session: "s1", ...over,
});

describe("a version an Agent proposed", () => {
  it("is named on its row and its line by what the Agent called it", () => {
    const labelled = propose({ service_id: "wu_1", name: "订单", service_version: "v2.1.0", based_on: "v2.0.0", request_id: "wr_1", state: "pending", reason: "kept" }, { service_version: "v2.1.0" });
    expect(proposalSettled(labelled)).toBe(true);
    expect(proposedVersion(labelled)).toBe("v2.1.0");
    expect(webServiceOutcome(labelled)?.text).toBe("v2.1.0");
    expect(swapLine({ reply: labelled.result!.details as Record<string, unknown>, mine: true })?.text).toBe("v2.1.0 还等你确认");
    // Accepted later, it did not start: the version it went back to as the service calls it.
    expect(swapLine({ reply: labelled.result!.details as Record<string, unknown>, mine: true, outcome: { state: "rolled-back", at: "2026-11-30T00:00:00Z", restored: 3 }, restored: "v2.0.0" })?.text)
      .toBe("v2.1.0 没启动起来，已退回 v2.0.0");
  });
  it("of a conversation from before labels is named after its number", () => {
    const old = propose({ service_id: "wu_1", name: "订单", service_version: 4, based_on: 3, request_id: "wr_1", state: "declined" });
    expect(proposalSettled(old)).toBe(true);
    expect(webServiceOutcome(old)?.text).toBe("v4.0.0");
    expect(swapLine({ reply: old.result!.details as Record<string, unknown>, mine: true })?.aside).toBe("v4.0.0 留在“版本”里，随时可以换上");
  });
  it("is asked about on its card by what it is called; a card from before labels by its number", () => {
    expect(swapTitle(swapCard())).toBe("把“订单”换成 v2.1.0 吗？");
    expect(swapTitle(swapCard({ service_version_label: undefined, current_version_label: undefined }))).toBe("把“订单”换成 v4.0.0 吗？");
    const gate: PendingGate = { gate_id: "g1", call_id: "", tool: WEB_SERVICE_SWAP as ToolName, args: swapCard(), deadline: 0 };
    expect(summarizeGate(gate, "换上").answers?.allow).toBe("换上 v2.1.0");
  });
});

describe("a version an Agent asks to have put into use", () => {
  const card = (over: Record<string, unknown> = {}) => ({ kind: "activate", service_id: "wu_1", name: "请假", session: "s1", state: "ready", running: true, current_version: 3, current_version_label: "v2.0.0",
    service_version: 2, service_version_label: "v1.1.0", note: "旧的导出", outcome: "ready", files: { added: 0, modified: 1, deleted: 0 }, ...over });
  it("is named on its card by what it is called", () => {
    expect(askTitle(card())).toBe("把“请假”退回 v1.1.0 吗？");
    expect(askVersionNote(card())).toEqual({ label: "v1.1.0 的说明：", note: "旧的导出" });
    const gate: PendingGate = { gate_id: "g1", call_id: "", tool: WEB_SERVICE_REQUEST as ToolName, args: card(), deadline: 0 };
    expect(summarizeGate(gate, "Web 服务").answers?.allow).toBe("退回 v1.1.0");
  });
  it("says on the step what came of it, by the label the Agent gave", () => {
    const step = (args: Record<string, unknown>, reply: Record<string, unknown>, asked = card()): TimelineCall => ({
      callId: "c1", name: "web_service" as ToolName, args, running: false, orphaned: false, result: done(reply),
      gate: { gate_id: "g1", call_id: "c1", tool: WEB_SERVICE_REQUEST as ToolName, args: asked, deadline: 0 },
    });
    expect(askStepOutcome(step({ action: "activate", service_id: "wu_1", service_version: "v1.1.0", operation_id: "o1" }, { request: "activate", answer: "accepted", service_version: "v1.1.0" }))?.text).toBe("已退回 v1.1.0");
    expect(askStepOutcome(step({ action: "activate", service_id: "wu_1", service_version: "v3.0.0", operation_id: "o1" }, { request: "activate", answer: "accepted", service_version: "v3.0.0" }))?.text).toBe("已换上 v3.0.0");
    expect(askStepOutcome(step({ action: "activate", service_id: "wu_1", service_version: "v1.1.0", operation_id: "o1" }, { request: "activate", answer: "pending", request_id: "wr_2" }))?.text).toBe("v1.1.0，已存成申请");
    // Asked for by number, on a card of numbers, in a conversation from before labels.
    const before = card({ current_version_label: undefined, service_version_label: undefined });
    expect(askStepOutcome(step({ action: "activate", service_id: "wu_1", service_version: 2, operation_id: "o1" }, { request: "activate", answer: "accepted", service_version: 2 }, before))?.text).toBe("已退回 v2.0.0");
  });
});

describe("the note a service's Agent is woken with", () => {
  const note = (version: string, running: string) => ["<task-notification>", "Web service: wu_1", 'Name: "订单"', "Event: rolled-back", `Version: ${version}`, `Running: ${running}`, "At: 2026-11-30T09:00:00Z", "</task-notification>"].join("\n");
  it("names the versions by what they are called, or by number as before", () => {
    expect(parseTaskNotification(note("v2.1.0", "v2.0.0"))?.service).toMatchObject({ version: "v2.1.0", running: "v2.0.0" });
    expect(parseTaskNotification(note("4", "3"))?.service).toMatchObject({ version: "v4.0.0", running: "v3.0.0" });
  });
});

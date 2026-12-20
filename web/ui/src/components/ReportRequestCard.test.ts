import { beforeEach, describe, expect, it } from "vitest";
import { setLocale } from "@/i18n";
import ReportRequestCard from "./ReportRequestCard.vue";
import OrderedMessageContent from "./OrderedMessageContent.vue";
import { renderWithWords, textOf } from "./markupTesting";
import { parseReportRequest, reportRequestMessage } from "@/agent/workReport";

beforeEach(() => { setLocale("zh-CN"); });

// Wednesday 3 December 2026.
const now = new Date(2026, 11, 3, 10, 30);
const sent = (words: string) => reportRequestMessage(words, now, (key, values) => `${key} ${JSON.stringify(values)}`);

// A sent /report request is a card in the conversation, not the tag and the
// sentence the assistant reads (agent/workReport.ts).
describe("a sent report request", () => {
  it("is a card that names the period and its days", async () => {
    const html = await renderWithWords(ReportRequestCard, { request: parseReportRequest(sent("本周")) });
    expect(html).toContain('data-testid="report-request-card"');
    expect(textOf(html)).toBe("工作报表 本周 2026-11-30 – 2026-12-03");
  });

  it("keeps the person's own words when they named no days", async () => {
    const html = await renderWithWords(ReportRequestCard, { request: parseReportRequest(sent("上次发布以来")) });
    expect(textOf(html)).toBe("工作报表 上次发布以来");
  });

  it("is drawn as the card wherever a message's blocks are, and only for a request alone", async () => {
    const card = await renderWithWords(OrderedMessageContent, { blocks: [{ type: "text", text: sent("today") }] });
    expect(card).toContain('data-testid="report-request-card"');
    expect(card).not.toContain("work-report");
    const plain = await renderWithWords(OrderedMessageContent, { blocks: [{ type: "text", text: "生成本周的工作报表" }] });
    expect(plain).not.toContain("report-request-card");
    const quoted = await renderWithWords(OrderedMessageContent, { blocks: [{ type: "text", text: sent("today") }], parseSkill: false });
    expect(quoted).not.toContain("report-request-card");
  });

  it("reads in English for an English reader", async () => {
    setLocale("en");
    const html = await renderWithWords(ReportRequestCard, { request: parseReportRequest(sent("last week")) });
    expect(textOf(html)).toBe("Work report Last week 2026-11-23 – 2026-11-29");
  });
});

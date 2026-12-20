import { beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, h, ref, type Component } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { tidy } from "@/components/base/testing";
import { textOf } from "@/components/markupTesting";
import type { KeptAsk, UnitRequest } from "@/api/webUnits";
import KeptCard from "./KeptCard.vue";
import RequestCard from "./RequestCard.vue";
import { unitItem } from "./model";
import { webServicesPanelKey } from "./panelKey";
import type { WebServicesPanel } from "./useWebServicesPanel";
import { aUnit, at, NOW } from "./testing";

// Phone-wide, as the page's media query would say.
vi.mock("@/agent/phoneLayout", async () => {
  const { ref: made } = await import("vue");
  return { PHONE_QUERY: "(max-width: 599px)", usePhoneLayout: () => made(true) };
});

beforeEach(async () => { vi.useFakeTimers(); vi.setSystemTime(NOW); await setLocale("zh-CN"); });

const panel = { agentName: ref("代码讲解"), go: vi.fn() } as unknown as WebServicesPanel;
async function render(component: Component, props: Record<string, unknown>): Promise<string> {
  const app = createSSRApp({ render: () => h(component, props) }).use(i18n);
  app.provide(webServicesPanelKey, panel);
  return tidy(await renderToString(app));
}
const request = (extra: Partial<UnitRequest> = {}): UnitRequest => ({ id: "wr_1", state: "pending", service_version: 8, based_on: 7, current_version: 7, files: { added: 1, modified: 2, deleted: 0 }, changes: [], message: "修掉上传接口的空指针", agent: "ag_1", session: "s1", tests: { state: "succeeded", passed: 14, failed: 0, skipped: 0 }, created_at: at(), created_by: "", ...extra });
const requests = { requests: ref([request()]), asks: ref([]), limit: ref(10), error: ref(""), requestOf: () => undefined, deciding: ref(""), decide: vi.fn(async () => true), load: vi.fn() };
const ask = (extra: Partial<KeptAsk> = {}): KeptAsk => ({ id: "wa_1", kind: "restart", service_id: "wu_1", agent: "ag_1", session: "s1", place: "", state: "pending", created_at: at(),
  card: { kind: "restart", service_id: "wu_1", name: "Orders", message: "健康检查连续 3 次没过", state: "degraded", running: true, current_version: 7 }, ...extra });
const acts = (html: string) => html.slice(html.indexOf('<div class="acts'), html.lastIndexOf("</div>"));

// On a phone a card that waits for the owner has its two answers side by side, and the way to look
// closer is the line under them (ui-details 66): written in that order, so Tab goes as the eye does.
describe("a card waiting for the owner, on a phone", () => {
  it("has the two answers first, then 查看改动", async () => {
    const html = acts(await render(RequestCard, { item: unitItem(aUnit({ pending_requests: 1 })), request: request(), requests }));
    expect(html).toContain('class="acts phone"');
    expect(textOf(html)).toBe("先不换 换上 v8.0.0 查看改动");
    expect(html).toMatch(/class="below link"/);
  });

  it("in the panel, has its two answers first, then the way to the conversation", async () => {
    const html = acts(await render(KeptCard, { ask: ask(), agentName: "代码讲解", place: "panel", look: () => {} }));
    expect(textOf(html)).toBe("先不重启 重启 在对话里看");
    // Above the composer it stays as it was (54).
    const composer = acts(await render(KeptCard, { ask: ask(), agentName: "代码讲解", place: "composer", look: () => {} }));
    expect(composer).not.toContain('class="acts phone"');
  });
});

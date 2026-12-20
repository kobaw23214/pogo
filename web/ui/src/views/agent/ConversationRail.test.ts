import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createSSRApp, effectScope, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { i18n, setLocale } from "@/i18n";
import { emptyLive, type Message, type SessionInfo } from "@/api/types";
import { buildExchanges } from "@/agent/exchanges";
import { buildTimeline } from "@/agent/timeline";
import { useRail } from "@/agent/page/useRail";
import ConversationRail from "./ConversationRail.vue";

// The turn rail as the conversation draws it (ui-details 31), fed by the
// page's own rail (useRail): in assistant mode's conversation it is there from
// the first question once the conversation scrolls, with a tick per question
// of the person's; a session with as many questions still has none.

const source = vi.hoisted(() => ({ page: {} as Record<string, unknown> }));
vi.mock("@/agent/page/context", () => ({ useAgentPageContext: () => source.page }));

beforeEach(() => {
  setLocale("zh-CN");
  vi.stubGlobal("requestAnimationFrame", (run: FrameRequestCallback) => { run(0); return 1; });
  vi.stubGlobal("cancelAnimationFrame", () => {});
});
afterEach(() => vi.unstubAllGlobals());

const listed = [
  { id: "s1", path: "/s1", title: "会话一", messages: 2, updated: 1 },
  { id: "router", path: "/r", title: "助理", messages: 2, updated: 2, assistant: { role: "router" } },
] as SessionInfo[];
const ask = (id: string, text: string, inbox?: string): Message =>
  ({ id, role: "user", content: [{ type: "text", text }], ...(inbox ? { inbox_id: inbox } : {}) });
const answer = (id: string): Message => ({ id, role: "assistant", content: [{ type: "text", text: "很长的回答" }] });

/** The page as the rail reads it, with the conversation `current` holding these messages, each turn 600 tall in a window 400 tall. */
function page(current: string, messages: Message[]) {
  const asks = messages.filter(m => m.role === "user").map(m => m.id);
  const box = {
    scrollTop: 0, clientHeight: 400, offsetWidth: 800, clientWidth: 800, scrollHeight: asks.length * 600,
    getBoundingClientRect: () => ({ top: 0 }),
    querySelectorAll: () => asks.map((mid, i) => {
      const turn = { getBoundingClientRect: () => ({ top: i * 600 }) };
      return { dataset: { mid }, matches: () => true, closest: () => turn, getBoundingClientRect: () => ({ top: i * 600 }) };
    }),
    querySelector: () => null, scrollTo: () => {}, addEventListener: () => {}, removeEventListener: () => {},
  };
  const state = {
    scroller: ref(box), stickToBottom: ref(false), scrollIntentUntil: ref(0),
    exchanges: ref(buildExchanges(buildTimeline(messages, {}, emptyLive()), false)),
    managedChat: true, sessions: ref(listed), current: ref(current),
    personalAssistant: ref(false), assistantStatus: { router: ref("") },
  };
  const rail = effectScope().run(() => useRail(state as never))!;
  rail.scheduleRailCompute();
  source.page = { ...state, ...rail, t: i18n.global.t, locale: ref("zh-CN"), fmtTime: () => "18:07" };
}

const render = () => renderToString(createSSRApp({ render: () => h(ConversationRail) }).use(i18n));
/** The stack's ticks, in order, each as its classes. */
const ticks = (html: string) => [...html.matchAll(/<span class="([^"]*)"/g)].map(m => m[1]!.split(" ")).filter(c => c.includes("rail-tick"));

describe("the turn rail in assistant mode's conversation", () => {
  it("is drawn from the first question once the conversation scrolls", async () => {
    page("router", [ask("q1", "你可以修改这个服务的功能重新部署对吗"), answer("a1")]);
    const html = await render();
    expect(html).toContain('data-testid="turn-rail"');
    expect(html).toContain('aria-label="这段对话里的 1 个问题"');
    expect(ticks(html)).toHaveLength(1);
  });

  it("has one tick per question of the person's, the hand-offs' notices left out", async () => {
    page("router", [
      ask("q1", "帮我评估一下这个工作区"), answer("a1"),
      ask("n1", "会话把结果交回来了", "work-w1-r1"), answer("a2"),
      ask("q2", "再写一份周报"), answer("a3"),
      ask("q3", "接真实数据源的话，我需要准备什么？"), answer("a4"),
    ]);
    const html = await render();
    expect(html).toContain('aria-label="这段对话里的 3 个问题"');
    // The turn in view is the current one: the first, at the top.
    expect(ticks(html).map(c => c.includes("current"))).toEqual([true, false, false]);
  });

  it("is not drawn for a session with as many questions", async () => {
    page("s1", [ask("q1", "第一个问题"), answer("a1"), ask("q2", "第二个问题"), answer("a2"), ask("q3", "第三个问题"), answer("a3")]);
    expect(await render()).not.toContain("turn-rail");
  });
});

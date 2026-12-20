import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, ref } from "vue";
import { emptyLive, type Message, type SessionInfo } from "@/api/types";
import { buildExchanges } from "@/agent/exchanges";
import { buildTimeline } from "@/agent/timeline";
import { useRail } from "./useRail";

// When the turn rail is offered (ui-details 31), and where its rows lead. An
// Agent's assistant keeps one conversation going, the way "我的助理" does, so
// assistant mode offers the rail from the first question once the
// conversation scrolls; a session keeps the four-question rule.

vi.mock("vue", async (original) => ({ ...await original<typeof import("vue")>(), onBeforeUnmount: () => {} }));

beforeEach(() => {
  // The rail measures in an animation frame; here the frame is at once.
  vi.stubGlobal("requestAnimationFrame", (run: FrameRequestCallback) => { run(0); return 1; });
  vi.stubGlobal("cancelAnimationFrame", () => {});
});
afterEach(() => vi.unstubAllGlobals());

const TURN = 600;
const listed = [
  { id: "s1", path: "/s1", title: "会话一", messages: 2, updated: 1 },
  { id: "router", path: "/r", title: "助理", messages: 2, updated: 2, assistant: { role: "router" } },
] as SessionInfo[];

const ask = (id: string, text: string, inbox?: string): Message =>
  ({ id, role: "user", content: [{ type: "text", text }], ...(inbox ? { inbox_id: inbox } : {}) });
const answer = (id: string, text = "回答"): Message => ({ id, role: "assistant", content: [{ type: "text", text }] });
/** n questions, each with its answer. */
const questions = (n: number) => Array.from({ length: n }, (_, i) => [ask(`q${i + 1}`, `第 ${i + 1} 个问题`), answer(`a${i + 1}`)]).flat();

/**
 * The conversation's scrolling box, as the rail reads it: every question's
 * turn TURN tall, one under another, and a window `client` tall.
 */
function conversationBox(ids: string[], client: number) {
  const top = (i: number) => i * TURN - box.scrollTop;
  const box = {
    scrollTop: 0, clientHeight: client, offsetWidth: 800, clientWidth: 800,
    get scrollHeight() { return Math.max(client, ids.length * TURN); },
    getBoundingClientRect: () => ({ top: 0 }),
    querySelectorAll: () => ids.map((mid, i) => {
      const turn = { getBoundingClientRect: () => ({ top: top(i) }) };
      return { dataset: { mid }, matches: () => true, closest: () => turn, getBoundingClientRect: () => ({ top: top(i) }) };
    }),
    querySelector: () => null,
    scrollTo: vi.fn(({ top: to }: { top: number }) => { box.scrollTop = to; }),
    addEventListener: () => {}, removeEventListener: () => {},
  };
  return box;
}

interface Open {
  messages: Message[];
  current?: string;
  sessions?: SessionInfo[];
  router?: string;
  managedChat?: boolean;
  personalAssistant?: boolean;
  /** The window's height; the turns are TURN each. */
  client?: number;
}

function open(o: Open) {
  const ids = o.messages.filter(m => m.role === "user" && !m.inbox_id?.startsWith("work-") && !m.content.some(b => b.type === "text" && b.text.startsWith("<task-notification>"))).map(m => m.id);
  const box = conversationBox(ids, o.client ?? 700);
  const page = {
    scroller: ref(box), stickToBottom: ref(false), scrollIntentUntil: ref(0),
    exchanges: ref(buildExchanges(buildTimeline(o.messages, {}, emptyLive()), false)),
    managedChat: o.managedChat ?? true, sessions: ref(o.sessions ?? listed), current: ref(o.current ?? "router"),
    personalAssistant: ref(o.personalAssistant ?? false), assistantStatus: { router: ref(o.router ?? "") },
  };
  const rail = effectScope().run(() => useRail(page as never))!;
  rail.scheduleRailCompute();
  return { box, page, rail };
}

describe("when the turn rail is offered", () => {
  it("offers it in the assistant's conversation from the first question, once it scrolls", () => {
    const { rail } = open({ messages: questions(1), client: 400 });
    expect(rail.railQuestionCount.value).toBe(1);
    expect(rail.railVisible.value).toBe(true);
  });

  it("knows the assistant's conversation by the status before the list marks it", () => {
    const { rail } = open({ messages: questions(2), sessions: [], current: "router-new", router: "router-new", client: 900 });
    expect(rail.railVisible.value).toBe(true);
  });

  it("leaves it out while the assistant's conversation fits the window", () => {
    expect(open({ messages: questions(1), client: TURN }).rail.railVisible.value).toBe(false);
    expect(open({ messages: [], client: 400 }).rail.railVisible.value).toBe(false);
  });

  it("keeps a session to four questions and a fifth of its height to scroll", () => {
    for (const n of [1, 2, 3]) expect(open({ messages: questions(n), current: "s1", client: 400 }).rail.railVisible.value).toBe(false);
    expect(open({ messages: questions(4), current: "s1", client: 400 }).rail.railVisible.value).toBe(true);
    // 4 × 600 against a window of 2,000 is only 1.2 times its height.
    expect(open({ messages: questions(4), current: "s1", client: 2000 }).rail.railVisible.value).toBe(false);
  });

  it("keeps the session rule for a session beside the assistant, and outside an Agent's own page", () => {
    expect(open({ messages: questions(2), managedChat: false, client: 400 }).rail.railVisible.value).toBe(false);
    expect(open({ messages: questions(2), current: "s1", router: "router", client: 400 }).rail.railVisible.value).toBe(false);
  });

  it("offers it on 我的助理's page as before", () => {
    const { rail } = open({ messages: questions(1), managedChat: false, sessions: [], current: "mine", personalAssistant: true, client: 400 });
    expect(rail.railVisible.value).toBe(true);
  });
});

describe("the assistant conversation's rail", () => {
  it("lists only the person's questions: the hand-offs' reports and notices are not ticks", () => {
    const messages = [
      ask("q1", "帮我评估一下这个工作区"), answer("a1", "交给一个会话去做"),
      ask("n1", "<task-notification>\nWork item: w1\nStatus: done\nTitle: \"评估工作区\"\n</task-notification>"), answer("a2", "评估做完了"),
      ask("n2", "会话把结果交回来了", "work-w1-r1"), answer("a3", "收到"),
      ask("q2", "再写一份周报"), answer("a4"),
    ];
    const { rail } = open({ messages, client: 400 });
    expect(rail.railEntries.value.map(entry => entry.dot.id)).toEqual(["q1", "q2"]);
    expect(rail.railEntries.value.map(entry => entry.dot.question)).toEqual(["帮我评估一下这个工作区", "再写一份周报"]);
    expect(rail.railQuestionCount.value).toBe(2);
    expect(rail.railVisible.value).toBe(true);
  });

  it("scrolls the conversation to a row's turn, and that turn is then the current one", () => {
    const { box, rail } = open({ messages: questions(3), client: 400 });
    box.scrollTop = box.scrollHeight - box.clientHeight;
    rail.onScroll();
    expect(rail.railActiveEntry.value).toBe(2);
    rail.jumpToTurn(rail.railEntries.value[1]!.dot);
    // Twelve pixels above the turn, so its question is not under the edge.
    expect(box.scrollTo).toHaveBeenCalledWith({ top: TURN - 12, behavior: "smooth" });
    rail.onScroll();
    expect(rail.railActiveEntry.value).toBe(1);
    rail.jumpToTurn(rail.railEntries.value[0]!.dot);
    expect(box.scrollTop).toBe(0);
    rail.onScroll();
    expect(rail.railActiveEntry.value).toBe(0);
  });
});

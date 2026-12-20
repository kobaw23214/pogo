import { computed, createSSRApp, defineComponent, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { describe, expect, it, vi } from "vitest";
import { ID_INJECTION_KEY, ZINDEX_INJECTION_KEY } from "element-plus";
import { i18n, setLocale } from "@/i18n";
import { emptyLive, type Live } from "@/api/types";
import type { Exchange } from "@/agent/exchanges";
import type { RoomPeer } from "@/agent/roomPeers";

// The work log is the session page's own component; here it only shows what it
// was given, so the test reads what the peer block hands it.
vi.mock("../WorkLog.vue", () => ({
  default: defineComponent({
    props: ["exchange", "runActive", "active", "live"],
    setup: (p) => () => h("div", { class: "work-log-stub", "data-active": String(!!p.active), "data-live": (p.live as Live | undefined)?.thinking ?? "" }, (p.exchange as Exchange).id),
  }),
}));
import RoomPeerExchange from "./RoomPeerExchange.vue";

setLocale("zh-CN");

const peer = (running: boolean, live: Live = emptyLive()): RoomPeer => ({
  agentId: "ag-bob", sessionId: "s-bob", name: "bob的Agent", member: "bob",
  stream: { snapshot: ref({ live, run: { active: running } }), fullContent: { resultClipped: () => false, thinkingClipped: () => false, complete: async () => {} } } as unknown as RoomPeer["stream"],
  exchanges: computed(() => []), active: computed(() => running),
});
const exchange = (author: string, finished: boolean): Exchange => ({
  id: "u7", user: { kind: "user", id: "u7", text: "@bob的Agent 帮我查下天气", ts: Date.UTC(2026, 10, 12, 3, 0), author: { name: author } } as Exchange["user"],
  turns: [], notices: [], stats: { calls: 0, files: 0, failed: 0 } as unknown as Exchange["stats"], finished,
} as unknown as Exchange);
const render = (p: RoomPeer, ex: Exchange, me = "alice") => {
  const app = createSSRApp({ render: () => h(RoomPeerExchange, { peer: p, exchange: ex, me, mentions: { agents: ["bob的Agent"], members: ["alice", "carol"], owners: { "bob的Agent": "bob" } } }) }).use(i18n);
  // The confirmation card is built of Element Plus parts, which want ids on the server.
  app.provide(ID_INJECTION_KEY, { prefix: 1024, current: 0 });
  app.provide(ZINDEX_INJECTION_KEY, { current: 0 });
  return renderToString(app);
};

describe("another Agent's exchange on a room page", () => {
  it("shows the request as the asker sent it, whose Agent answered whom, and the work log", async () => {
    const html = await render(peer(false), exchange("carol", true));
    expect(html).toContain('data-testid="room-peer-exchange"');
    expect(html).toContain("ask--other");
    expect(html).toMatch(/<time class="message-sent-time"[^>]*datetime="2026-11-12T03:00:00\.000Z"[^>]*>[^<]+<\/time><div class="ask-line"/);
    expect(html).toMatch(/<span class="ask-name"[^>]*>carol<\/span><\/div>/);
    expect(html).toContain('class="ask-face"');
    // The request names its Agent itself: no second mark in front.
    expect(html).not.toContain('class="ask-mark"');
    // Answered: no status line; a byline above the work and the answer.
    expect(html).not.toContain("room-agent-working");
    expect(html).toContain('data-testid="room-agent-byline"');
    expect(html).toMatch(/class="rb-rest"[^>]*>回答 carol</);
    expect(html).toContain('data-testid="member-agent-label"');
    expect(html).toContain('class="work-log-stub"');
    expect(html).toContain('data-active="false"');
  });

  it("keeps whom an earlier answer was for when someone else's request runs now", async () => {
    const later = peer(false);
    (later.stream.snapshot as unknown as { value: { run: object } }).value.run = { active: true, driver: { name: "alice" } };
    const html = await render(later, exchange("carol", true));
    expect(html).toMatch(/class="rb-rest"[^>]*>回答 carol</);
  });

  it("shows the peer Agent's completed answer rate including usable history", async () => {
    const done = exchange("carol", true);
    done.answer = { kind: "turn", id: "a", text: "完成了", call: { ttft_ms: 100, total_ms: 4100, usage: { input: 10, output: 80 } } } as Exchange["answer"];
    const html = await render(peer(false), done);
    expect(html).toContain("≈20 token/s");
  });

  it("folds a run in progress into one line that opens to the steps", async () => {
    const live = { ...emptyLive(), active: true, thinking: "正在查天气", pending_tools: [{ call_id: "c1", tool: "read" }] } as unknown as Live;
    const html = await render(peer(true, live), exchange("alice", false));
    // The viewer's own request: at the right, without a face or a name line.
    expect(html).not.toContain("ask--other");
    expect(html).not.toContain('class="ask-face"');
    expect(html).not.toContain('class="ask-name"');
    expect(html).toMatch(/<time class="message-sent-time"[^>]*>[^<]+<\/time><div class="ask-line"/);
    expect(html).toContain('data-running="true"');
    expect(html).toMatch(/<button type="button" class="room-agent-status" aria-expanded="false" aria-controls="(peer-steps-[^"]+)"[^>]*data-testid="room-agent-working"/);
    expect(html).toContain("正在回答你");
    expect(html).toContain("第 1 步");
    // The steps are there, live, behind the line.
    const id = /aria-controls="(peer-steps-[^"]+)"/.exec(html)![1];
    expect(html).toMatch(new RegExp(`id="${id}" class="peer-steps" style="display:none;"`));
    expect(html).toContain('data-active="true"');
    expect(html).toContain('data-live="正在查天气"');
    expect(html).not.toContain("room-agent-byline");
    expect(html).not.toContain('data-testid="room-request-recall"');
  });

  it("says whom a held-up run waits for, and offers nothing to press", async () => {
    const gate = { gate_id: "g1", call_id: "c1", tool: "write", deadline: 1 };
    const live = { ...emptyLive(), active: true, pending_gates: [gate] } as unknown as Live;
    const html = await render(peer(true, live), exchange("bob", false));
    expect(html).toContain('data-testid="room-agent-waiting"');
    expect(html).toContain("在等 bob 确认一处文件改动");
    expect(html).toContain("只有 bob 能确认");
    const line = /<div class="room-agent-status is-waiting"[\s\S]*?<\/div>/.exec(html)![0];
    expect(line).not.toContain("<button");
  });

  it("asks the viewer right here when it is them it waits for to confirm", async () => {
    const live = { ...emptyLive(), active: true, pending_gates: [{ gate_id: "g1", call_id: "c1", tool: "bash", args: { command: "ls -la" }, deadline: Date.now() + 60_000 }] } as unknown as Live;
    const html = await render(peer(true, live), exchange("alice", false));
    expect(html).toContain("在等你确认一条命令");
    expect(html).not.toContain("只有");
    // The card itself, under the line, with what will run and its buttons; no trip to the other page.
    expect(html).toMatch(/<section class="room-peer-gate" role="region" aria-label="bob的Agent 等你确认" data-testid="room-peer-gate"/);
    expect(html).toContain("ls -la");
    expect(html).toContain("允许");
    expect(html).not.toContain('data-testid="room-agent-waiting-open"');
    // Nothing to remember in a room.
    expect(html).not.toContain("以后都允许");
  });

  it("asks the viewer's question right here too", async () => {
    const question = { id: "scope", header: "范围", question: "这次评估希望覆盖哪些部分？", multi_select: true, options: [{ label: "测试", description: "覆盖情况" }] };
    const live = { ...emptyLive(), active: true, pending_user_inputs: [{ request_id: "q1", call_id: "c1", revision: 1, deadline: Date.now() + 60_000, questions: [question] }] } as unknown as Live;
    const html = await render(peer(true, live), exchange("alice", false));
    expect(html).toMatch(/<section class="room-peer-question" role="region" aria-label="bob的Agent 在问你" data-testid="room-peer-question"/);
    expect(html).toContain("这次评估希望覆盖哪些部分？");
    expect(html).not.toContain('data-testid="room-agent-waiting-open"');
    // Not to a bystander.
    expect(await render(peer(true, live), exchange("carol", false))).not.toContain('data-testid="room-peer-question"');
  });

  it("shows no card to a member who is only waiting on someone else", async () => {
    const live = { ...emptyLive(), active: true, pending_gates: [{ gate_id: "g1", call_id: "c1", tool: "bash", deadline: Date.now() + 60_000 }] } as unknown as Live;
    const html = await render(peer(true, live), exchange("carol", false));
    expect(html).not.toContain('data-testid="room-peer-gate"');
    expect(html).toContain("只有 carol 能确认");
  });

  it("opens a request that does not name its Agent with the Agent's mark", async () => {
    const plain = exchange("carol", true);
    plain.user!.text = "帮我查下天气";
    const html = await render(peer(false), plain);
    expect(html).toMatch(/<span class="ask-mark"[^>]*>[\s\S]*data-testid="mention-agent"/);
  });

  it("offers the viewer's own request back under it when it may be taken back", async () => {
    const html = await renderToString(createSSRApp({ render: () => h(RoomPeerExchange, { peer: peer(false), exchange: exchange("alice", true), me: "alice", mentions: null, canRecall: true }) }).use(i18n));
    expect(html).toContain('data-testid="room-request-recall"');
    expect(html).toContain("撤回");
  });
});

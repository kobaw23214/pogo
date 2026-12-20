import { computed, createSSRApp, defineComponent, h, ref } from "vue";
import { renderToString } from "vue/server-renderer";
import { describe, expect, it, vi } from "vitest";
import { ID_INJECTION_KEY, ZINDEX_INJECTION_KEY } from "element-plus";
import { emptyLive, type Live, type MCPDetails, type PendingUserInput } from "@/api/types";
import type { Exchange } from "@/agent/exchanges";
import type { RoomPeer } from "@/agent/roomPeers";
vi.mock("@/a11y/announce", () => ({ announce: () => true }));
// The room's work log is the session page's own component; not under test here.
vi.mock("./WorkLog.vue", () => ({ default: defineComponent({ setup: () => () => h("div", { class: "work-log-stub" }) }) }));
import { i18n, setLocale } from "@/i18n";
import UserInputBar from "./UserInputBar.vue";
import McpResult from "./tools/McpResult.vue";
import RoomPeerExchange from "./rooms/RoomPeerExchange.vue";

// An MCP server's request on the question card (web/mcp_elicit.go): who asks,
// every field at once with native controls and their labels, the server's
// words as text, and both ways out. Drawn by UserInputBar in its own place.

setLocale("zh-CN");
const form: PendingUserInput = {
  request_id: "q-form", call_id: "call-1", revision: 1, deadline: 0, questions: [],
  source: { kind: "mcp", server: "forms", host: "mcp.example.com", tool: "ask", mode: "form", message: "请填写资料 https://evil.example.net/click" },
  fields: [
    { name: "name", title: "姓名", kind: "text", required: true, max_length: 40, description: "全名" },
    { name: "email", title: "邮箱", kind: "text", format: "email" },
    { name: "level", title: "级别", kind: "integer", minimum: 1, maximum: 5 },
    { name: "agree", title: "同意条款", kind: "boolean" },
    { name: "team", title: "小组", kind: "choice", options: Array.from({ length: 8 }, (_, i) => ({ value: `t${i}`, label: `组 ${i}` })) },
    { name: "topics", title: "话题", kind: "choices", options: [{ value: "x", label: "X" }, { value: "y", label: "Y" }] },
  ],
};
const link: PendingUserInput = {
  request_id: "q-link", call_id: "call-2", revision: 1, deadline: 0, questions: [],
  source: { kind: "mcp", server: "forms", host: "mcp.example.com", mode: "url", message: "连接你的账号" },
  url: "http://xn--exmple-cua.com/connect?x=1",
};
function render(request: PendingUserInput, extra: Record<string, unknown> = {}) {
  return renderToString(createSSRApp({ render: () => h(UserInputBar, { requests: [request], pending: {}, errors: {}, ...extra }) }).use(i18n));
}

describe("DSH configuration review", () => {
  const change: PendingUserInput = {
    request_id: "change", call_id: "call-3", revision: 1, deadline: 0, questions: [],
    source: { kind: "dsh", server: "dsh-video-lens", mode: "form", message: "允许访问模型\n  <b>example.com</b>" },
  };

  it("requires an explicit decision even without secrets, and renders the change as plain text", async () => {
    const html = await render(change);
    expect(html).toContain('data-testid="dsh-confirm"');
    expect(html).toContain("确认修改 DSH 插件 dsh-video-lens");
    expect(html).toContain("允许访问模型\n  &lt;b&gt;example.com&lt;/b&gt;");
    expect(html).toContain("确认保存");
    expect(html).toContain('data-testid="dsh-decline"');
    expect(html).toContain('data-testid="dsh-cancel"');
    expect(html).not.toMatch(/<form|<input|type="submit"|mcp-elicit|Control\+Enter/);
  });

  it("renders only unbound password inputs and never includes a default credential", async () => {
    const fields = [{ name: "apiKey", title: "模型密钥", kind: "text", format: "password", required: true, default: "never-fill" }] as const;
    const html = await render({ ...change, fields: [...fields] });
    expect(html).toContain("模型密钥");
    expect(html).toContain('type="password"');
    expect(html).toContain('autocomplete="new-password"');
    expect(html).not.toMatch(/never-fill|<input[^>]*\bvalue=/);
    expect(html).toContain("不会发送给模型，也不会写入聊天记录");
    expect(await render({ ...form, fields: [...fields] })).not.toContain('type="password"');
  });

  it("blocks malformed DSH fields rather than falling through to a plain input", async () => {
    const html = await render({ ...change, fields: [{ name: "key", title: "凭据", kind: "text" }] });
    expect(html).not.toContain("<input");
    expect(html).toMatch(/<button[^>]*disabled[^>]*data-testid="dsh-save"/);
  });
});

describe("an MCP server's request on the question card", () => {
  it("draws a form: who asks, every field labelled, the server's words as text", async () => {
    const html = await render(form);
    expect(html).toContain('data-testid="mcp-elicit"');
    expect(html).toContain('data-mode="form"');
    expect(html).not.toContain('data-testid="user-input-bar"');
    expect(html).toContain("forms 请你填写");
    expect(html).toContain("MCP 服务 · mcp.example.com");
    expect(html).toContain('aria-label="forms 的请求"');
    // The server's words: text, never a link.
    expect(html).toContain("请填写资料 https://evil.example.net/click");
    expect(html).not.toContain('href="https://evil.example.net');
    // Native controls with their labels and states.
    expect(html).toMatch(/<label for="[^"]+-name" class="field-label"[^>]*>姓名<span class="required"[^>]*>必填<\/span><\/label>/);
    expect(html).toMatch(/<input id="[^"]+-name"[^>]*type="text"[^>]*maxlength="40"[^>]*aria-required="true"[^>]*aria-describedby="[^"]+-name-desc"/);
    expect(html).toMatch(/<input id="[^"]+-email"[^>]*type="email"/);
    expect(html).toMatch(/<input id="[^"]+-level"[^>]*type="number"[^>]*inputmode="numeric"[^>]*step="1"[^>]*min="1"[^>]*max="5"/);
    expect(html).toContain('role="radiogroup"');
    expect(html).toContain(">是<");
    expect(html).toContain(">否<");
    // Eight choices are a list to pick from; two are rows.
    expect(html).toMatch(/<select id="[^"]+-team"/);
    expect(html).toMatch(/<option value=""[^>]*>请选择<\/option>/);
    expect(html).toMatch(/type="checkbox"[^>]*value="x"/);
    expect(html).toContain("你填的内容只发给这个服务");
    // Both ways out, and the way in.
    expect(html).toContain('data-testid="mcp-elicit-decline"');
    expect(html).toContain('data-testid="mcp-elicit-cancel"');
    expect(html).toMatch(/data-testid="mcp-elicit-submit"[^>]*>|type="submit"/);
    expect(html).toContain("提交");
    // The fields' wrapper is a form the submit button belongs to.
    expect(html).toMatch(/<form id="([^"]+)-form"[^>]*novalidate/);
  });

  it("draws a link: the whole address, its domain heavier, what to look at twice, and no way on before it is opened", async () => {
    const html = await render(link);
    expect(html).toContain('data-mode="url"');
    expect(html).toContain("forms 请你打开一个链接");
    expect(html).toMatch(/<p class="link-url"[^>]*><span[^>]*>http:\/\/<\/span><strong[^>]*>xn--exmple-cua.com<\/strong><span[^>]*>\/connect\?x=1<\/span><\/p>/);
    expect(html).not.toContain('href="http://xn--');
    expect(html).toContain("域名里有 xn-- 开头的部分");
    expect(html).toContain("这个链接没有加密（http）");
    expect(html).toContain("这个链接不在 mcp.example.com 下");
    expect(html).toContain("打开链接");
    expect(html).toMatch(/<button[^>]*\sdisabled[^>]*data-testid="mcp-elicit-done"|data-testid="mcp-elicit-done"[^>]*\sdisabled/);
    expect(html).toContain("先打开链接");
    expect(html).not.toContain("你填的内容只发给这个服务");
  });

  it("is said in other languages too", async () => {
    setLocale("en");
    const html = await render(form);
    expect(html).toContain("forms asks you to fill this in");
    expect(html).toContain(">Required<");
    expect(html).toContain("Decline");
    setLocale("zh-CN");
  });

  it("leaves the call's card a line of what was asked and how it ended", async () => {
    const details: MCPDetails = { server: "forms", tool: "ask", elicitations: [
      { mode: "form", outcome: "accepted", fields: ["姓名"] },
      { mode: "form", outcome: "refused_secret", fields: ["API 密钥"] },
    ] };
    const html = await renderToString(createSSRApp({ render: () => h(McpResult, { result: { call_id: "c", text: "ok" }, details }) }).use(i18n));
    expect(html).toContain('data-testid="mcp-elicit-notes"');
    expect(html).toContain("forms 请你填写（姓名）：已提交");
    expect(html).toContain("forms 请你填写（API 密钥）：它要的是密码一类的信息，Pogo 替你拒绝了");
  });
});

describe("an MCP server's form in a group conversation", () => {
  // bob's Agent works on a member's request, and the server it calls asks for a form.
  const live = { ...emptyLive(), active: true, pending_user_inputs: [form] } as unknown as Live;
  const peer: RoomPeer = {
    agentId: "ag-bob", sessionId: "s-bob", name: "bob的Agent", member: "bob",
    stream: { snapshot: ref({ live, run: { active: true } }), fullContent: { resultClipped: () => false, thinkingClipped: () => false, complete: async () => {} } } as unknown as RoomPeer["stream"],
    exchanges: computed(() => []), active: computed(() => true),
  };
  const exchange = (author: string): Exchange => ({
    id: "u7", user: { kind: "user", id: "u7", text: "@bob的Agent 帮我登记", ts: Date.UTC(2026, 10, 16, 3, 0), author: { name: author } } as Exchange["user"],
    turns: [], notices: [], stats: { calls: 0, files: 0, failed: 0 } as unknown as Exchange["stats"], finished: false,
  } as unknown as Exchange);
  const render = (author: string) => {
    const app = createSSRApp({ render: () => h(RoomPeerExchange, { peer, exchange: exchange(author), me: "alice", mentions: { agents: ["bob的Agent"], members: ["alice", "carol"], owners: { "bob的Agent": "bob" } } }) }).use(i18n);
    app.provide(ID_INJECTION_KEY, { prefix: 1024, current: 0 });
    app.provide(ZINDEX_INJECTION_KEY, { current: 0 });
    return renderToString(app);
  };

  it("is filled in by the member who asked, right on the room's page", async () => {
    const html = await render("alice");
    expect(html).toContain("在等你填写 forms 的表单");
    expect(html).toContain('data-testid="room-peer-question"');
    expect(html).toContain('data-testid="mcp-elicit"');
  });

  it("is only a waiting line to everyone else", async () => {
    const html = await render("carol");
    expect(html).toContain("在等 carol 填写 forms 的表单");
    expect(html).toContain("只有 carol 能填写");
    expect(html).not.toContain('data-testid="mcp-elicit"');
  });
});

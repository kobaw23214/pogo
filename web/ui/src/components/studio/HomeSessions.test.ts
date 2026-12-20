import { readFileSync } from "node:fs";
import { compile } from "@vue/compiler-dom";
import { parse } from "@vue/compiler-sfc";
import * as Vue from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createRenderer, defineComponent, h, nextTick, reactive, type Component } from "vue";
import { i18n, setLocale } from "@/i18n";
import { PgButton } from "@/components/base";
import PaletteRow from "@/components/palette/PaletteRow.vue";
import type { PlatformAgent } from "@/agent/platformTypes";
import type { HomeSession, HomeSessionHit } from "@/agent/homeSessions";
import { attr, renderWithWords, textOf } from "@/components/markupTesting";
import HomeSessions from "./HomeSessions.vue";
import AgentCard from "./AgentCard.vue";

const announcer = vi.hoisted(() => ({ say: vi.fn() }));
vi.mock("@/a11y/announce", () => ({ announce: announcer.say }));
beforeEach(() => { setLocale("zh-CN"); announcer.say.mockClear(); });

const agent = (id: string, name: string, more: Partial<PlatformAgent> = {}): PlatformAgent => ({
  id, name, description: "", instructions: "", model: "m", color: "#5965e8", icon: "spark", category: "general",
  starters: [], status: "ready", revision: 1, created_at: "", updated_at: "", conversation_count: 0, ...more,
});
const writer = agent("ag_w", "写作伙伴");
const coder = agent("ag_c", "代码讲解");
const now = Date.now();
const recent: HomeSession[] = [
  { session: { id: "s1", path: "", title: "评估工作区", messages: 3, busy: true }, agent: coder, kind: "session", at: now - 60_000 },
  { session: { id: "s2", path: "", title: "季度报告初稿", messages: 2, assistant: { role: "router" } }, agent: writer, kind: "assistant", at: now - 3 * 60 * 60_000 },
];
const props = (over: Record<string, unknown> = {}) => ({
  query: "", recent, found: [], searching: false, foundFor: "", tooLong: false,
  hasMore: false, loadingMore: false, moreError: null, loadMore: async () => true, ...over,
});
const links = (html: string) => [...html.matchAll(/<a\b[^>]*>[\s\S]*?<\/a>/g)].map((match) => match[0]);

describe("the Agents page's conversations", () => {
  it("labels both kinds of recent conversation and links to each on its Agent's page", async () => {
    const html = await renderWithWords(HomeSessions, props());
    expect(textOf(html)).toMatch(/^最近的会话/);
    const rows = links(html);
    expect(rows).toHaveLength(2);
    expect(attr(rows[0], "href")).toBe("/manage/agents/ag_c/chat?c=s1");
    expect(rows[0]).toContain('data-kind="session">会话</span>');
    expect(textOf(rows[0]!)).toBe("评估工作区 代码讲解 · 正在运行 会话");
    expect(attr(rows[1], "href")).toBe("/manage/agents/ag_w/chat?c=s2");
    expect(rows[1]).toContain('data-kind="assistant">助理</span>');
    expect(textOf(rows[1]!)).toMatch(/^季度报告初稿 写作伙伴 · .+ 助理$/);
  });

  it("says which one waits on the person, as the palette does", async () => {
    const html = await renderWithWords(HomeSessions, props({ recent: [{ ...recent[0]!, waiting: true }] }));
    expect(textOf(links(html)[0]!)).toBe("评估工作区 代码讲解 · 等你确认 会话");
  });

  it("is not there when there is nothing recent and nothing typed", async () => {
    expect(await renderWithWords(HomeSessions, props({ recent: [] }))).not.toContain("<section");
  });

  it("puts a text button named 查看全部 after the list when there is more", async () => {
    const html = await renderWithWords(HomeSessions, props({ hasMore: true }));
    const button = html.match(/<button\b[^>]*>[\s\S]*?<\/button>/)?.[0];
    expect(textOf(button!)).toBe("查看全部");
    expect(button).toContain("pg-btn--text");
    expect(attr(button, "aria-controls")).toBe("home-sessions-list");
    expect(attr(button, "type")).toBe("button");
    expect(attr(button, "tabindex")).toBeUndefined();
    expect(html.indexOf("<button")).toBeGreaterThan(html.indexOf("</ul>"));
  });

  it("has no expansion button when all recent conversations are shown", async () => {
    expect(await renderWithWords(HomeSessions, props())).not.toContain("<button");
  });

  it("keeps the loading button focusable with a spinner and the loading words", async () => {
    const html = await renderWithWords(HomeSessions, props({ hasMore: true, loadingMore: true }));
    const button = html.match(/<button\b[^>]*>[\s\S]*?<\/button>/)?.[0];
    expect(textOf(button!)).toBe("正在加载…");
    expect(attr(button, "aria-busy")).toBe("true");
    expect(button).toContain("pg-spinner");
    expect(button).not.toMatch(/\sdisabled(?:[\s=>])/);
  });

  it("shows the reason and a retry button beside the list on failure", async () => {
    const html = await renderWithWords(HomeSessions, props({ hasMore: true, moreError: "连接超时" }));
    const button = html.match(/<button\b[^>]*>[\s\S]*?<\/button>/)?.[0];
    expect(textOf(html)).toContain("会话没能加载：连接超时");
    expect(textOf(button!)).toBe("重试");
    expect(attr(button, "aria-describedby")).toBe("home-sessions-more-error");
  });

  it("does not offer recent-list controls while searching", async () => {
    const html = await renderWithWords(HomeSessions, props({
      query: "穿山甲", foundFor: "穿山甲", hasMore: true, loadingMore: true, moreError: "连接超时",
    }));
    expect(html).not.toContain("<button");
    expect(textOf(html)).not.toContain("连接超时");
  });

  it("lists what the search found, with the sentence that was said", async () => {
    const found: HomeSessionHit[] = [
      { ...recent[1]!, block: { text: "## 第 1 节\n我们说到穿山甲的预算", anchor: "我们说到穿山甲的预算" } },
      recent[0]!,
    ];
    const html = await renderWithWords(HomeSessions, props({ query: "穿山甲", found, foundFor: "穿山甲" }));
    expect(textOf(html)).toMatch(/^会话/);
    const [row, regular] = links(html);
    expect(row).toContain('class="pal-quote"');
    expect(row).toContain('<b class="hit">穿山甲</b>');
    // The quote is read, not rendered: no heading marks.
    expect(textOf(row!)).not.toContain("##");
    expect(attr(row, "href")).toBe("/manage/agents/ag_w/chat?c=s2");
    expect(row).toContain('data-kind="assistant">助理</span>');
    expect(attr(regular, "href")).toBe("/manage/agents/ag_c/chat?c=s1");
    expect(regular).toContain('data-kind="session">会话</span>');
  });

  it("says when it is still looking, found nothing, or was asked too much", async () => {
    expect(textOf(await renderWithWords(HomeSessions, props({ query: "穿山甲", searching: true })))).toContain("正在找会话…");
    expect(textOf(await renderWithWords(HomeSessions, props({ query: "穿山甲", foundFor: "穿山甲" })))).toContain("没有标题或内容匹配「穿山甲」的会话");
    expect(textOf(await renderWithWords(HomeSessions, props({ query: "穿山甲", foundFor: "穿山甲", tooLong: true })))).toContain("搜索词太长了");
  });
});

// A Vue host with focusable links: exercises the actual click, patch and
// ref lifecycle without a browser or an extra DOM dependency.
function clientComponent(component: Component, file: string): Component {
  const template = parse(readFileSync(new URL(file, import.meta.url), "utf8")).descriptor.template!.content;
  const render = new Function("Vue", compile(template, { mode: "function" }).code)(Vue);
  render._rc = true;
  const original = component as unknown as { setup(props: unknown, context: unknown): Record<string, unknown> };
  return { ...component, ssrRender: undefined, setup: (props: unknown, context: unknown) => ({ ...original.setup(props, context) }), render } as Component;
}
const ClientSessions = clientComponent(HomeSessions, "./HomeSessions.vue");
const ClientRow = clientComponent(PaletteRow, "../palette/PaletteRow.vue");
const ClientButton = clientComponent(PgButton, "../base/PgButton.vue");

interface FocusNode {
  tag: string;
  parent: FocusNode | null;
  children: FocusNode[];
  props: Record<string, unknown>;
  dataset: Record<string, string>;
  focus(): void;
  querySelectorAll(): FocusNode[];
}
let active: FocusNode | null = null;
const descendants = (node: FocusNode): FocusNode[] => node.children.flatMap(child => [child, ...descendants(child)]);
function node(tag = ""): FocusNode {
  const el: FocusNode = {
    tag, parent: null, children: [], props: {}, dataset: {},
    focus() { active = el; },
    querySelectorAll() { return descendants(el).filter(child => child.tag === "a" && child.dataset.session); },
  };
  return el;
}
const renderer = createRenderer<FocusNode, FocusNode>({
  createElement: node, createText: node, createComment: node,
  setScopeId() {},
  patchProp(el, key, _before, value) {
    el.props[key] = value;
    if (key === "data-session") el.dataset.session = String(value);
  },
  setText() {}, setElementText(el) { el.children = []; },
  insert(el, parent, anchor) {
    if (el.parent) el.parent.children.splice(el.parent.children.indexOf(el), 1);
    const index = anchor ? parent.children.indexOf(anchor) : -1;
    parent.children.splice(index < 0 ? parent.children.length : index, 0, el); el.parent = parent;
  },
  remove(el) {
    if (active === el || descendants(el).includes(active!)) active = null;
    if (el.parent) el.parent.children.splice(el.parent.children.indexOf(el), 1);
    el.parent = null;
  },
  parentNode: el => el.parent,
  nextSibling: el => el.parent?.children[el.parent.children.indexOf(el) + 1] ?? null,
});
const cleanups: (() => void)[] = [];
afterEach(() => { for (const cleanup of cleanups.splice(0)) cleanup(); active = null; });
function mountList() {
  const view = reactive({
    query: "", recent: recent.slice(0, 1), found: [] as HomeSessionHit[], searching: false, foundFor: "", tooLong: false,
    hasMore: true, loadingMore: false, moreError: null as string | null, loadMore: vi.fn<() => Promise<boolean>>(),
  });
  const root = node();
  const app = renderer.createApp({ render: () => h(ClientSessions, view) }).use(i18n);
  app.provide(Vue.ssrContextKey, { modules: new Set() });
  app.component("PaletteRow", ClientRow);
  app.component("PgButton", ClientButton);
  for (const name of ["AgentAvatar", "PgBreathingDot", "PgSpinner"]) app.component(name, defineComponent({ render: () => h("span") }));
  app.mount(root); cleanups.push(() => app.unmount());
  const button = descendants(root).find(el => el.tag === "button")!;
  const click = () => (button.props.onClick as () => Promise<void>)();
  button.focus();
  return { view, root, button, click };
}

describe("focus and announcements when recent conversations expand", () => {
  it("focuses the first newly rendered link when the final page removes the button", async () => {
    const { view, root, click } = mountList();
    view.loadMore.mockImplementation(async () => { view.recent = recent; view.hasMore = false; return true; });
    await click();
    expect(descendants(root).some(el => el.tag === "button")).toBe(false);
    expect(active?.dataset.session).toBe("s2");
    expect(announcer.say).toHaveBeenCalledExactlyOnceWith("又列出 1 个会话，已列出 2 个会话");
  });

  it("keeps focus on the loading button until a new row can receive it", async () => {
    const { view, button, click } = mountList();
    let finish!: (applied: boolean) => void;
    view.loadMore.mockImplementation(() => { view.loadingMore = true; return new Promise(resolve => { finish = resolve; }); });
    const loading = click(); await nextTick();
    expect(active).toBe(button);
    expect(button.props["aria-busy"]).toBe("true");
    view.recent = recent; view.hasMore = false; view.loadingMore = false;
    finish(true); await loading;
    expect(active?.dataset.session).toBe("s2");
  });

  it("keeps the retry button focused on failure, then focuses the newly shown row on retry", async () => {
    const { view, button, click } = mountList();
    view.loadMore.mockImplementationOnce(async () => { view.moreError = "连接超时"; return false; });
    await click();
    expect(active).toBe(button);
    expect(announcer.say).toHaveBeenLastCalledWith("会话没能加载：连接超时");
    view.loadMore.mockImplementationOnce(async () => {
      view.moreError = null; view.recent = recent; view.hasMore = false; return true;
    });
    await click();
    expect(active?.dataset.session).toBe("s2");
    expect(announcer.say).toHaveBeenLastCalledWith("又列出 1 个会话，已列出 2 个会话");
  });

  it("keeps focus in the list if later pages have no eligible new conversations", async () => {
    const { view, click } = mountList();
    view.loadMore.mockImplementationOnce(async () => { view.hasMore = false; return true; });
    await click();
    expect(active?.dataset.session).toBe("s1");
    expect(announcer.say).toHaveBeenCalledExactlyOnceWith("已列出全部会话");
  });

  it("does not steal focus or announce a completed expansion after a search starts", async () => {
    const { view, click } = mountList();
    let finish!: (applied: boolean) => void;
    view.loadMore.mockImplementation(() => new Promise(resolve => { finish = resolve; }));
    const loading = click();
    view.query = "穿山甲"; await nextTick();
    const search = node("input"); search.focus();
    view.recent = recent; finish(true); await loading;
    expect(active).toBe(search);
    expect(announcer.say).not.toHaveBeenCalled();
  });
});

describe("an Agent card's \"last used\"", () => {
  it("is a link to that conversation when the server says which one it was", async () => {
    const html = await renderWithWords(AgentCard, {
      agent: agent("ag_c", "代码讲解", { conversation_count: 4, last_conversation_at: new Date(now - 5 * 60_000).toISOString(), last_conversation_id: "s9" }),
      canManage: true,
    });
    const last = html.match(/<a\b[^>]*data-testid="agent-card-last"[^>]*>[\s\S]*?<\/a>/)?.[0];
    expect(attr(last, "href")).toBe("/manage/agents/ag_c/chat?c=s9");
    expect(textOf(last!)).toBe("上次用是 5 分钟前");
    expect(textOf(html)).toContain("4 个会话 · 上次用是 5 分钟前");
  });

  it("stays words without one, and on a draft", async () => {
    const html = await renderWithWords(AgentCard, {
      agent: agent("ag_c", "代码讲解", { conversation_count: 4, last_conversation_at: new Date(now - 5 * 60_000).toISOString() }),
      canManage: true,
    });
    expect(html).not.toContain("agent-card-last");
    expect(textOf(html)).toContain("4 个会话 · 上次用是 5 分钟前");
  });
});

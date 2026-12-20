import { createRenderer, h, nextTick, type Component } from "vue";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { i18n, setLocale } from "@/i18n";
import type { AgentDeletePreview } from "@/agent/platformTypes";
import AgentDeleteSummary from "./AgentDeleteSummary.vue";

// What the delete dialog is told once the server has counted: StudioShell.vue
// keeps "删除" disabled on blocked or unreachable and says why. The count runs
// on mount, so the component is mounted on a small host tree, its template
// left out.
const server = vi.hoisted(() => ({ deletePreview: vi.fn() }));
vi.mock("@/api/platform", async original => ({ ...await original<typeof import("@/api/platform")>(), platformApi: server }));
// The component is compiled for the server under vitest: its setup asks for
// the server-rendering context, as in ContextMeter.compaction.test.ts.
vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));

interface HostNode { tag: string; text: string; children: HostNode[]; parent: HostNode | null }
const host = (tag: string, text = ""): HostNode => ({ tag, text, children: [], parent: null });
const renderer = createRenderer<HostNode, HostNode>({
  createElement: tag => host(tag), createText: text => host("#text", text), createComment: text => host("#comment", text),
  setText: (node, value) => { node.text = value; }, setElementText: (node, value) => { node.text = value; node.children = []; },
  patchProp() {},
  insert(node, parent, anchor) {
    if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1);
    node.parent = parent;
    const at = anchor ? parent.children.indexOf(anchor) : -1;
    if (at < 0) parent.children.push(node); else parent.children.splice(at, 0, node);
  },
  remove(node) { if (node.parent) node.parent.children.splice(node.parent.children.indexOf(node), 1); node.parent = null; },
  parentNode: node => node.parent,
  nextSibling: node => node.parent?.children[node.parent.children.indexOf(node) + 1] ?? null,
});
// Its setup and lifecycle, without the server-side template vitest compiles.
const Summary = { ...(AgentDeleteSummary as object), ssrRender: undefined, render: () => null } as Component;

const counted = (more: Partial<AgentDeletePreview> = {}): AgentDeletePreview => ({
  sessions_mine: 0, sessions_others: 0, accounts_others: 0, workflows: 0, schedules: 0, sentinels: 0,
  web_services: [], web_services_others: 0, rooms_dissolved: 0, rooms_left: 0, rooms: [], folder_bytes: 0, folder_files: 0, ...more,
});

async function told(answer: () => Promise<AgentDeletePreview>) {
  server.deletePreview.mockImplementationOnce(answer);
  const states: unknown[] = [];
  const app = renderer.createApp({ render: () => h(Summary, { agentId: "ag_1", onState: (state: unknown) => states.push(state) }) }).use(i18n);
  app.mount(host("root"));
  for (let i = 0; i < 6; i++) await Promise.resolve();
  await nextTick();
  app.unmount();
  return states;
}

describe("what the delete dialog is told of the count", () => {
  beforeEach(() => { setLocale("zh-CN"); server.deletePreview.mockReset(); });

  it("says the Web services cannot be read when the server cannot open their store", async () => {
    expect(await told(async () => counted({ blocked: "web_service_unreachable" }))).toEqual([
      { ready: false, blocked: false, unreachable: false, services: false },
      { ready: true, blocked: false, unreachable: true, services: false },
    ]);
    expect(server.deletePreview).toHaveBeenCalledWith("ag_1");
  });

  it("tells a busy service apart from an unreadable store", async () => {
    const states = await told(async () => counted({ blocked: "web_service_busy", web_services: [{ id: "u1", name: "站点", busy: true }] }));
    expect(states[states.length - 1]).toEqual({ ready: true, blocked: true, unreachable: false, services: true });
  });

  it("lets a count that failed through", async () => {
    const states = await told(async () => { throw new Error("网络断了"); });
    expect(states[states.length - 1]).toEqual({ ready: true, blocked: false, unreachable: false, services: false });
  });
});

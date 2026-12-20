import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, ref } from "vue";
import { setLocale } from "@/i18n";

const host = vi.hoisted(() => ({ pushed: [] as { key: string; title: string; body: string }[], inFront: false, offer: false, marked: 0 }));
vi.mock("./notifications", async (original) => {
  const real = await original<typeof import("./notifications")>();
  return {
    ...real,
    notifier: { push: (notice: { key: string; title: string; body: string } | null) => { if (notice) host.pushed.push(notice); return !!notice; } },
    pageInFront: () => host.inFront,
    shouldOffer: () => host.offer,
    markOffered: () => { host.marked++; },
    onNotificationOpen: vi.fn(),
  };
});
import { notifyOffer } from "./notifications";
import { useRunNotices } from "./useRunNotices";

const listeners = new Map<string, () => void>();
beforeEach(() => {
  setLocale("zh-CN");
  Object.assign(host, { pushed: [], inFront: false, offer: false, marked: 0 });
  notifyOffer.value = null;
  listeners.clear();
  const target = { addEventListener: (name: string, fn: () => void) => listeners.set(name, fn), removeEventListener: vi.fn() };
  vi.stubGlobal("document", { ...target, hidden: true });
  vi.stubGlobal("window", target);
});
afterEach(() => { vi.unstubAllGlobals(); });

function page() {
  const state = {
    sid: ref<string | null>("s1"), switching: ref(false), active: ref(false), runId: ref<string | undefined>(), endReason: ref<string | undefined>(),
    error: ref<string | null>(null), approvals: ref<{ id: string; tool?: string; args?: unknown }[]>([]), questions: ref<{ id: string; detail?: string }[]>([]),
    took: ref<number | undefined>(),
  };
  let now = 0;
  const scope = effectScope();
  const notices = scope.run(() => useRunNotices({
    sessionId: () => state.sid.value, switching: () => state.switching.value, active: () => state.active.value, runId: () => state.runId.value,
    endReason: () => state.endReason.value, error: () => state.error.value, agentName: () => "代码讲解", title: () => "梳理登录模块",
    lastAnswer: () => "## 结论\n\n改了 4 个文件。", took: () => state.took.value, approvals: () => state.approvals.value, questions: () => state.questions.value,
  }, () => now))!;
  return { state, scope, notices, at: (ms: number) => { now = ms; } };
}
const presence = () => { for (const name of ["visibilitychange", "focus", "blur"]) expect(listeners.has(name)).toBe(true); listeners.get("visibilitychange")!(); };

describe("a run's end on the page", () => {
  it("is told when it took long, by the answer's sentence and the run's name", async () => {
    const { state, at, notices } = page();
    at(1_000); state.active.value = true; state.runId.value = "r1"; await nextTick();
    expect(notices.known("s1")).toEqual({ startedAt: 1_000, runId: "r1" });
    at(61_000); state.active.value = false; await nextTick();
    expect(host.pushed).toEqual([expect.objectContaining({ key: "run:s1:r1", title: "代码讲解 · 已完成", body: "梳理登录模块：改了 4 个文件。" })]);
    expect(notices.known("s1")).toBeUndefined();
  });

  it("is not told when short, stopped by the user, or ended waiting on a person", async () => {
    const { state, at } = page();
    at(0); state.active.value = true; await nextTick(); at(5_000); state.active.value = false; await nextTick();
    at(10_000); state.active.value = true; await nextTick(); state.endReason.value = "aborted"; at(90_000); state.active.value = false; await nextTick();
    state.endReason.value = "waiting_human"; at(100_000); state.active.value = true; await nextTick(); at(190_000); state.active.value = false; await nextTick();
    expect(host.pushed).toEqual([]);
  });

  it("is told when an error stopped it, with the error", async () => {
    const { state, at } = page();
    at(0); state.active.value = true; await nextTick();
    state.error.value = "模型没有回应"; at(3_000); state.active.value = false; await nextTick();
    expect(host.pushed).toEqual([expect.objectContaining({ title: "代码讲解 · 出错停下了", body: "梳理登录模块：模型没有回应" })]);
  });

  it("is not mistaken for one when the page switches conversations", async () => {
    const { state, at } = page();
    at(0); state.active.value = true; await nextTick();
    state.switching.value = true; state.sid.value = "s2"; at(60_000); state.active.value = false; await nextTick();
    state.switching.value = false; await nextTick();
    expect(host.pushed).toEqual([]);
  });
});

describe("what waits on the user", () => {
  it("is told as it appears, once, and not what was already showing", async () => {
    const { state } = page();
    state.approvals.value = [{ id: "g1", tool: "bash", args: { command: "npm test" } }]; await nextTick();
    state.approvals.value = [{ id: "g1" }, { id: "g2", tool: "edit", args: { path: "src/a.go" } }]; await nextTick();
    state.questions.value = [{ id: "q1", detail: "用哪个分支？" }]; await nextTick();
    state.approvals.value = [...state.approvals.value]; await nextTick();
    expect(host.pushed.map((n) => [n.key, n.title, n.body])).toEqual([
      ["wait:s1:g1", "代码讲解 · 等你确认", "要运行命令 npm test，允许吗？"],
      ["wait:s1:g2", "代码讲解 · 等你确认", "要改动 src/a.go，允许吗？"],
      ["wait:s1:q1", "代码讲解 · 等你回答", "用哪个分支？"],
    ]);
  });
});

describe("the one question", () => {
  it("is asked once the user is back, not while they are away", async () => {
    host.offer = true;
    const { state, at } = page();
    at(0); state.active.value = true; await nextTick(); at(120_000); state.active.value = false; await nextTick();
    expect(notifyOffer.value).toBeNull();
    host.inFront = true; presence();
    expect(notifyOffer.value).toEqual({ sessionId: "s1", tookMs: 120_000 });
    expect(host.marked).toBe(1);
    notifyOffer.value = null; presence();
    expect(notifyOffer.value).toBeNull();
  });

  it("is asked at once when the end only reached the page as the user came back", async () => {
    host.offer = true; host.inFront = true;
    const { state, at } = page();
    at(0); state.active.value = true; await nextTick();
    host.inFront = false; presence();
    host.inFront = true; presence();
    at(90_000); state.active.value = false; await nextTick();
    expect(notifyOffer.value).toEqual({ sessionId: "s1", tookMs: 90_000 });
  });

  it("says how long the run took by the conversation's clock, not by how long the user was away", async () => {
    host.offer = true; host.inFront = true;
    const { state, at } = page();
    at(0); state.active.value = true; await nextTick();
    host.inFront = false; presence();
    host.inFront = true; presence();
    state.took.value = 34_000; at(600_000); state.active.value = false; await nextTick();
    expect(notifyOffer.value).toEqual({ sessionId: "s1", tookMs: 34_000 });
  });

  it("is not asked about a run the user watched end", async () => {
    host.inFront = true;
    const { state, at } = page();
    at(0); state.active.value = true; await nextTick(); at(90_000); state.active.value = false; await nextTick();
    expect(notifyOffer.value).toBeNull();
  });
});

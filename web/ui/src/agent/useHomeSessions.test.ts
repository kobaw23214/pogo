import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, nextTick, reactive } from "vue";
import type { SessionInfo } from "@/api/types";
import type { PlatformAgent } from "./platformTypes";

const host = vi.hoisted(() => ({ page: vi.fn(), search: vi.fn(), activity: vi.fn() }));
vi.mock("@/api/client", () => ({ api: { sessionPage: host.page, sessionSearch: host.search, sessionsActivity: host.activity } }));
import { useHomeSessions } from "./useHomeSessions";

const agent: PlatformAgent = {
  id: "a", name: "Agent", description: "", instructions: "", model: "m", color: "", icon: "spark", category: "general",
  starters: [], status: "ready", revision: 1, created_at: "", updated_at: "", conversation_count: 0,
};
const rows = (start: number, count: number): SessionInfo[] => Array.from({ length: count }, (_, i) => ({
  id: `s${start + i}`, path: "", title: `Session ${start + i}`, messages: 1, updated: 1000 - start - i, agent_id: "a",
}));
const page = (sessions: SessionInfo[], next?: string) => ({ sessions, cwd: "", next });
const scopes: ReturnType<typeof effectScope>[] = [];
function mount() {
  const context = reactive({ agents: [agent], active: true, query: "" });
  const scope = effectScope(); scopes.push(scope);
  const state = scope.run(() => useHomeSessions(() => context))!;
  return { state, context, scope };
}
async function flush() { for (let i = 0; i < 20; i++) await Promise.resolve(); await nextTick(); }
function deferred<T>() {
  let resolve!: (value: T) => void, reject!: (issue: unknown) => void;
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
}
beforeEach(() => {
  vi.useFakeTimers();
  host.page.mockReset().mockResolvedValue(page(rows(0, 30), "p2"));
  host.search.mockReset().mockResolvedValue({ hits: [], q: "" });
  host.activity.mockReset().mockResolvedValue({ busy: [], waiting: [] });
});
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop();
  vi.useRealTimers();
});

describe("paging recent conversations on the Agents page", () => {
  it("shows five first, uses cached rows, then follows the cursor until the end", async () => {
    host.page.mockResolvedValueOnce(page(rows(0, 30), "p2")).mockResolvedValueOnce(page(rows(30, 30)));
    const { state } = mount(); await flush();
    expect(host.page).toHaveBeenCalledExactlyOnceWith(30, undefined, expect.any(AbortSignal));
    expect(state.recent.value).toHaveLength(5);
    expect(state.hasMore.value).toBe(true);
    expect(await state.loadMore()).toBe(true);
    expect(state.recent.value).toHaveLength(25);
    expect(host.page).toHaveBeenCalledTimes(1);
    expect(await state.loadMore()).toBe(true);
    expect(state.recent.value).toHaveLength(45);
    expect(host.page).toHaveBeenLastCalledWith(30, "p2", expect.any(AbortSignal));
    expect(state.hasMore.value).toBe(true);
    expect(await state.loadMore()).toBe(true);
    expect(state.recent.value).toHaveLength(60);
    expect(state.hasMore.value).toBe(false);
    expect(await state.loadMore()).toBe(false);
    expect(host.page).toHaveBeenCalledTimes(2);
  });

  it("has no more for five or fewer conversations", async () => {
    host.page.mockResolvedValue(page(rows(0, 5)));
    const { state } = mount(); await flush();
    expect(state.recent.value).toHaveLength(5);
    expect(state.hasMore.value).toBe(false);
    expect(await state.loadMore()).toBe(false);
    expect(host.page).toHaveBeenCalledTimes(1);
  });

  it("reads past filtered pages and old pinned conversations, four pages per 查看全部", async () => {
    const pinned = { ...rows(999, 1)[0]!, pinned: true };
    host.page.mockResolvedValueOnce(page([pinned, ...rows(0, 6)], "p2"));
    for (let i = 0; i < 5; i++) {
      host.page.mockResolvedValueOnce(page(rows(10 + i * 30, 30).map(row => ({ ...row, agent_id: undefined })), `p${i + 3}`));
    }
    const newer = rows(170, 20);
    host.page.mockResolvedValueOnce(page(newer));
    const { state } = mount(); await flush();
    expect(state.recent.value.map(row => row.session.id)).toEqual(["s0", "s1", "s2", "s3", "s4"]);
    expect(await state.loadMore()).toBe(true);
    // One 查看全部 reads at most four pages; past them the button stays.
    expect(host.page).toHaveBeenCalledTimes(5);
    // The six read so far, and the old pinned one after them.
    expect(state.recent.value.map(row => row.session.id)).toEqual(["s0", "s1", "s2", "s3", "s4", "s5", pinned.id]);
    expect(state.hasMore.value).toBe(true);
    expect(await state.loadMore()).toBe(true);
    expect(host.page).toHaveBeenCalledTimes(7);
    expect(state.recent.value).toHaveLength(27);
    expect(state.recent.value[26]!.session.id).toBe(pinned.id);
    expect(state.hasMore.value).toBe(false);
  });

  it("does not offer more when the only unread rows would be filtered out", async () => {
    host.page.mockResolvedValueOnce(page(rows(0, 5), "p2"))
      .mockResolvedValueOnce(page(rows(5, 30).map(row => ({ ...row, messages: 0 }))));
    const { state } = mount(); await flush();
    expect(host.page).toHaveBeenCalledTimes(2);
    expect(state.recent.value).toHaveLength(5);
    expect(state.hasMore.value).toBe(false);
  });

  it("keeps the visible list on failure, retries the failed cursor, and blocks duplicate loads", async () => {
    host.page.mockResolvedValueOnce(page(rows(0, 6), "p2"))
      .mockResolvedValueOnce(page(rows(6, 6), "p3"));
    const pending = deferred<ReturnType<typeof page>>();
    host.page.mockReturnValueOnce(pending.promise);
    const { state } = mount(); await flush();
    const before = state.recent.value;
    const loading = state.loadMore(); await flush();
    expect(state.loadingMore.value).toBe(true);
    expect(await state.loadMore()).toBe(false);
    // A background refresh cannot abort the person's explicit request.
    await state.refresh();
    expect(host.page).toHaveBeenCalledTimes(3);
    pending.reject(new Error("Connection lost"));
    expect(await loading).toBe(false);
    expect(state.recent.value).toEqual(before);
    expect(state.loadingMore.value).toBe(false);
    expect(state.moreError.value).toBe("Connection lost");
    expect(state.hasMore.value).toBe(true);
    host.page.mockResolvedValueOnce(page(rows(12, 18)));
    expect(await state.loadMore()).toBe(true);
    expect(host.page).toHaveBeenLastCalledWith(30, "p3", expect.any(AbortSignal));
    expect(state.recent.value).toHaveLength(25);
    expect(state.moreError.value).toBeNull();
  });

  it("keeps the expanded length on refresh and does not mix an aborted refresh with a next page", async () => {
    const { state } = mount(); await flush(); await state.loadMore();
    const pending = deferred<ReturnType<typeof page>>(); host.page.mockReturnValueOnce(pending.promise);
    const refreshing = state.refresh();
    host.page.mockResolvedValueOnce(page(rows(30, 30)));
    expect(await state.loadMore()).toBe(true);
    const aborted = host.page.mock.calls[1]![2] as AbortSignal;
    expect(aborted.aborted).toBe(true);
    pending.resolve(page(rows(90, 5))); await refreshing;
    expect(state.recent.value).toHaveLength(45);
    expect(state.recent.value[0]!.session.id).toBe("s0");
    host.page.mockResolvedValueOnce(page(rows(0, 60)));
    await state.refresh();
    expect(state.recent.value).toHaveLength(45);
  });

  it("leaves search unchanged and ignores load-more requests while searching", async () => {
    const { state, context } = mount(); await flush(); await state.loadMore();
    context.query = "Session";
    host.search.mockResolvedValueOnce({ hits: rows(0, 20).map(row => ({ ...row, score: -1 })), q: "Session" });
    await nextTick(); await vi.advanceTimersByTimeAsync(250); await flush();
    expect(host.search).toHaveBeenCalledExactlyOnceWith("Session", 30, expect.any(AbortSignal));
    expect(state.found.value).toHaveLength(8);
    expect(state.foundFor.value).toBe("Session");
    expect(await state.loadMore()).toBe(false);
    expect(host.page).toHaveBeenCalledTimes(1);
    context.query = ""; await flush();
    expect(state.found.value).toEqual([]);
    expect(state.recent.value).toHaveLength(25);
  });

  it.each(["leave", "dispose"])("ignores a late next page after %s", async action => {
    host.page.mockResolvedValueOnce(page(rows(0, 6), "p2"));
    const { state, context, scope } = mount(); await flush();
    const pending = deferred<ReturnType<typeof page>>(); host.page.mockReturnValueOnce(pending.promise);
    const loading = state.loadMore();
    const signal = host.page.mock.calls[1]![2] as AbortSignal;
    if (action === "leave") { context.active = false; await nextTick(); } else scope.stop();
    expect(signal.aborted).toBe(true);
    pending.resolve(page(rows(6, 30)));
    expect(await loading).toBe(false);
    expect(state.recent.value).toHaveLength(5);
    expect(state.moreError.value).toBeNull();
  });
});

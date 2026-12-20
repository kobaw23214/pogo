import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { effectScope, reactive, ref, type ComputedRef, type Ref } from "vue";
import { api } from "@/api/client";
import type { MemoryConsolidationView, MemoryNoteVersion, MemoryProposalItem } from "@/api/types";
import MemoryConsolidation from "./MemoryConsolidation.vue";
import MemoryHistory from "./MemoryHistory.vue";

vi.mock("vue", async original => ({ ...await original<typeof import("vue")>(), useSSRContext: () => ({ modules: new Set() }) }));
vi.mock("vue-i18n", () => ({ useI18n: () => ({ t: (key: string) => key, locale: ref("en") }) }));
vi.mock("@/api/client", () => ({ api: {
  memoryConsolidation: vi.fn(), consolidateMemory: vi.fn(), memoryHistory: vi.fn(), restoreMemoryVersion: vi.fn(),
} }));
vi.mock("./ConfirmDialog.vue", () => ({ default: {} }));

const item = (id: string, kind: MemoryProposalItem["kind"], status: MemoryProposalItem["status"] = "applied"): MemoryProposalItem =>
  ({ id, kind, path: `${id}.md`, status, content: "新内容", before: "旧内容", description: "一句话" });
const view = (extra: Partial<MemoryConsolidationView> = {}): MemoryConsolidationView => ({ running: false, automatic: false, proposal: null, ...extra });
const proposal = (items: MemoryProposalItem[]) => ({ id: "mp_1", created_at: "2026-11-10T01:00:00Z", sessions: 3, model: "m", input_tokens: 12000, output_tokens: 800, items });

interface Panel {
  view: Ref<MemoryConsolidationView | null>;
  proposal: ComputedRef<MemoryConsolidationView["proposal"]>;
  stats: ComputedRef<{ runs: number; sessions: number; k: number; written: number; unapplied: number } | null>;
  confirm: Ref<{ ask: () => Promise<boolean> } | null>;
  start(): Promise<void>;
  review?: unknown;
}
interface History {
  versions: Ref<MemoryNoteVersion[] | null>;
  error: Ref<string>;
  confirm: Ref<{ ask: () => Promise<boolean> } | null>;
  onToggle(event: Event): void;
  restore(version: MemoryNoteVersion): Promise<void>;
}
const scopes: ReturnType<typeof effectScope>[] = [];
function mountPanel(writable = true) {
  const props = reactive({ scopeId: "agent:ag_a", writable });
  const emit = vi.fn();
  const scope = effectScope(); scopes.push(scope);
  const panel = scope.run(() => (MemoryConsolidation as unknown as { setup(p: unknown, c: unknown): Panel }).setup(props, { emit, expose() {} }))!;
  return { panel, emit, props };
}
beforeEach(() => {
  vi.useFakeTimers();
  for (const fn of Object.values(api) as ReturnType<typeof vi.fn>[]) fn.mockReset();
});
afterEach(() => { scopes.splice(0).forEach(scope => scope.stop()); vi.useRealTimers(); });

describe("the record of a memory consolidation", () => {
  it("shows what the last run changed, with nothing to decide", async () => {
    vi.mocked(api.memoryConsolidation).mockResolvedValue(view({ proposal: proposal([item("i1", "update"), item("i2", "conflict", "skipped"), item("i3", "add", "expired")]) }));
    const { panel } = mountPanel();
    await vi.waitFor(() => expect(panel.view.value?.proposal?.id).toBe("mp_1"));
    expect(api.memoryConsolidation).toHaveBeenCalledWith("agent:ag_a");
    expect(panel.proposal.value?.items.map(i => i.status)).toEqual(["applied", "skipped", "expired"]);
    // A run writes what it finds: the panel has no way to accept or reject.
    expect(panel.review).toBeUndefined();
  });

  it("follows a run to its end and tells the page to reload", async () => {
    vi.mocked(api.memoryConsolidation).mockResolvedValueOnce(view({ running: true })).mockResolvedValueOnce(view({ running: true })).mockResolvedValue(view({ proposal: proposal([item("i1", "describe")]) }));
    const { panel, emit } = mountPanel();
    await vi.waitFor(() => expect(panel.view.value?.running).toBe(true));
    await vi.advanceTimersByTimeAsync(2500);
    await vi.advanceTimersByTimeAsync(2500);
    await vi.waitFor(() => expect(panel.view.value?.running).toBe(false));
    expect(emit).toHaveBeenCalledWith("applied");
    await vi.advanceTimersByTimeAsync(10000);
    expect(api.memoryConsolidation).toHaveBeenCalledTimes(3);
  });

  it("starts a run only after a confirmation, whatever the last one left", async () => {
    vi.mocked(api.memoryConsolidation).mockResolvedValue(view({ proposal: proposal([item("i1", "update"), item("i2", "add", "failed")]) }));
    vi.mocked(api.consolidateMemory).mockResolvedValue(view({ running: true }));
    const { panel } = mountPanel();
    await vi.waitFor(() => expect(panel.view.value).not.toBeNull());
    panel.confirm.value = { ask: vi.fn(async () => false) };
    await panel.start();
    expect(api.consolidateMemory).not.toHaveBeenCalled();
    panel.confirm.value = { ask: vi.fn(async () => true) };
    await panel.start();
    expect(api.consolidateMemory).toHaveBeenCalledExactlyOnceWith("agent:ag_a");
    expect(panel.view.value?.running).toBe(true);

    const readOnly = mountPanel(false);
    await vi.waitFor(() => expect(readOnly.panel.view.value).not.toBeNull());
    readOnly.panel.confirm.value = { ask: vi.fn(async () => true) };
    await readOnly.panel.start();
    expect(api.consolidateMemory).toHaveBeenCalledTimes(1);
  });

  it("shows what the consolidations cost and wrote", async () => {
    // Runs that wrote for themselves, and the decisions of the time changes waited for a person.
    const numbers = { runs: 5, scheduled: 4, failed: 0, sessions_read: 30, input_tokens: 129668, output_tokens: 97888, proposed: 30, applied: 7, skipped: 1, accepted: 12, rejected: 10, stale: 1, not_written: 1 };
    vi.mocked(api.memoryConsolidation).mockResolvedValueOnce(view({ stats: { ...numbers, runs: 0 } })).mockResolvedValue(view({ stats: numbers }));
    const { panel, props } = mountPanel();
    await vi.waitFor(() => expect(panel.view.value).not.toBeNull());
    expect(panel.stats.value).toBeNull(); // never consolidated: nothing to say
    props.scopeId = "agent:ag_b";
    await vi.waitFor(() => expect(panel.stats.value).not.toBeNull());
    expect(panel.stats.value).toEqual({ runs: 5, sessions: 30, k: 228, written: 19, unapplied: 13 });
  });
});

describe("a note's earlier versions", () => {
  function mountHistory() {
    const emit = vi.fn();
    const scope = effectScope(); scopes.push(scope);
    const history = scope.run(() => (MemoryHistory as unknown as { setup(p: unknown, c: unknown): History }).setup(reactive({ scopeId: "agent:ag_a", path: "deploy.md", writable: true }), { emit, expose() {} }))!;
    return { history, emit };
  }
  const version: MemoryNoteVersion = { id: "deploy.1794200000000.md", saved_at: "2026-11-09T10:00:00Z", type: "project", content: "部署目录 /srv/old\n", origin: "manual", size_bytes: 40 };

  it("loads the versions when opened and restores one after a confirmation", async () => {
    vi.mocked(api.memoryHistory).mockResolvedValue({ versions: [version] });
    vi.mocked(api.restoreMemoryVersion).mockResolvedValue({ path: "deploy.md", type: "project", content: "部署目录 /srv/old\n", modified: "", origin: "manual", size_bytes: 40 });
    const { history, emit } = mountHistory();
    expect(api.memoryHistory).not.toHaveBeenCalled();
    history.onToggle({ target: { open: true } } as unknown as Event);
    await vi.waitFor(() => expect(history.versions.value).toHaveLength(1));
    expect(api.memoryHistory).toHaveBeenCalledWith("agent:ag_a", "deploy.md");
    history.confirm.value = { ask: vi.fn(async () => true) };
    await history.restore(version);
    expect(api.restoreMemoryVersion).toHaveBeenCalledWith("agent:ag_a", { path: "deploy.md", version: version.id });
    expect(emit).toHaveBeenCalledWith("restored");
  });

  it("translates a full-memory restore rejection without emitting success", async () => {
    const { history, emit } = mountHistory();
    history.confirm.value = { ask: vi.fn(async () => true) };
    vi.mocked(api.restoreMemoryVersion).mockRejectedValueOnce(Object.assign(new Error("memory_budget_exceeded"), {
      status: 413, details: { error: "memory_budget_exceeded" },
    }));
    await history.restore(version);
    expect(history.error.value).toBe("memoryPanel.budgetExceeded");
    expect(emit).not.toHaveBeenCalled();
  });
});

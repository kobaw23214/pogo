import { computed, onScopeDispose, shallowRef, watch } from "vue";
import { type DependencyFill, type FillFile, type FillTarget, type RepositoryKind, type RepositoryProblem } from "@/api/webDependencies";
import { adminProblem } from "./adminProblem";
import type { DependenciesStore } from "./useDependencies";

/** How often a fill that goes on is looked at. */
export const FILL_POLL_MS = 1000;

const KINDS: readonly RepositoryKind[] = ["maven", "go", "pypi", "npm"];

/** Something that builds here did not get, once, with how often. */
export interface MissedThing {
  kind: RepositoryKind;
  path: string;
  count: number;
  at: string;
  code: string;
  /** It is there by now: filled in since, and listed until the next build. */
  present?: boolean;
}

/**
 * Filling in dependencies (Settings › Web services): what builds of this
 * installation did not get, which another one that can reach the repositories
 * gets from a list of them; and a fill of this one, which goes on in the proxy
 * while the page is closed. What is missed and is there by now is not missing.
 */
export function useDependencyFill({ active, store }: { active: () => boolean; store: DependenciesStore }) {
  const api = store.api;
  const problems = shallowRef<RepositoryProblem[] | null>(null);
  const fill = shallowRef<DependencyFill | null>(null);
  /** The proxy can fill: an older one has no such thing. */
  const hasFill = computed(() => !!store.state.value?.features?.includes("fill"));
  let timer: ReturnType<typeof setTimeout> | undefined;
  let disposed = false;

  /** What builds here missed, each once, the latest first: what is missing still,
   *  then what was filled in since (the server lists that until the next build). */
  const missed = computed<MissedThing[]>(() => {
    const seen = new Map<string, MissedThing>();
    for (const problem of problems.value ?? []) {
      if (problem.code === "stale" || !problem.kind) continue;
      const key = `${problem.kind} ${problem.path}`;
      const known = seen.get(key);
      if (known) known.count += problem.count;
      else seen.set(key, { kind: problem.kind, path: problem.path, count: problem.count, at: problem.at, code: problem.code, present: !!problem.present });
    }
    const all = [...seen.values()];
    return [...all.filter((thing) => !thing.present), ...all.filter((thing) => thing.present)];
  });
  /** What is missing here now. */
  const missing = computed(() => missed.value.filter((thing) => !thing.present));
  /** Of what is missing, how much of each kind, in the order of the repositories. */
  const missingKinds = computed(() => KINDS.map((kind) => ({ kind, count: missing.value.filter((thing) => thing.kind === kind).length })).filter((row) => row.count));

  async function loadMissing() {
    try {
      const answer = await api.problems();
      if (!disposed) problems.value = answer.problems;
    } catch {
      // What was known stays: the list is a help, not the state of anything.
      if (!disposed && !problems.value) problems.value = [];
    }
  }

  function schedule() {
    clearTimeout(timer);
    if (!disposed && active() && fill.value?.state === "running") timer = setTimeout(() => void loadFill(), FILL_POLL_MS);
  }

  async function loadFill() {
    if (!hasFill.value) return;
    try {
      const now = await api.fill();
      if (!disposed) fill.value = now;
    } catch (cause) {
      if (!disposed && adminProblem(cause).code === "NO_FILL") fill.value = null;
    }
    schedule();
  }

  const refresh = () => Promise.all([loadMissing(), loadFill()]);

  /** Begins a fill. Its refusal is the caller's to say. */
  async function start(files: FillFile[], target: FillTarget): Promise<DependencyFill> {
    const started = await api.startFill(files, target);
    if (!disposed) fill.value = started;
    schedule();
    return started;
  }

  async function stop() {
    const stopped = await api.stopFill();
    if (!disposed) fill.value = stopped;
    schedule();
  }

  watch(active, (now) => {
    if (now) void refresh();
    else clearTimeout(timer);
  }, { immediate: true });
  // Once the proxy says that it can, and whenever the cache has changed:
  // what was missed may be there now.
  watch(hasFill, (now) => { if (now && !fill.value) void loadFill(); });
  watch(() => store.state.value?.cache.entries, (now, before) => { if (before !== undefined && now !== before) void loadMissing(); });
  // A fill that has ended has filled the cache.
  watch(() => fill.value?.state, (now, before) => { if (before === "running" && now !== "running") void store.refresh(); });
  onScopeDispose(() => {
    disposed = true;
    clearTimeout(timer);
  });

  return { problems, missed, missing, missingKinds, fill, hasFill, loadMissing, loadFill, refresh, start, stop, api, dependencies: store };
}

export type DependencyFillStore = ReturnType<typeof useDependencyFill>;

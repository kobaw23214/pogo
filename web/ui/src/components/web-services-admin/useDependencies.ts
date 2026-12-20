import { computed, onScopeDispose, ref, shallowRef, triggerRef, watch, type ShallowRef } from "vue";
import { gt } from "@/i18n";
import { webDependenciesApi, type DependencyRepository, type DependencyState, type RepositoryCheck, type RepositoryKind, type WebDependenciesApi } from "@/api/webDependencies";
import { toast } from "@/components/base";
import { adminProblem, type AdminProblem } from "./adminProblem";
import { addressOf, changedFields, draftKey, draftOf, problemsOf, rebase, settingsOf, type RepositoryDraft, type RepositoryField, type RepositoryProblemKey } from "./repositoryDraft";

/** How often a cache that is still being counted is looked at again. */
export const COUNTING_POLL_MS = 3000;
/** How long what was found of a repository is taken for how it is. */
export const CHECK_KEEPS_MS = 60_000;

/** A test of one draft: the words of a row are only about that draft. */
interface RepositoryTest {
  key: string;
  busy: boolean;
  check?: RepositoryCheck;
  problem?: AdminProblem;
}

/** Why the last save of a repository was turned down, and what of it, where
 *  that is known. */
export interface RepositoryRefusal extends AdminProblem {
  about?: { field: RepositoryField; key: RepositoryProblemKey };
}

const FIELDS: readonly RepositoryField[] = ["url", "account", "file_hosts", "allow_private", "sumdb"];

function refusalOf(cause: unknown): RepositoryRefusal {
  const problem = adminProblem(cause);
  if (problem.code === "ACCOUNT_FOR_ANOTHER_ADDRESS") return { ...problem, about: { field: "account", key: "accountElsewhere" } };
  const said = (cause as { details?: { details?: { field?: unknown } } } | null)?.details?.details?.field;
  const field = problem.code === "INVALID_REPOSITORY" ? FIELDS.find((name) => name === said) : undefined;
  return field ? { ...problem, about: { field, key: "refused" } } : problem;
}

/**
 * The state of the two sections on dependencies: the four repositories as they
 * are saved, a draft of each, what tests of them found, and the cache.
 *
 * A deployment without a dependency proxy has neither section.
 */
export function useDependencies({ active, api = webDependenciesApi }: { active: () => boolean; api?: WebDependenciesApi }) {
  const state = shallowRef<DependencyState | null>(null);
  const drafts = shallowRef(new Map<RepositoryKind, RepositoryDraft>());
  const tests = shallowRef(new Map<RepositoryKind, RepositoryTest>());
  const refusals = shallowRef(new Map<RepositoryKind, RepositoryRefusal>());
  /** Rows whose form is open, and those whose fields say what is wrong with them. */
  const opened = shallowRef(new Set<RepositoryKind>());
  const told = shallowRef(new Set<RepositoryKind>());
  /** Save was pressed while something could not be saved: which repository. */
  const blocked = ref<RepositoryKind | "">("");
  const loadProblem = shallowRef<AdminProblem | null>(null);
  /** When the state was last read, for what is said of it once the proxy stops answering. */
  const readAt = ref(0);
  const loading = ref(false);
  const saving = ref(false);
  let disposed = false;

  const repositories = computed(() => state.value?.repositories ?? []);
  /** What the proxy does beyond what every version does: an older one ignores
   *  what it does not know of, so the page does not offer it. */
  const hasBase = computed(() => !!state.value?.features?.includes("base-library"));
  const hasReview = computed(() => !!state.value?.features?.includes("import-review"));
  /** Local repositories (Maven's, Go's, Python's) besides exports, with a summary first. */
  const hasLocal = computed(() => !!state.value?.features?.includes("local-repositories"));
  /** Every import waits to be looked at first, an export as well, and says where it fits. */
  const hasSummary = computed(() => !!state.value?.features?.includes("import-summary"));
  /** What was read is all there is: the proxy did not answer since. Nothing is changed meanwhile. */
  const stale = computed(() => !!state.value && !!loadProblem.value);
  /** No repository is saved: builds have the cache and nothing else, as a machine without a network does. */
  const noRepositories = computed(() => repositories.value.every((row) => !row.url));
  /** An import that waits for an administrator's choices. */
  const waiting = computed(() => state.value?.review ?? null);
  /** This deployment has no proxy, or this account may not see it. */
  const off = computed(() => !state.value && !!loadProblem.value && (loadProblem.value.code === "FEATURE_DISABLED" || [403, 404].includes(loadProblem.value.status)));
  const known = computed(() => !!state.value || !!loadProblem.value);

  const savedOf = (kind: RepositoryKind): DependencyRepository => repositories.value.find((row) => row.kind === kind)!;
  const draft = (kind: RepositoryKind): RepositoryDraft => drafts.value.get(kind) ?? draftOf(savedOf(kind));
  const changes = (kind: RepositoryKind) => changedFields(savedOf(kind), draft(kind));
  const isChanged = (kind: RepositoryKind) => changes(kind).length > 0;
  const keyOf = (kind: RepositoryKind) => draftKey(savedOf(kind), draft(kind));
  const changedKinds = computed(() => repositories.value.map((row) => row.kind).filter(isChanged));
  const changeCount = computed(() => changedKinds.value.reduce((sum, kind) => sum + changes(kind).length, 0));

  function put<V>(map: ShallowRef<Map<RepositoryKind, V>>, kind: RepositoryKind, value: V | null) {
    if (value === null) map.value.delete(kind);
    else map.value.set(kind, value);
    triggerRef(map);
  }
  function mark(set: ShallowRef<Set<RepositoryKind>>, kind: RepositoryKind, on: boolean) {
    if (on) set.value.add(kind);
    else set.value.delete(kind);
    triggerRef(set);
  }

  // ── reading ────────────────────────────────────────────────────────────────
  let serial = 0;
  let pollTimer: ReturnType<typeof setTimeout> | undefined;

  function adopt(next: DependencyState) {
    for (const after of next.repositories) {
      const before = repositories.value.find((row) => row.kind === after.kind);
      const mine = drafts.value.get(after.kind);
      // Edits stay, on top of what somebody else may have saved meanwhile.
      if (before && mine) drafts.value.set(after.kind, rebase(mine, before, after));
    }
    state.value = next;
    triggerRef(drafts);
  }

  async function read(ask: boolean) {
    const ticket = ++serial;
    clearTimeout(pollTimer);
    loading.value = true;
    try {
      const next = await api.state();
      if (disposed || ticket !== serial) return;
      adopt(next);
      loadProblem.value = null;
      readAt.value = Date.now();
      if (ask && active()) askAll();
      // Still counting, or importing what the installation came with: the numbers will change.
      const importing = next.seeds?.some((seed) => seed.state === "importing" || seed.state === "pending");
      if ((next.cache.counting || importing) && active()) pollTimer = setTimeout(() => void refresh(), COUNTING_POLL_MS);
    } catch (cause) {
      if (!disposed && ticket === serial) loadProblem.value = adminProblem(cause);
    } finally {
      if (!disposed && ticket === serial) loading.value = false;
    }
  }
  const load = () => read(true);
  /** Without asking the repositories: what was done was about the cache. */
  const refresh = () => read(false);

  /** Asks each repository when the page opens, though not again a moment later.
   *  The proxy remembers what it found until it is restarted. */
  function askAll() {
    for (const row of repositories.value) {
      const last = tests.value.get(row.kind);
      const known = !!last && !!row.check && Date.now() - Date.parse(row.check.at) < CHECK_KEEPS_MS;
      if (!isChanged(row.kind) && !last?.busy && !known) void test(row.kind);
    }
  }

  // ── editing ────────────────────────────────────────────────────────────────
  function edit(kind: RepositoryKind, change: Partial<RepositoryDraft>) {
    if (saving.value) return;
    put(drafts, kind, { ...draft(kind), ...change });
    // What was being asked is no longer what is on the page.
    const asked = tests.value.get(kind);
    if (asked?.busy && asked.key !== keyOf(kind)) {
      stopTest(kind);
      put(tests, kind, null);
    }
    put(refusals, kind, null);
    if (blocked.value === kind) blocked.value = "";
    if (!isChanged(kind)) mark(told, kind, false);
  }

  function toggle(kind: RepositoryKind, open = !opened.value.has(kind)) {
    mark(opened, kind, open);
  }

  function discard() {
    for (const row of repositories.value) {
      // A test of something that was not saved says nothing about what is.
      if (isChanged(row.kind)) {
        stopTest(row.kind);
        put(tests, row.kind, null);
      }
    }
    drafts.value = new Map();
    refusals.value = new Map();
    told.value = new Set();
    blocked.value = "";
  }

  /** What is wrong with a row's fields, once it is time to say so. */
  function problems(kind: RepositoryKind): Partial<Record<RepositoryField, RepositoryProblemKey>> {
    const about = refusals.value.get(kind)?.about;
    const said = told.value.has(kind) ? problemsOf(savedOf(kind), draft(kind)) : {};
    return about ? { [about.field]: about.key, ...said } : said;
  }

  // ── testing ────────────────────────────────────────────────────────────────
  const asking = new Map<RepositoryKind, AbortController>();

  function stopTest(kind: RepositoryKind) {
    asking.get(kind)?.abort();
    asking.delete(kind);
  }

  /** Asks whether the repository answers, as it is on the page. False when there
   *  is nothing to ask, or the answer is no longer about what is on the page. */
  async function test(kind: RepositoryKind): Promise<boolean> {
    const saved = savedOf(kind);
    const now = draft(kind);
    if (!addressOf(now) || saving.value) return false;
    if (Object.keys(problemsOf(saved, now)).length) {
      mark(told, kind, true);
      toggle(kind, true);
      return false;
    }
    const key = keyOf(kind);
    const changed = isChanged(kind);
    stopTest(kind);
    const abort = new AbortController();
    asking.set(kind, abort);
    put(tests, kind, { key, busy: true });
    let outcome: Omit<RepositoryTest, "key" | "busy">;
    try {
      outcome = { check: await api.test(kind, changed ? settingsOf(saved, now) : null, abort.signal) };
    } catch (cause) {
      outcome = { problem: adminProblem(cause) };
    }
    if (disposed || abort.signal.aborted) return false;
    asking.delete(kind);
    put(tests, kind, { key, busy: false, ...outcome });
    // Found of what is saved, it stays known while a draft is tried out.
    if (!changed && outcome.check) replace({ ...savedOf(kind), check: outcome.check });
    return true;
  }

  /** The test that is about the row as it is on the page. */
  const testOf = (kind: RepositoryKind): RepositoryTest | undefined => {
    const last = tests.value.get(kind);
    return last?.key === keyOf(kind) ? last : undefined;
  };
  const isTesting = (kind: RepositoryKind) => !!testOf(kind)?.busy;
  /** What is known of the row as it is on the page. */
  function checkOf(kind: RepositoryKind): RepositoryCheck | undefined {
    const last = testOf(kind);
    if (last && !last.busy) return last.check;
    return isChanged(kind) ? undefined : savedOf(kind).check;
  }
  const testProblem = (kind: RepositoryKind): AdminProblem | undefined => testOf(kind)?.problem;

  function allowHost(kind: RepositoryKind, host: string): Promise<boolean> {
    const now = draft(kind);
    if (!now.fileHosts.includes(host)) edit(kind, { fileHosts: [...now.fileHosts, host] });
    return test(kind);
  }

  // ── saving ─────────────────────────────────────────────────────────────────
  /** Whether all that was typed can be saved; opens the first that cannot. */
  function check(): boolean {
    blocked.value = "";
    for (const kind of changedKinds.value) {
      if (!Object.keys(problemsOf(savedOf(kind), draft(kind))).length) continue;
      mark(told, kind, true);
      toggle(kind, true);
      blocked.value ||= kind;
    }
    return !blocked.value;
  }

  function replace(next: DependencyRepository) {
    if (state.value) state.value = { ...state.value, repositories: repositories.value.map((row) => (row.kind === next.kind ? next : row)) };
  }

  /** Saves what is changed, one repository at a time; one that is refused keeps
   *  its edits and says why. */
  async function save(quiet = false): Promise<void> {
    if (saving.value || !check()) return;
    saving.value = true;
    // A read under way began before the save; what it answers is already old.
    serial++;
    clearTimeout(pollTimer);
    loading.value = false;
    const done: RepositoryKind[] = [];
    const kinds = changedKinds.value;
    try {
      for (const kind of kinds) {
        try {
          const next = await api.save(kind, settingsOf(savedOf(kind), draft(kind)));
          if (disposed) return;
          stopTest(kind);
          put(tests, kind, null);
          put(refusals, kind, null);
          replace(next);
          put(drafts, kind, null);
          mark(told, kind, false);
          done.push(kind);
        } catch (cause) {
          if (disposed) return;
          put(refusals, kind, refusalOf(cause));
          toggle(kind, true);
        }
      }
    } finally {
      if (!disposed) saving.value = false;
    }
    if (done.length === kinds.length && !quiet) toast(gt("webServiceSettings.saved"), { tone: "success" });
    for (const kind of done) void test(kind);
  }

  watch(active, (now) => {
    if (!now) clearTimeout(pollTimer);
    else if (!saving.value) void load();
  }, { immediate: true });
  onScopeDispose(() => {
    disposed = true;
    clearTimeout(pollTimer);
    for (const kind of [...asking.keys()]) stopTest(kind);
  });

  return {
    state, repositories, off, known, loading, loadProblem, readAt, load, refresh,
    hasBase, hasReview, hasLocal, hasSummary, stale, noRepositories, waiting,
    draft, edit, changes, isChanged, changeCount, discard, problems,
    opened, toggle,
    test, isTesting, checkOf, testProblem, allowHost,
    blocked, refusals, check, saving, save,
    api,
  };
}

export type DependenciesStore = ReturnType<typeof useDependencies>;

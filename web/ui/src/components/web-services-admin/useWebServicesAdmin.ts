import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { gt, i18n } from "@/i18n";
import { webServicesAdminApi, type CapabilityView, type PolicyField, type SettingsPreview, type WebServicePolicy, type WebServicesAdminApi, type WebServicesState } from "@/api/webServicesAdmin";
import { toast } from "@/components/base";
import { adminProblem, type AdminProblem } from "./adminProblem";
import { changedFields, choicesFor, choose, draftKey, draftValue, policySheet, rebase, type Choice } from "./policyDraft";
import { impactOf, restartsToShow, underWay } from "./saveImpact";

/** How long a draft rests before the server is asked what saving it would do. */
export const PREVIEW_DELAY_MS = 250;
/** How often the restarts a save set off are looked at again. */
export const RESTART_POLL_MS = 1500;

/** What a preview answered for one draft: what the save would do, or why that
 *  could not be worked out. */
interface PreviewAnswer {
  key: string;
  preview?: SettingsPreview;
  problem?: AdminProblem;
}

/**
 * The state of the Web services settings page: the policy as it is saved, the
 * draft on the page, what saving the draft would do, and the restarts a save
 * has set off.
 *
 * A save never restarts anything the page has not named first. The preview
 * follows every edit on its own; when Save is pressed before it has answered,
 * the save waits for it and, if it has something to say, stops to say it.
 */
export function useWebServicesAdmin({ active, api = webServicesAdminApi }: { active: () => boolean; api?: Pick<WebServicesAdminApi, "settings" | "save" | "preview" | "capabilities"> }) {
  const state = shallowRef<WebServicesState | null>(null);
  const draft = shallowRef<WebServicePolicy | null>(null);
  const saving = ref(false);
  const loadProblem = shallowRef<AdminProblem | null>(null);
  const saveProblem = shallowRef<AdminProblem | null>(null);
  const types = shallowRef<CapabilityView | null>(null);
  const typesLoading = ref(false);
  const typesProblem = shallowRef<AdminProblem | null>(null);
  let disposed = false;

  /** How many fields a save would change. */
  const changeCount = computed(() => (state.value && draft.value ? changedFields(state.value.settings, draft.value).length : 0));
  const key = computed(() => (changeCount.value ? draftKey(state.value!.settings, draft.value!) : ""));

  // ── reading ────────────────────────────────────────────────────────────────
  let loadSerial = 0;
  let pollTimer: ReturnType<typeof setTimeout> | undefined;

  function adopt(next: WebServicesState) {
    const before = state.value?.settings;
    // Edits stay, on top of what somebody else may have saved meanwhile.
    draft.value = before && draft.value ? rebase(draft.value, before, next.settings) : { ...next.settings };
    state.value = next;
    for (const row of next.restarting) if (underWay(row) && row.operation_id) seen.value.add(row.operation_id);
  }

  function poll() {
    clearTimeout(pollTimer);
    if (disposed || saving.value || !active()) return;
    if (state.value?.restarting.some(underWay)) pollTimer = setTimeout(() => void read(), RESTART_POLL_MS);
  }

  async function read() {
    const ticket = ++loadSerial;
    clearTimeout(pollTimer);
    if (!state.value) loadProblem.value = null;
    try {
      const next = (await api.settings()).state;
      if (disposed || ticket !== loadSerial) return;
      adopt(next);
      loadProblem.value = null;
    } catch (cause) {
      if (!disposed && ticket === loadSerial) loadProblem.value = adminProblem(cause);
    } finally {
      if (!disposed && ticket === loadSerial) poll();
    }
  }

  let typesSerial = 0;
  async function readTypes() {
    const ticket = ++typesSerial;
    typesLoading.value = true;
    try {
      const view = await api.capabilities();
      if (disposed || ticket !== typesSerial) return;
      types.value = view;
      typesProblem.value = null;
    } catch (cause) {
      if (!disposed && ticket === typesSerial) typesProblem.value = adminProblem(cause);
    } finally {
      if (!disposed && ticket === typesSerial) typesLoading.value = false;
    }
  }

  async function load() {
    await Promise.all([read(), readTypes()]);
  }

  /** Why there is nothing to show. A page already on screen stays as it is. */
  const loadMessage = computed(() => {
    const problem = state.value ? null : loadProblem.value;
    if (!problem) return "";
    if (problem.status === 403) return gt("webServiceSettings.adminOnly");
    if (problem.code === "FEATURE_DISABLED") return gt("webServiceSettings.notSetUp");
    return problem.message;
  });

  // ── what saving would do ───────────────────────────────────────────────────
  const answer = shallowRef<PreviewAnswer | null>(null);
  /** Save was pressed before this was known, and stopped to say it. */
  const held = ref(false);
  let asking: { key: string; abort: AbortController; done: Promise<void> } | null = null;
  let askTimer: ReturnType<typeof setTimeout> | undefined;

  function stopAsking() {
    clearTimeout(askTimer);
    asking?.abort.abort();
    asking = null;
  }

  /** Asks about the draft as it is now; resolves once it is answered. */
  function ask(): Promise<void> {
    const about = key.value;
    if (!about || answer.value?.key === about) return Promise.resolve();
    if (asking?.key === about) return asking.done;
    stopAsking();
    const abort = new AbortController();
    const settle = (next: PreviewAnswer) => {
      if (!disposed && !abort.signal.aborted && key.value === about) answer.value = next;
    };
    const done = api.preview({ ...draft.value! }, abort.signal)
      .then((preview) => settle({ key: about, preview }), (cause) => settle({ key: about, problem: adminProblem(cause) }))
      .finally(() => { if (asking?.abort === abort) asking = null; });
    asking = { key: about, abort, done };
    return done;
  }

  // Synchronous: Save may be pressed in the same breath as the last edit, and a
  // watcher that ran later would call off what the save is waiting for.
  watch(key, (now) => {
    stopAsking();
    held.value = false;
    saveProblem.value = null;
    // An answer about another draft stays on screen until the next one is in,
    // unless there is nothing left to ask about.
    if (!now) answer.value = null;
    else askTimer = setTimeout(() => void ask(), PREVIEW_DELAY_MS);
  }, { flush: "sync" });

  /** Asks again after a preview that could not be worked out. */
  function askAgain() {
    answer.value = null;
    void ask();
  }

  const impact = computed(() => (answer.value?.preview ? impactOf(answer.value.preview) : null));
  const previewProblem = computed(() => answer.value?.problem ?? null);

  // ── editing ────────────────────────────────────────────────────────────────
  const sheet = computed(() => (state.value && draft.value
    ? policySheet(state.value, draft.value, types.value, answer.value?.key === key.value ? answer.value?.preview?.limits : null)
    : null));

  function valueOf(field: PolicyField): number {
    return sheet.value ? draftValue(sheet.value, field) : 0;
  }
  function choices(field: PolicyField): Choice[] {
    return sheet.value ? choicesFor(sheet.value, field) : [];
  }
  function set(field: PolicyField, value: number) {
    if (sheet.value && !saving.value) draft.value = choose(sheet.value, field, value);
  }
  function discard() {
    if (state.value) draft.value = { ...state.value.settings };
  }

  // ── saving ─────────────────────────────────────────────────────────────────
  /** Operations this page has seen under way, so that it also says how they ended. */
  const seen = ref(new Set<string>());
  const restarts = computed(() => restartsToShow(state.value?.restarting ?? [], seen.value));

  async function save() {
    if (!state.value || !draft.value || !changeCount.value || saving.value) return;
    saveProblem.value = null;
    saving.value = true;
    // A read under way began before the save; what it answers is already old.
    loadSerial++;
    clearTimeout(pollTimer);
    try {
      const about = key.value;
      if (answer.value?.key !== about) {
        await ask();
        if (disposed) return;
        // Answered, and there is nothing to say: go on. Otherwise say it first.
        if (answer.value?.key !== about || impact.value || previewProblem.value) {
          held.value = true;
          return;
        }
      }
      const result = await api.save({ ...draft.value });
      if (disposed) return;
      for (const row of result.restarted) if (row.operation_id) seen.value.add(row.operation_id);
      const rows = new Map([...state.value.restarting, ...result.restarted].map((row) => [row.service_id, row]));
      draft.value = { ...result.settings };
      state.value = { ...state.value, settings: result.settings, restarting: [...rows.values()] };
      const count = result.restarted.filter(underWay).length;
      toast(count ? i18n.global.t("webServiceSettings.savedRestarting", { count }, count) : gt("webServiceSettings.saved"), { tone: "success" });
      await read();
    } catch (cause) {
      if (!disposed) saveProblem.value = adminProblem(cause);
    } finally {
      if (!disposed) {
        saving.value = false;
        poll();
      }
    }
  }

  watch(active, (now) => {
    if (!now) clearTimeout(pollTimer);
    else if (!saving.value) void load();
  }, { immediate: true });
  onScopeDispose(() => {
    disposed = true;
    stopAsking();
    clearTimeout(pollTimer);
  });

  return {
    state, loadMessage, load,
    types, typesLoading, typesProblem, readTypes,
    changeCount, valueOf, choices, set, discard,
    impact, previewProblem, held, askAgain,
    saving, saveProblem, save, restarts,
  };
}

export type WebServicesAdminStore = ReturnType<typeof useWebServicesAdmin>;

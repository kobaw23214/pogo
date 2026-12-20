import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { webUnitsApi, buildOver, type BuildRun, type WorkspaceCopy, type WorkspaceVersionRequest, type WorkspaceVersionResult } from "@/api/webUnits";
import { failureCode, failureDetails, failureText, serviceReason } from "@/api/webServiceErrors";
import { observeActivityNudges } from "@/agent/activityNudges";
import { randomUUID } from "@/utils/uuid";
import { versionName } from "./versionLabel";

export interface WorkspaceCopyContext { sid: string; path: string; active: boolean; revision: number; unsaved: boolean; insideOpenedCopy?: boolean }
type Words = (key: string, values?: Record<string, unknown>) => string;

export function useWorkspaceCopy(props: WorkspaceCopyContext, say: Words, saved: () => void, sourceChanged: () => void) {
  const copy = shallowRef<WorkspaceCopy | null>(null);
  const latestOpen = ref(false), unresolved = ref<string[]>([]);
  const stale = computed(() => !!copy.value && copy.value.based_on < copy.value.latest_version);
  const run = shallowRef<BuildRun | null>(null), output = ref(false);
  const busy = ref(""), problem = ref(""), notice = ref(""), activating = ref(0);
  const confirmation = shallowRef<{ request: WorkspaceVersionRequest; result: WorkspaceVersionResult } | null>(null);
  let lastService = "", epoch = 0, ticket = 0, abort: AbortController | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const keyOf = (c: WorkspaceCopy) => [props.sid, c.service_id, c.project_root].join("\n");
  function reset() {
    epoch++; activating.value = 0; busy.value = ""; problem.value = ""; notice.value = ""; confirmation.value = null;
    run.value = null; output.value = false; latestOpen.value = false; unresolved.value = []; retryAction.value = null;
  }
  const retryAction = shallowRef<(() => void) | null>(null);
  function vanished() { copy.value = null; lastService = ""; reset(); }
  function denied(error: unknown) { return [401, 403, 404].includes(Number((error as { status?: number })?.status)); }
  function showVersion(result: WorkspaceVersionResult) {
    // What the versions are called (versionLabel.ts): the answer says, a server from before labels does not.
    const n = versionName(result.version_label, result.version), current = versionName(result.current_version_label, result.current_version);
    const currentLabel = result.current_version > 0 ? say("versionCurrent", { n: current }) : say("state.neverStarted");
    if (result.already_current) {
      notice.value = say("workspace.alreadyCurrent", { n });
    } else if (result.activation_state === "failed") {
      notice.value = currentLabel;
      problem.value = say("workspace.activateFailed", { n, reason: serviceReason(result.activation_error) });
    } else if (result.activation_state === "superseded") {
      notice.value = result.current_version > 0 ? say("workspace.superseded", { n, current }) : [say("workspace.saved", { n }), currentLabel].join(" · ");
    } else {
      const key = result.activation_state === "active" ? "active" : result.activation_state === "starting" ? "activating" : "saved";
      notice.value = say("workspace." + key, { n });
    }
  }
  async function checkActivation(id: string, signal: AbortSignal) {
    const target = activating.value;
    if (!target) return;
    const result = await webUnitsApi.versions(id, signal);
    if (signal.aborted || target !== activating.value) return;
    const candidate = result.versions.find(item => item.number === target);
    const status = candidate?.outcome?.state;
    const failed = status === "rolled-back" || status === "failed";
    if (!failed && result.current_version !== target && candidate && status !== "ready") return;
    activating.value = 0;
    problem.value = "";
    showVersion({ version: target, current_version: result.current_version, activation_error: candidate?.outcome?.error,
      version_label: candidate?.label, current_version_label: result.current_version_label ?? result.versions.find(item => item.number === result.current_version)?.label,
      activation_state: failed ? "failed" : result.current_version === target ? "active" : "superseded" });
    saved();
  }
  async function refresh() {
    clearTimeout(timer); abort?.abort();
    const my = ++ticket;
    if (!props.active || !props.sid || (typeof document !== "undefined" && document.visibilityState === "hidden")) return;
    const ctl = new AbortController(); abort = ctl;
    try {
      const item = await webUnitsApi.workspaceCopy(props.sid, props.path, ctl.signal);
      if (my !== ticket || ctl.signal.aborted) return;
      if (!item.found) { const wasOpen = !!copy.value; vanished(); if (wasOpen) sourceChanged(); return; }
      const key = keyOf(item);
      if (key !== lastService) { reset(); lastService = key; }
      const changed = copy.value?.source_digest && item.source_digest && copy.value.source_digest !== item.source_digest;
      copy.value = item;
      if (changed) sourceChanged();
      await checkActivation(item.service_id, ctl.signal);
      if (my !== ticket || ctl.signal.aborted) return;
      const previous = run.value;
      if (previous && !buildOver(previous)) {
        try {
          const updated = await webUnitsApi.build(item.service_id, previous.build_id, ctl.signal);
          if (my === ticket && !ctl.signal.aborted && run.value?.build_id === updated.build_id) run.value = updated;
        } catch (cause) {
          if (my !== ticket || ctl.signal.aborted) return;
          if (Number((cause as { status?: number })?.status) === 404) run.value = null;
          else throw cause;
        }
      }
    } catch (cause) {
      if (my !== ticket || ctl.signal.aborted) return;
      if (denied(cause)) vanished();
      else if (copy.value || props.insideOpenedCopy) problem.value = failureText(cause);
    } finally {
      if (my === ticket && props.active && copy.value) timer = setTimeout(refresh, activating.value || run.value && !buildOver(run.value) ? 1500 : 12000);
    }
  }
  watch(() => [props.active, props.sid, props.path] as const, (scope, previous) => {
    if (previous && scope[1] !== previous[1]) vanished();
    problem.value = "";
    copy.value = null;
    void refresh();
  }, { immediate: true });
  function refreshSoon() {
    if (!props.active) return;
    clearTimeout(timer);
    timer = setTimeout(refresh, 150);
  }
  watch(() => props.revision, refreshSoon);
  const stopNudges = observeActivityNudges(nudge => {
    if (copy.value && (nudge.kind === "web_unit" || nudge.kind === "session" && nudge.session_id !== props.sid)) refreshSoon();
  });
  if (typeof document !== "undefined") document.addEventListener("visibilitychange", refreshSoon);
  onScopeDispose(() => {
    if (typeof document !== "undefined") document.removeEventListener("visibilitychange", refreshSoon);
    stopNudges(); ticket++; epoch++; abort?.abort(); clearTimeout(timer);
  });

  const disabled = computed(() => !!busy.value || props.unsaved || !!confirmation.value || !!retryAction.value);
  function failure(cause: unknown, retry: () => void) {
    if (denied(cause)) { vanished(); return; }
    problem.value = failureText(cause);
    const status = Number((cause as { status?: number })?.status);
    retryAction.value = !status || status >= 500 ? () => { retryAction.value = null; retry(); } : null;
  }
  async function build(purpose: "build" | "test", op = randomUUID()) {
    const c = copy.value;
    if (!c || disabled.value) return;
    const mine = epoch;
    activating.value = 0; busy.value = purpose; problem.value = ""; notice.value = ""; retryAction.value = null;
    try {
      const receipt = await webUnitsApi.workspaceBuild(c.service_id, props.sid, c.project_root, op, purpose);
      if (mine !== epoch) return;
      run.value = receipt.build; output.value = false;
    } catch (cause) {
      if (mine === epoch) failure(cause, () => void build(purpose, op));
    } finally { if (mine === epoch) { busy.value = ""; void refresh(); } }
  }
  /**
   * Stores the copy as its next version, with what the person wrote of it (ui-details 57: the dialog
   * asks, and for a copy that fell behind, that its newer version was merged in). It is put into use
   * only where that was chosen, by its owner, and never from a copy that fell behind.
   */
  /** `label`: what the version is called (versionLabel.ts); left out, the next one of the day. */
  async function save(activate: boolean, resolve = false, note = "", label = "") {
    const c = copy.value;
    if (!c || disabled.value || activate && (!c.can_activate || resolve) || stale.value !== resolve) return;
    await store({ session_id: props.sid, project_root: c.project_root, based_on: c.based_on,
      note: note.trim() || say("workspace.saveNote"), operation_id: randomUUID(), activate, ...(resolve ? { resolved_against: c.latest_version } : {}), ...(label ? { label } : {}) });
  }
  async function store(request: WorkspaceVersionRequest) {
    const c = copy.value;
    if (!c || busy.value || request.session_id !== props.sid || request.project_root !== c.project_root || request.activate && !c.can_activate) return;
    const mine = epoch;
    activating.value = 0; busy.value = "version"; problem.value = ""; unresolved.value = []; notice.value = ""; retryAction.value = null;
    try {
      const result = await webUnitsApi.workspaceVersion(c.service_id, request);
      if (mine !== epoch) return;
      confirmation.value = result.activation_state === "needs_confirmation" ? { request, result } : null;
      if (result.activation_state === "starting") activating.value = result.version;
      showVersion(result);
      saved();
    } catch (cause) {
      if (mine === epoch) {
        failure(cause, () => void store(request));
        const paths = failureDetails(cause).conflicts;
        if (failureCode(cause) === "VERSION_STALE" && Array.isArray(paths)) unresolved.value = paths.filter((p): p is string => typeof p === "string");
      }
    } finally { if (mine === epoch) { busy.value = ""; void refresh(); } }
  }
  function confirmActivation() {
    if (confirmation.value) void store({ ...confirmation.value.request, confirm_failed: true });
  }
  /** Stops the build of the copy that is under way. */
  async function cancelBuild() {
    const c = copy.value, r = run.value;
    if (!c || !r || buildOver(r) || busy.value) return;
    const mine = epoch;
    busy.value = "cancel"; problem.value = "";
    try {
      const updated = await webUnitsApi.cancelBuild(c.service_id, r.build_id);
      if (mine === epoch && run.value?.build_id === updated.build_id) run.value = updated;
    } catch (cause) {
      if (mine === epoch) problem.value = failureText(cause);
    } finally { if (mine === epoch) { busy.value = ""; void refresh(); } }
  }
  return { copy, run, output, latestOpen, stale, unresolved, confirmation, busy, notice, problem, disabled, retryAction, refresh, build, save, confirmActivation, cancelBuild };
}

import { computed, onScopeDispose, ref, shallowRef, watch, type Ref, type ShallowRef } from "vue";
import { webUnitsApi, type WorkspacePreview } from "@/api/webUnits";
import { failureText } from "@/api/webServiceErrors";
import { randomUUID } from "@/utils/uuid";

/**
 * The private preview of a working copy (ui-details 57), as everything on the page that shows it reads
 * it: the last row of the service bar, its tab in the right column, a card in the conversation. One
 * poll per preview however many show it: every second while it builds, every five while it runs,
 * every fifteen while it does not, and none while the page is hidden.
 */
export interface PreviewKey { sid: string; serviceId: string; root: string }
export const previewKeyOf = (key: PreviewKey) => [key.sid, key.serviceId, key.root].join("\n");

interface Entry {
  key: PreviewKey;
  users: number;
  preview: ShallowRef<WorkspacePreview | undefined>;
  problem: Ref<string>;
  busy: Ref<boolean>;
  /** The copy is not there for this account any more: 401, 403 or 404. */
  gone: Ref<boolean>;
  /** When a newer start of the page became ready, as Date.now() said it. */
  updated: Ref<number>;
  /** When it last began to build, as Date.now() said it. */
  since: Ref<number>;
  timer?: ReturnType<typeof setTimeout>;
  ctl?: AbortController;
  pending?: { start: boolean; id: string };
}

const entries = new Map<string, Entry>();
const hidden = () => typeof document !== "undefined" && document.hidden;
const started = (p: WorkspacePreview | undefined) => !!p && p.state !== "inactive";

function take(e: Entry, next: WorkspacePreview) {
  const before = e.preview.value;
  if (next.state === "queued" || next.state === "building") {
    if (!before || (before.state !== "queued" && before.state !== "building")) e.since.value = Date.now();
  }
  if (before?.ready && next.ready && (next.generation ?? 0) > (before.generation ?? 0)) e.updated.value = Date.now();
  e.preview.value = next;
}

function schedule(e: Entry) {
  clearTimeout(e.timer);
  if (!e.users || hidden() || e.gone.value) return;
  const state = e.preview.value?.state;
  e.timer = setTimeout(() => void load(e), state === "queued" || state === "building" ? 1000 : started(e.preview.value) ? 5000 : 15000);
}

function failed(e: Entry, error: unknown) {
  const status = Number((error as { status?: number })?.status);
  if ([401, 403, 404].includes(status)) { e.preview.value = undefined; e.pending = undefined; e.gone.value = true; }
  e.problem.value = failureText(error);
}

async function load(e: Entry) {
  clearTimeout(e.timer); e.ctl?.abort();
  if (e.busy.value || hidden() || !e.users) return;
  const ctl = new AbortController(); e.ctl = ctl;
  try {
    const result = await webUnitsApi.workspacePreview(e.key.serviceId, e.key.sid, e.key.root, ctl.signal);
    if (ctl.signal.aborted) return;
    take(e, result); e.gone.value = false;
    if (!e.pending) e.problem.value = "";
  } catch (error) {
    if (!ctl.signal.aborted) failed(e, error);
  } finally { if (!ctl.signal.aborted) schedule(e); }
}

async function change(e: Entry, start: boolean) {
  if (e.busy.value) return;
  const op = e.pending?.start === start ? e.pending : { start, id: randomUUID() };
  e.pending = op;
  clearTimeout(e.timer); e.ctl?.abort(); e.busy.value = true; e.problem.value = "";
  try {
    const fn = start ? webUnitsApi.startWorkspacePreview : webUnitsApi.stopWorkspacePreview;
    const result = await fn(e.key.serviceId, e.key.sid, e.key.root, op.id);
    e.pending = undefined; take(e, result); e.gone.value = false;
  } catch (error) {
    const status = Number((error as { status?: number })?.status);
    if (status > 0 && status < 500) e.pending = undefined;
    failed(e, error);
    throw error;
  } finally { e.busy.value = false; schedule(e); }
}

function acquire(key: PreviewKey): Entry {
  const id = previewKeyOf(key);
  let e = entries.get(id);
  if (!e) {
    e = { key, users: 0, preview: shallowRef(), problem: ref(""), busy: ref(false), gone: ref(false), updated: ref(0), since: ref(0) };
    entries.set(id, e);
  }
  if (e.users++ === 0) void load(e);
  return e;
}

function release(e: Entry) {
  if (--e.users > 0) return;
  clearTimeout(e.timer); e.ctl?.abort();
  // A change under way finishes; what it said is not kept for a later look.
  if (!e.busy.value) entries.delete(previewKeyOf(e.key));
}

if (typeof document !== "undefined") {
  document.addEventListener("visibilitychange", () => {
    for (const e of entries.values()) {
      if (hidden()) { clearTimeout(e.timer); e.ctl?.abort(); } else if (e.users) void load(e);
    }
  });
}

/** The preview of the copy `key` names, while the caller is around; nothing for no key. */
export function useWorkspacePreview(key: () => PreviewKey | null) {
  const entry = shallowRef<Entry | null>(null);
  watch(() => { const k = key(); return k && k.sid && k.serviceId && k.root ? previewKeyOf(k) : ""; }, (id) => {
    const before = entry.value;
    entry.value = id ? acquire(key()!) : null;
    if (before) release(before);
  }, { immediate: true });
  onScopeDispose(() => { if (entry.value) release(entry.value); entry.value = null; });
  const preview = computed(() => entry.value?.preview.value);
  return {
    preview,
    problem: computed(() => entry.value?.problem.value ?? ""),
    busy: computed(() => entry.value?.busy.value ?? false),
    gone: computed(() => entry.value?.gone.value ?? false),
    updated: computed(() => entry.value?.updated.value ?? 0),
    since: computed(() => entry.value?.since.value ?? 0),
    started: computed(() => started(preview.value)),
    /** Starts it, or has a look at it again where it runs; rejects with what the server said. */
    start: () => entry.value ? (started(entry.value.preview.value) && !entry.value.pending ? load(entry.value) : change(entry.value, true)) : Promise.resolve(),
    stop: () => entry.value ? change(entry.value, false) : Promise.resolve(),
    refresh: () => { if (entry.value) void load(entry.value); },
  };
}

/** For tests: forget every preview. */
export function forgetWorkspacePreviews() {
  for (const e of entries.values()) { clearTimeout(e.timer); e.ctl?.abort(); }
  entries.clear();
}

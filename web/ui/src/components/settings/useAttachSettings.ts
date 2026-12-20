import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { AttachmentPolicy } from "@/api/types";
import { toast } from "@/components/base";

// ── 附件 / Attachments ───────────────────────────────────────────────────────
// The upload allowlist, as group toggles over the one list the server
// enforces. The composer's door check and the picker's accept attribute both
// re-fetch what this saves, so a change here is a change everywhere without
// a reload.
export function useAttachSettings() {
  const { t } = useI18n();

  const attachPolicy = ref<AttachmentPolicy | null>(null);
  const attachError = ref("");
  const attachLoading = ref(false);
  const attachSaving = ref(false);
  // A local copy while editing; saved as a whole, like every other section.
  const attachPick = ref(new Set<string>());

  // The two heavy groups start collapsed: text holds 60+ extensions, and the
  // binary sample group is a sandbox-facing set most deployments never touch.
  // A non-empty query overrides collapse — every group with a match opens.
  const attachQuery = ref("");
  const attachCollapsed = ref(new Set<string>(["text", "binary"]));

  // The sample/archive group is risky anywhere but a sandbox, so it gets the
  // warning treatment: a hint line, and danger-colored chips when picked.
  const DANGER_GROUPS = new Set(["binary"]);

  function attachNorm(s: string): string {
    return s.trim().toLowerCase().replace(/^\.+/, "");
  }

  // Groups visible under the current query, with `shown` narrowed to matching
  // extensions. Counts and the tri-state still read the full group, so a
  // filter never looks like it dropped a selection.
  const attachFiltered = computed(() => {
    const p = attachPolicy.value;
    if (!p) return [];
    const q = attachNorm(attachQuery.value);
    return p.groups
      .map((g) => ({ ...g, shown: q ? g.exts.filter((e) => e.slice(1).includes(q)) : g.exts }))
      .filter((g) => g.shown.length > 0);
  });

  function attachGroupCollapsed(id: string): boolean {
    if (attachNorm(attachQuery.value)) return false;
    return attachCollapsed.value.has(id);
  }

  function toggleAttachCollapsed(id: string) {
    const next = new Set(attachCollapsed.value);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    attachCollapsed.value = next;
  }

  // The cap slider snaps to these stops — a raw 10–1024 drag is too fine at
  // the low end (where every MB matters to a document) and too twitchy at the
  // top. These are the sizes a deployment actually picks between.
  const CAP_STOPS = [10, 16, 25, 50, 100, 200, 512, 1024];
  const capIdx = ref(0);

  function capLabel(mb: number): string {
    return mb >= 1024 ? "1 GB" : `${mb} MB`;
  }

  // snapCapIdx maps an effective cap onto the nearest stop, so a server-side
  // clamp (a hand-edited prefs outlier lands on 10 or 1024) still has a home.
  function snapCapIdx(mb: number): number {
    let best = 0;
    for (let i = 1; i < CAP_STOPS.length; i++) {
      if (Math.abs(CAP_STOPS[i] - mb) < Math.abs(CAP_STOPS[best] - mb)) best = i;
    }
    return best;
  }

  async function loadAttach() {
    attachLoading.value = true;
    attachError.value = "";
    try {
      const p = await api.getAttachmentPolicy();
      attachPolicy.value = p;
      attachPick.value = new Set(p.allowed_exts);
      capIdx.value = snapCapIdx(p.max_mb);
    } catch (err) {
      attachError.value = err instanceof Error ? err.message : String(err);
    } finally {
      attachLoading.value = false;
    }
  }

  function groupOn(id: string): boolean {
    const g = attachPolicy.value?.groups.find((x) => x.id === id);
    return !!g && g.exts.every((e) => attachPick.value.has(e));
  }

  function groupPart(id: string): boolean {
    const g = attachPolicy.value?.groups.find((x) => x.id === id);
    if (!g) return false;
    const n = g.exts.filter((e) => attachPick.value.has(e)).length;
    return n > 0 && n < g.exts.length;
  }

  function groupCount(id: string): number {
    const g = attachPolicy.value?.groups.find((x) => x.id === id);
    return g ? g.exts.filter((e) => attachPick.value.has(e)).length : 0;
  }

  function toggleExt(ext: string, on: boolean) {
    const next = new Set(attachPick.value);
    if (on) next.add(ext);
    else next.delete(ext);
    attachPick.value = next;
  }

  function toggleGroup(id: string, on: boolean) {
    const g = attachPolicy.value?.groups.find((x) => x.id === id);
    if (!g) return;
    const next = new Set(attachPick.value);
    for (const e of g.exts) {
      if (on) next.add(e);
      else next.delete(e);
    }
    attachPick.value = next;
  }

  /** How many things a save would change: each extension switched on or off,
   *  and the cap. The cap is compared by its stop on the slider: a saved value
   *  that sits between two stops is not an edit nobody made. */
  const attachChangeCount = computed(() => {
    const p = attachPolicy.value;
    if (!p) return 0;
    const saved = new Set(p.allowed_exts);
    let n = capIdx.value !== snapCapIdx(p.max_mb) ? 1 : 0;
    for (const e of attachPick.value) if (!saved.has(e)) n += 1;
    for (const e of saved) if (!attachPick.value.has(e)) n += 1;
    return n;
  });
  const attachDirty = computed(() => attachChangeCount.value > 0);

  /** Back to the saved policy. */
  function discardAttach() {
    const p = attachPolicy.value;
    if (!p) return;
    attachPick.value = new Set(p.allowed_exts);
    capIdx.value = snapCapIdx(p.max_mb);
  }

  async function saveAttach() {
    attachSaving.value = true;
    attachError.value = "";
    try {
      const p = await api.saveAttachmentPolicy([...attachPick.value], CAP_STOPS[capIdx.value]);
      attachPolicy.value = p;
      attachPick.value = new Set(p.allowed_exts);
      capIdx.value = snapCapIdx(p.max_mb);
      toast(t("settingsDialog.attachSaved"), { tone: "success" });
    } catch (err) {
      attachError.value = err instanceof Error ? err.message : String(err);
    } finally {
      attachSaving.value = false;
    }
  }

  return {
    attachPolicy, attachError, attachLoading, attachSaving, attachPick,
    attachQuery, DANGER_GROUPS, attachFiltered, attachGroupCollapsed, toggleAttachCollapsed,
    CAP_STOPS, capIdx, capLabel, loadAttach,
    groupOn, groupPart, groupCount, toggleExt, toggleGroup, attachDirty, attachChangeCount, discardAttach, saveAttach,
  };
}

export type AttachSettingsStore = ReturnType<typeof useAttachSettings>;

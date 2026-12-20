import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import { executionDetailMode, setExecutionDetailMode, type ExecutionDetailMode } from "@/agent/worklogPrefs";
import type { Prefs, SweepInfo } from "@/api/types";
import { toast } from "@/components/base";

// ── 存储 / Storage ───────────────────────────────────────────────────────────
// The storage section (spill retention, current usage, prune-now) is its own
// world: separate API from the providers editor above, separate save button,
// and a load failure here must never block editing providers.json — so it
// keeps its own state and degrades to an inline note instead of loadError.
export function useStorageSettings() {
  const { t, locale } = useI18n();
  const executionDetail = computed({
    get: () => executionDetailMode.value,
    set: (value: ExecutionDetailMode) => setExecutionDetailMode(value),
  });

  const storage = ref<{
    days: number;
    files: number;
    bytes: number;
    dir: string;
    lastSweep: SweepInfo | null;
    turns: number;
    turnsFlag: number;
    turnsEffective: number;
    turnsLimited: boolean;
  } | null>(null);
  // The full prefs object as loaded, so the storage sheet's wholesale
  // PUT /api/prefs carries the fields other sheets own instead of zeroing them.
  const prefsLoaded = ref<Prefs | null>(null);
  const snapshotTurns = ref(0);
  const snapshotTurnsLimited = ref(false);
  const snapshotDays = ref(0);
  const turnsEffectiveText = computed(() => storage.value?.turnsLimited ? t("settingsDialog.turnsEffective", { n: storage.value.turnsEffective }) : t("settingsDialog.turnsUnlimited"));
  const storageError = ref("");
  const storageLoading = ref(false);
  const storageSaving = ref(false);
  const pruning = ref(false);
  const spillBrowserVisible = ref(false);
  const storageDirty = computed(
    () => !!storage.value && (storage.value.days !== snapshotDays.value || storage.value.turns !== snapshotTurns.value || storage.value.turnsLimited !== snapshotTurnsLimited.value),
  );
  /** How many things a save would change: the retention, and the turn cap. */
  const storageChangeCount = computed(() => {
    const now = storage.value;
    if (!now) return 0;
    const turns = now.turnsLimited !== snapshotTurnsLimited.value || now.turns !== snapshotTurns.value;
    return (now.days !== snapshotDays.value ? 1 : 0) + (turns ? 1 : 0);
  });
  /** Back to what was last loaded or saved. */
  function discardStorage() {
    if (!storage.value) return;
    storage.value.days = snapshotDays.value;
    storage.value.turns = snapshotTurns.value;
    storage.value.turnsLimited = snapshotTurnsLimited.value;
  }
  async function loadStorage() {
    storageLoading.value = true;
    storageError.value = "";
    try {
      const info = await api.getPrefs();
      prefsLoaded.value = info.prefs;
      const turnOverride = info.turns?.max_turns ?? 0;
      storage.value = {
        days: info.prefs.spill_retention_days,
        files: info.spill.files,
        bytes: info.spill.bytes,
        dir: info.spill.dir,
        lastSweep: info.last_sweep ?? null,
        turns: turnOverride > 0 ? info.turns?.effective ?? turnOverride : 300,
        turnsFlag: info.turns?.flag ?? 300,
        turnsEffective: info.turns?.effective ?? 0,
        turnsLimited: turnOverride > 0,
      };
      snapshotDays.value = storage.value.days;
      snapshotTurns.value = storage.value.turns;
      snapshotTurnsLimited.value = storage.value.turnsLimited;
      // A prefs file the server cannot read pauses the automatic sweep; the
      // section still renders (with the defaults) so the file can be fixed by
      // saving from here.
      if (info.load_error) storageError.value = info.load_error;
    } catch (err) {
      storageError.value = err instanceof Error ? err.message : String(err);
    } finally {
      storageLoading.value = false;
    }
  }

  function formatMB(bytes: number): string {
    return (bytes / 1048576).toLocaleString(locale.value, { minimumFractionDigits: 1, maximumFractionDigits: 1 }) + " MB";
  }

  const lastSweepText = computed(() => {
    const sw = storage.value?.lastSweep;
    if (!sw) return t("settingsDialog.storageNoSweep");
    return t(
      "settingsDialog.storageLastSweep",
      { time: new Date(sw.time).toLocaleString(locale.value), n: sw.removed, size: formatMB(sw.bytes) },
      sw.removed,
    );
  });

  async function saveStorage() {
    if (!storage.value) return;
    const days = Math.trunc(storage.value.days);
    if (Number.isNaN(days) || days < 0 || days > 3650) {
      toast(t("settingsDialog.storageBadDays"), { tone: "error" });
      return;
    }
    const turns = storage.value.turnsLimited ? storage.value.turns : 0;
    if (storage.value.turnsLimited && (!Number.isInteger(turns) || turns < 1 || turns > 1000)) {
      toast(t("settingsDialog.turnsBad"), { tone: "error" });
      return;
    }
    storageSaving.value = true;
    try {
      // Refresh preferences before changing this sheet's days field: the memory
      // manager (including another tab) may have changed them since page load.
      // The turn cap then
      // goes through its dedicated endpoint, which persists it server-side and
      // pushes it into already-open conversations.
      const info = await api.saveSpillRetentionDays(days);
      storage.value.days = info.prefs.spill_retention_days;
      snapshotDays.value = storage.value.days;
      prefsLoaded.value = info.prefs;
      if (turns !== snapshotTurns.value || storage.value.turnsLimited !== snapshotTurnsLimited.value) {
        const tv = await api.setMaxTurns(turns);
        storage.value.turnsFlag = tv.flag;
        storage.value.turnsEffective = tv.effective;
        prefsLoaded.value.max_turns = tv.max_turns;
      }
      snapshotTurns.value = storage.value.turns;
      snapshotTurnsLimited.value = storage.value.turnsLimited;
      storageError.value = info.load_error ?? "";
      toast(t("settingsDialog.storageSaved"), { tone: "success" });
    } catch (err) {
      toast(t("settingsDialog.saveFailed", { msg: err instanceof Error ? err.message : String(err) }), { tone: "error" });
      const fresh = await api.getPrefs().catch(() => null);
      if (fresh) {
        prefsLoaded.value = fresh.prefs;
        if (storage.value) {
          const override = fresh.turns?.max_turns ?? 0;
          storage.value.turns = override > 0 ? fresh.turns?.effective ?? override : 300;
          storage.value.turnsFlag = fresh.turns?.flag ?? storage.value.turnsFlag;
          storage.value.turnsEffective = fresh.turns?.effective ?? storage.value.turnsEffective;
          storage.value.turnsLimited = override > 0;
          snapshotTurns.value = storage.value.turns;
          snapshotTurnsLimited.value = storage.value.turnsLimited;
        }
      }
    } finally {
      storageSaving.value = false;
    }
  }

  async function pruneSpillNow() {
    pruning.value = true;
    try {
      const res = await api.pruneSpill();
      toast(t("settingsDialog.pruneDone", { n: res.removed, size: formatMB(res.bytes) }, res.removed), { tone: "success" });
      await loadStorage(); // refresh usage + last-sweep after the pass
    } catch (err) {
      toast(err instanceof Error ? err.message : String(err), { tone: "error" });
    } finally {
      pruning.value = false;
    }
  }

  return {
    executionDetail, storage, prefsLoaded, turnsEffectiveText, storageError, storageLoading, storageSaving,
    pruning, spillBrowserVisible, storageDirty, storageChangeCount, discardStorage, loadStorage, formatMB, lastSweepText, saveStorage, pruneSpillNow,
  };
}

export type StorageSettingsStore = ReturnType<typeof useStorageSettings>;

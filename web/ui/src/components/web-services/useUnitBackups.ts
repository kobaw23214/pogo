import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { failureText, serviceReason } from "@/api/webServiceErrors";
import { downloadBackup, uploadBackup, webUnitsApi, type BackupList, type UnitBackup } from "@/api/webUnits";
import { confirmAction, toast } from "@/components/base";
import { serviceEnded, type ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/** How long a finished restore is still said on the overview. */
const RESTORE_TOLD_FOR = 24 * 3600_000;

const operation = (what: string) => `${what}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;

/**
 * A standing service's data apart from its versions (the unit line's 2.2):
 * its backups, newest first, backing up now, a tar brought in, one taken
 * out, put back or deleted, and how the last restore went. Read while
 * `active`; while a restore is under way, read again every few seconds.
 */
export function useUnitBackups(item: () => ServiceItem, active: () => boolean) {
  const panel = useWebServicesPanelState();
  const { say, when } = useServiceWords();
  const list = shallowRef<BackupList | null>(null), failure = ref(""), unsupported = ref(false);
  const making = ref(false), uploading = ref<number | null>(null), deleting = ref(""), restoring = ref("");
  let ticket = 0, controller: AbortController | undefined, timer: ReturnType<typeof setTimeout> | undefined, gone = false;
  const id = () => item().id;
  const stop = () => { ticket++; controller?.abort(); clearTimeout(timer); };

  async function load() {
    const mine = ++ticket, abort = new AbortController();
    controller?.abort(); controller = abort; clearTimeout(timer);
    try {
      const answer = await webUnitsApi.backups(id(), abort.signal);
      if (mine !== ticket) return;
      // A restore that has just ended: the service's own record changed with it.
      if (list.value?.restore?.state === "restoring" && answer.restore?.state !== "restoring") panel.loadSoon();
      list.value = { ...answer, backups: answer.backups ?? [] }; failure.value = ""; unsupported.value = false;
    } catch (cause) {
      if (mine !== ticket || abort.signal.aborted) return;
      const { code = "", status = 0 } = cause as { code?: string; status?: number };
      // A platform whose runner cannot, or a server from before there were backups.
      if (code === "FEATURE_UNAVAILABLE" || !code && (status === 404 || status === 405)) unsupported.value = true;
      else failure.value = failureText(cause);
    }
    if (mine === ticket && list.value?.restore?.state === "restoring" && active()) timer = setTimeout(() => void load(), 2000);
  }
  watch([() => item().id, active], ([, on]) => { if (on) void load(); else stop(); }, { immediate: true });
  // A restore that ends, a start after it: the unit's record says so first.
  watch(() => `${item().phase ?? ""} ${item().generation}`, () => { if (active()) void load(); });
  onScopeDispose(() => { gone = true; stop(); });

  const backups = computed(() => list.value?.backups ?? []);
  const limit = computed(() => list.value?.limit ?? 0);
  const full = computed(() => limit.value > 0 && backups.value.length >= limit.value);
  /** It never ran, so it has no data to back up (a tar can still be brought in). */
  const empty = computed(() => item().generation === 0);
  /** Something is done to it that a backup or a restore would be refused for. */
  const held = computed(() => !!item().activation || item().phase === "restoring" || item().phase === "deleting" || item().state === "deleting" || !!panel.unitBusy.value[id()] || !!restoring.value || list.value?.restore?.state === "restoring");

  /** Why something was refused, in the words of a service's data. */
  function problem(cause: unknown): string {
    const { code = "" } = cause as { code?: string };
    if (code === "RUNNER_CAPACITY") return say("backups.places");
    return failureText(cause);
  }

  async function backUp(): Promise<boolean> {
    if (making.value || held.value) return false;
    making.value = true;
    const asked = operation("backup");
    try {
      // The server answers within half a minute; one that takes longer is waited on by asking again.
      for (;;) {
        const answer = await webUnitsApi.backUp(id(), asked);
        if (answer.state !== "running" || gone) break;
      }
      if (!gone) toast(say("backups.made"));
      return true;
    } catch (cause) { toast(problem(cause), { tone: "error" }); return false; }
    finally { making.value = false; if (!gone) void load(); }
  }

  let sending: AbortController | undefined;
  async function upload(file: File): Promise<boolean> {
    if (uploading.value !== null || held.value) return false;
    if (!/\.tar$/i.test(file.name)) { toast(say("backups.tarOnly"), { tone: "error" }); return false; }
    uploading.value = 0;
    const abort = new AbortController(); sending = abort;
    try {
      await uploadBackup(id(), file, { operationId: operation("upload"), signal: abort.signal, onProgress: (loaded, total) => { uploading.value = total ? Math.min(99, Math.floor(loaded / total * 100)) : 0; } });
      toast(say("backups.uploaded"));
      return true;
    } catch (cause) { if (!abort.signal.aborted) toast(problem(cause), { tone: "error" }); return false; }
    finally { uploading.value = null; if (!gone) void load(); }
  }
  onScopeDispose(() => sending?.abort());

  async function save(backup: UnitBackup): Promise<boolean> {
    try { toast(say("backups.downloaded", { name: await downloadBackup(id(), backup.id) })); return true; }
    catch (cause) { toast(problem(cause), { tone: "error" }); if ((cause as { code?: string }).code === "BACKUP_NOT_FOUND") void load(); return false; }
  }

  async function remove(backup: UnitBackup): Promise<boolean> {
    if (deleting.value) return false;
    if (!await confirmAction({ title: say("backups.deleteQuestion"), body: say("backups.deleteBody", { when: when(backup.created_at) }), confirm: say("backups.deleteYes"), cancel: say("cancel"), danger: true, sheet: true })) return false;
    deleting.value = backup.id;
    try { await webUnitsApi.deleteBackup(id(), backup.id); toast(say("backups.deleted")); return true; }
    catch (cause) { toast(problem(cause), { tone: "error" }); return false; }
    finally { deleting.value = ""; if (!gone) void load(); }
  }

  /** What putting it back does, in the words that are true of this service now: one that runs is stopped for it and started again on the version it ran. */
  function consequence(backup: UnitBackup): string {
    const { version, versionLabel, state } = item();
    return say(version > 0 && !serviceEnded(state) ? "backups.restoreBody" : "backups.restoreBodyIdle", { n: versionLabel, when: when(backup.created_at) });
  }
  async function restore(backup: UnitBackup): Promise<boolean> {
    if (held.value) return false;
    if (!await confirmAction({ title: say("backups.restoreQuestion"), body: consequence(backup), confirm: say("backups.restoreYes"), cancel: say("cancel"), sheet: true })) return false;
    restoring.value = backup.id;
    try {
      const unit = await webUnitsApi.restoreData(id(), backup.id, operation("restore"));
      if (unit && typeof unit.id === "string") panel.adopt(unit);
      return true;
    } catch (cause) { toast(problem(cause), { tone: "error" }); return false; }
    finally { restoring.value = ""; if (!gone) void load(); }
  }

  /** The last restore, while it runs and for a day after. */
  const restoreLine = computed<{ text: string; tone: "busy" | "good" | "bad" } | null>(() => {
    const last = list.value?.restore;
    if (!last) return null;
    const from = backups.value.find(backup => backup.id === last.backup_id), stamp = from ? when(from.created_at) : "";
    if (last.state === "restoring") return { text: stamp ? say("backups.restoringFrom", { when: stamp }) : say("backups.restoringNow"), tone: "busy" };
    const ended = Date.parse(last.finished_at ?? last.created_at);
    if (!Number.isFinite(ended) || Date.now() - ended > RESTORE_TOLD_FOR) return null;
    if (last.state === "restored") return { text: [stamp ? say("backups.restoredFrom", { when: stamp }) : say("backups.restored"), last.previous_id ? say("backups.keptBefore") : ""].filter(Boolean).join(""), tone: "good" };
    if (last.state === "failed") return { text: say("backups.restoreFailed", { reason: serviceReason(last.error) }), tone: "bad" };
    if (last.state === "cancelled") return { text: say("backups.restoreCancelled"), tone: "bad" };
    return null;
  });

  return { list, backups, limit, full, empty, held, failure, unsupported, making, uploading, deleting, restoring, restoreLine, load, backUp, upload, save, remove, restore, consequence };
}

export type UnitBackups = ReturnType<typeof useUnitBackups>;

import { onScopeDispose, ref, shallowRef, watch } from "vue";
import { failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitVersion } from "@/api/webUnits";
import type { ServiceItem } from "./model";

/** A service's versions, newest first, and again whenever there may be another one or one's fate is known. */
export function useVersions(item: () => ServiceItem) {
  const versions = shallowRef<UnitVersion[]>([]), loaded = ref(false), loading = ref(false), error = ref("");
  let ticket = 0, controller: AbortController | undefined;
  async function load() {
    const mine = ++ticket, abort = new AbortController();
    controller?.abort(); controller = abort; loading.value = true;
    try {
      const answer = await webUnitsApi.versions(item().id, abort.signal);
      if (mine !== ticket) return;
      versions.value = [...(answer.versions ?? [])].sort((a, b) => b.number - a.number);
      loaded.value = true; error.value = "";
    } catch (cause) { if (mine === ticket && !abort.signal.aborted) error.value = failureText(cause); }
    finally { if (mine === ticket) loading.value = false; }
  }
  watch(() => { const { id, latest, version, activation, unit } = item(); return [id, latest, version, activation?.version ?? 0, activation?.state ?? "", unit?.updated_at ?? ""].join("\n"); }, (now, before) => {
    if (before !== undefined && now.split("\n")[0] !== before.split("\n")[0]) { versions.value = []; loaded.value = false; }
    void load();
  }, { immediate: true });
  onScopeDispose(() => { ticket++; controller?.abort(); });
  return { versions, loaded, loading, error, load };
}

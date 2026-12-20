import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { failureCode, failureText } from "@/api/webServiceErrors";
import { buildOver, webUnitsApi, type BuildRun, type UnitBuild } from "@/api/webUnits";
import { buildPrints, newerBuild, type ServiceItem } from "./model";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * A standing service's builds, newest first: what a version's steps were, how
 * long they took and what they printed. Asked for while `on` says they are
 * looked at, and kept current by what is heard of the service. A server without
 * the routes has none, and nothing that needs them is shown.
 */
export function useUnitBuilds(item: () => ServiceItem, on: () => boolean) {
  const panel = useWebServicesPanelState();
  const listed = shallowRef<UnitBuild[]>([]), loaded = ref(false), error = ref("");
  let ticket = 0, controller: AbortController | undefined;
  /** What can be looked at, cancelled and read. */
  const known = computed(() => panel.unitBuilds.value === "on");
  // Pushed to a conversation with its Agent; a page without one, and one of
  // another Agent, has it from the look at the service.
  const heard = computed(() => item().build);
  async function load() {
    if (panel.unitBuilds.value === "absent") return;
    const mine = ++ticket, abort = new AbortController();
    controller?.abort(); controller = abort;
    try {
      const answer = await webUnitsApi.builds(item().id, abort.signal);
      if (mine !== ticket) return;
      listed.value = Array.isArray(answer.builds) ? answer.builds : [];
      panel.unitBuilds.value = "on"; loaded.value = true; error.value = "";
    } catch (cause) {
      if (mine !== ticket || abort.signal.aborted) return;
      loaded.value = true;
      if ((cause as { status?: number }).status === 404 && !failureCode(cause)) panel.unitBuilds.value = "absent";
      else error.value = failureText(cause);
    }
  }
  // Another service, another start, another version, another build, and the end of one.
  watch(() => {
    if (!on()) return "";
    const { key, generation, latest, activation } = item(), run = heard.value;
    return [key, generation, latest, activation?.build?.build_id ?? "", run ? `${run.build_id} ${buildOver(run)}` : ""].join("\n");
  }, (now, before) => {
    if (!now) return;
    if (before && now.split("\n")[0] !== before.split("\n")[0]) { listed.value = []; loaded.value = false; }
    void load();
  }, { immediate: true });
  onScopeDispose(() => { ticket++; controller?.abort(); });
  const runs = computed<UnitBuild[]>(() => {
    const own = heard.value;
    const merged = listed.value.map(run => own?.build_id === run.build_id ? { ...run, ...newerBuild(run, own)! } : run);
    if (own && !merged.some(run => run.build_id === own.build_id)) merged.push(own);
    return merged.sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
  });
  const runOf = (id: string | undefined): BuildRun | undefined => id ? runs.value.find(run => run.build_id === id) : undefined;
  /** Something of it can be read: it is kept, and a step of it printed. */
  const prints = (run: BuildRun | undefined): boolean => !!run && known.value && buildPrints(run) && !!runOf(run.build_id);
  return { known, runs, runOf, prints, loaded, error, load };
}
export type UnitBuilds = ReturnType<typeof useUnitBuilds>;

import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { failureCode, failureText } from "@/api/webServiceErrors";
import { buildOver, webSitesApi, type BuildRun } from "@/api/webUnits";
import { newerBuild, type ServiceItem } from "./model";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * The builds of a conversation's own service, newest first. Asked for only
 * where there can be any — its specification has steps, it was started from a
 * result, or a build of it was heard of — and kept current by what is pushed.
 */
export function useSiteBuilds(item: () => ServiceItem) {
  const panel = useWebServicesPanelState();
  const listed = shallowRef<BuildRun[]>([]), loaded = ref(false), error = ref(""), known = ref(true);
  let ticket = 0, controller: AbortController | undefined;
  const heard = computed(() => panel.builds.value[item().serviceId]);
  /** A build is part of how this service is made. */
  const builds = computed(() => {
    const { site, phase } = item(), spec = site?.spec && typeof site.spec === "object" ? site.spec as { build?: unknown; test?: unknown } : {};
    return !!heard.value || phase === "build" || Array.isArray(spec.build) && spec.build.length > 0 || Array.isArray(spec.test) && spec.test.length > 0 || !!(site as { artifact?: unknown } | undefined)?.artifact;
  });
  async function load() {
    const sid = panel.sessionId.value;
    if (!sid || !builds.value || !known.value) return;
    const mine = ++ticket, abort = new AbortController();
    controller?.abort(); controller = abort;
    try {
      const answer = await webSitesApi.builds(sid, item().id, abort.signal);
      if (mine !== ticket) return;
      listed.value = Array.isArray(answer.builds) ? answer.builds : [];
      loaded.value = true; error.value = "";
      const newest = [...listed.value].sort(newerFirst)[0];
      if (newest) panel.acceptBuild(item().serviceId, newest);
    } catch (cause) {
      if (mine !== ticket || abort.signal.aborted) return;
      // A server without the route has no builds to show.
      if ((cause as { status?: number }).status === 404 && !failureCode(cause)) { known.value = false; loaded.value = true; }
      else error.value = failureText(cause);
    }
  }
  watch(() => [item().key, item().generation, builds.value].join("\n"), () => void load(), { immediate: true });
  watch(() => heard.value && buildOver(heard.value), over => { if (over && loaded.value) void load(); });
  onScopeDispose(() => { ticket++; controller?.abort(); });
  const runs = computed(() => {
    const own = heard.value;
    const merged = listed.value.map(run => own?.build_id === run.build_id ? newerBuild(run, own)! : run);
    if (own && !merged.some(run => run.build_id === own.build_id)) merged.push(own);
    return merged.sort(newerFirst);
  });
  return { runs, builds, loaded, error, load };
}
const newerFirst = (a: BuildRun, b: BuildRun) => Date.parse(b.created_at) - Date.parse(a.created_at);

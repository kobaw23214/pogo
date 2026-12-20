import { computed, inject, onBeforeUnmount, onMounted, shallowRef, watch } from "vue";
import { buildOver, webUnitsApi, type BuildRun } from "@/api/webUnits";
import { serviceAction } from "@/agent/webServiceSteps";
import type { TimelineCall } from "@/agent/timeline";
import { webServicesPanelKey } from "@/components/web-services/panelKey";

/** How long before a call's start a build of it may have been made: the host's clock and the call's stamp are the same clock, give or take. */
const EARLIER_MS = 5000;
/** How often a build nobody tells the page of is asked after while the step waits for it. */
const ASK_EVERY_MS = 5000;

/** Whether a build is the one a step under way waits for: what it is for, and not from before the step. */
export function runFits(call: Pick<TimelineCall, "args" | "startedAt">, run: BuildRun | undefined): run is BuildRun {
  if (!run) return false;
  const action = serviceAction(call.args);
  const kind = action === "test" ? run.purpose === "test" : action === "build" ? run.purpose !== "test" && !run.activate : action === "propose" ? run.activate === true : false;
  return kind && (call.startedAt === undefined || Date.parse(run.created_at) >= call.startedAt - EARLIER_MS);
}

/**
 * The build of a Web service's step that is under way (ui-details 54), as
 * the page hears of it: the panel is told of the builds of the Agent's
 * services as they go. A page that came after the build started, or a
 * service that was never started (its builds are not told), asks for it
 * instead, and again while the step waits.
 */
export function useStepRun(call: () => TimelineCall) {
  const panel = inject(webServicesPanelKey, null);
  const asked = shallowRef<BuildRun>();
  const unitId = computed(() => { const id = call().service?.id ?? ""; return id.startsWith("wu_") ? id : ""; });
  const pushed = computed(() => unitId.value && panel ? panel.itemOf(`unit:${unitId.value}`)?.build : undefined);
  const run = computed(() => [pushed.value, asked.value].filter(one => runFits(call(), one)).sort((a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at))[0]);

  let timer: ReturnType<typeof setTimeout> | undefined, controller: AbortController | undefined, gone = false;
  async function ask() {
    clearTimeout(timer);
    const id = unitId.value;
    if (gone || !id || !panel || !call().running) return;
    // Told of it as it goes: nothing to ask.
    if (runFits(call(), pushed.value) && !buildOver(pushed.value!)) return;
    controller?.abort();
    const mine = new AbortController(); controller = mine;
    try {
      const { builds } = await webUnitsApi.builds(id, mine.signal);
      if (gone || mine.signal.aborted) return;
      asked.value = (Array.isArray(builds) ? builds : []).filter(one => runFits(call(), one)).sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))[0];
    } catch { /* The step says how long it has taken; that is all there is then. */ }
    if (!gone && call().running) timer = setTimeout(() => void ask(), ASK_EVERY_MS);
  }
  onMounted(() => void ask());
  watch(unitId, () => void ask());
  onBeforeUnmount(() => { gone = true; clearTimeout(timer); controller?.abort(); });
  return { run, unitId, panel };
}

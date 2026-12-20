import { onScopeDispose, ref, shallowRef, watch } from "vue";
import { failureText } from "@/api/webServiceErrors";
import type { UsageHistory, UsagePoint } from "@/api/webUnits";
import { mergePoints } from "./usageSeries";

/**
 * A service's usage readings while they are shown: all that are kept at
 * first, then, every interval the server names (about five seconds), only
 * those after the last one. A page in the background asks again when it is
 * looked at; another source starts over.
 */
export function useUsageHistory(source: () => string, load: () => (since: number, signal: AbortSignal) => Promise<UsageHistory>) {
  const points = shallowRef<UsagePoint[]>([]);
  const measured = ref(true), running = ref(false), interval = ref(5), error = ref(""), loaded = ref(false);
  let timer: ReturnType<typeof setTimeout> | undefined, controller: AbortController | undefined, ticket = 0, gone = false;

  async function poll(fresh = false) {
    clearTimeout(timer);
    if (gone) return;
    const mine = ++ticket, abort = new AbortController();
    controller?.abort(); controller = abort;
    const since = fresh || !points.value.length ? 0 : points.value[points.value.length - 1].at;
    let more = false;
    try {
      const answer = await load()(since, abort.signal);
      if (mine !== ticket) return;
      measured.value = answer.measured; running.value = answer.running;
      interval.value = answer.interval_seconds > 0 ? answer.interval_seconds : 5;
      points.value = mergePoints(fresh ? [] : points.value, answer.points ?? []);
      error.value = ""; more = !!answer.more;
    } catch (cause) {
      if (mine !== ticket || abort.signal.aborted) return;
      error.value = failureText(cause);
    }
    loaded.value = true;
    schedule(more ? 0 : Math.max(2, interval.value) * 1000);
  }
  function schedule(ms: number) {
    clearTimeout(timer);
    if (gone) return;
    timer = setTimeout(() => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") return;
      void poll();
    }, ms);
  }
  function visible() { if (document.visibilityState === "visible" && loaded.value) void poll(); }
  if (typeof document !== "undefined") document.addEventListener("visibilitychange", visible);
  watch(source, () => { points.value = []; loaded.value = false; error.value = ""; void poll(true); }, { immediate: true });
  onScopeDispose(() => {
    gone = true; ticket++; clearTimeout(timer); controller?.abort();
    if (typeof document !== "undefined") document.removeEventListener("visibilitychange", visible);
  });
  return { points, measured, running, interval, error, loaded, poll };
}

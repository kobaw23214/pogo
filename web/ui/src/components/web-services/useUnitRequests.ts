import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { failureText } from "@/api/webServiceErrors";
import { toast } from "@/components/base";
import { gt } from "@/i18n";
import { webUnitsApi, type KeptAsk, type UnitRequest } from "@/api/webUnits";
import type { ServiceItem } from "./model";
import { useWebServicesPanelState } from "./useWebServicesPanel";
import { versionName } from "./versionLabel";

/**
 * What of a standing service waits for its owner, newest first: the versions an Agent proposed, and what else
 * it asked for while nobody could be asked (`asks`, with those that are of no use any more until they were
 * seen). Read while there are any and its page is looked at.
 */
export function useUnitRequests(item: () => ServiceItem) {
  const panel = useWebServicesPanelState();
  const requests = shallowRef<UnitRequest[]>([]), asks = shallowRef<KeptAsk[]>([]), limit = ref(0), error = ref("");
  let ticket = 0, controller: AbortController | undefined;
  async function load() {
    const mine = ++ticket, abort = new AbortController();
    controller?.abort(); controller = abort;
    try {
      const answer = await webUnitsApi.requests(item().id, abort.signal, "pending");
      if (mine !== ticket) return;
      requests.value = (Array.isArray(answer.requests) ? answer.requests : []).filter(request => request.state === "pending");
      asks.value = (Array.isArray(answer.asks) ? answer.asks : []).filter(ask => ask.state === "pending" || ask.state === "stale");
      limit.value = typeof answer.limit === "number" ? answer.limit : 0;
      error.value = "";
    } catch (cause) { if (mine === ticket && !abort.signal.aborted) error.value = failureText(cause); }
  }
  // Another service, another request, a decision, and another version in use, which what they change is told against.
  watch(() => item().awaiting || (item().unit?.stale_requests ?? 0) > 0 ? [item().id, item().unit?.pending_requests, item().unit?.stale_requests, item().version, item().unit?.updated_at, panel.shown.value].join("\n") : "", (now, before) => {
    if (!now || before && before.split("\n")[0] !== now.split("\n")[0]) { ticket++; controller?.abort(); requests.value = []; asks.value = []; error.value = ""; }
    if (now && panel.shown.value) void load();
  }, { immediate: true });
  onScopeDispose(() => { ticket++; controller?.abort(); });
  /** The one about a version, if there is one. */
  const requestOf = (version: number) => requests.value.find(request => request.service_version === version);
  const deciding = computed(() => { const what = panel.unitBusy.value[item().id]; return what === "accept" || what === "decline" ? what : ""; });
  async function decide(request: UnitRequest, accept: boolean): Promise<boolean> {
    const done = await panel.decide(item().id, request.id, accept);
    if (done) {
      requests.value = requests.value.filter(other => other.id !== request.id);
      toast(gt(accept ? "webServicePanel.request.accepted" : "webServicePanel.request.declined", { n: versionName(request.service_version_label, request.service_version) }));
    } else {
      const problem = panel.unitProblems.value[item().id];
      if (problem) toast(problem, { tone: "error" });
      void load();
    }
    return done;
  }
  return { requests, asks, limit, error, requestOf, deciding, decide, load };
}
export type UnitRequests = ReturnType<typeof useUnitRequests>;

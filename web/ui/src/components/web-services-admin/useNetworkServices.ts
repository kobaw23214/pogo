import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { webServicesAdminApi, type NetworkService, type NetworkStopped, type WebServicesAdminApi } from "@/api/webServicesAdmin";
import { adminProblem, type AdminProblem } from "./adminProblem";

/**
 * The services on the network of Web services, and stopping all of them: what
 * has to be done before going back to a gateway or a runner that knows nothing
 * of it. A server that has not got this does not offer it.
 */
export function useNetworkServices({ active, api = webServicesAdminApi }: { active: () => boolean; api?: Pick<WebServicesAdminApi, "network" | "stopNetwork"> }) {
  const services = shallowRef<NetworkService[] | null>(null);
  const problem = shallowRef<AdminProblem | null>(null);
  const loading = ref(false);
  const stopping = ref(false);
  const stopProblem = shallowRef<AdminProblem | null>(null);
  /** What the last stop came to, until the page is opened again. */
  const outcome = shallowRef<NetworkStopped | null>(null);
  let disposed = false;
  let serial = 0;

  const off = computed(() => !services.value && !!problem.value && (problem.value.code === "FEATURE_DISABLED" || [403, 404].includes(problem.value.status)));
  const known = computed(() => !!services.value || !!problem.value);

  async function load() {
    const ticket = ++serial;
    loading.value = true;
    try {
      const next = (await api.network()).services ?? [];
      if (disposed || ticket !== serial) return;
      services.value = next;
      problem.value = null;
    } catch (cause) {
      if (!disposed && ticket === serial) problem.value = adminProblem(cause);
    } finally {
      if (!disposed && ticket === serial) loading.value = false;
    }
  }

  /** Stops all of them, and reads again what is left. */
  async function stop() {
    if (stopping.value) return;
    stopping.value = true;
    stopProblem.value = null;
    outcome.value = null;
    try {
      const result = await api.stopNetwork();
      if (disposed) return;
      outcome.value = { stopped: result.stopped, failed: result.failed ?? [] };
      await load();
    } catch (cause) {
      if (!disposed) stopProblem.value = adminProblem(cause);
    } finally {
      if (!disposed) stopping.value = false;
    }
  }

  watch(active, (now) => {
    if (!now || stopping.value) return;
    outcome.value = null;
    stopProblem.value = null;
    void load();
  }, { immediate: true });
  onScopeDispose(() => { disposed = true; });

  return { services, problem, loading, off, known, load, stopping, stopProblem, outcome, stop };
}

export type NetworkServicesStore = ReturnType<typeof useNetworkServices>;

import { computed, onScopeDispose, ref, shallowRef, watch } from "vue";
import { webEgressApi, type EgressAdminService, type EgressAdminState, type EgressSaved, type EgressSwitched, type WebEgressApi } from "@/api/webEgress";
import { serviceUp } from "@/components/web-services/egress";
import { adminProblem, type AdminProblem } from "./adminProblem";

/**
 * What Web services may reach outside, as an administrator sees it (docs/design/web-services-egress.md §4):
 * whether the platform can, the main switch, and the services that ask for something or have an approval.
 * A server from before has none of it (404), and the page does without the card.
 */
export function useEgressAdmin({ active, api = webEgressApi }: { active: () => boolean; api?: Pick<WebEgressApi, "admin" | "setEnabled"> }) {
  const state = shallowRef<EgressAdminState | null>(null);
  const problem = shallowRef<AdminProblem | null>(null);
  const loading = ref(false);
  const switching = ref(false);
  const switchProblem = shallowRef<AdminProblem | null>(null);
  /** What the last turn of the switch came to, until the page is opened again. */
  const outcome = shallowRef<EgressSwitched | null>(null);
  let disposed = false;
  let serial = 0;

  const off = computed(() => !state.value && !!problem.value && (problem.value.code === "FEATURE_DISABLED" || [403, 404].includes(problem.value.status)));
  const known = computed(() => !!state.value || !!problem.value);

  async function load() {
    const ticket = ++serial;
    loading.value = true;
    try {
      const next = await api.admin();
      if (disposed || ticket !== serial) return;
      state.value = next;
      problem.value = null;
    } catch (cause) {
      if (!disposed && ticket === serial) problem.value = adminProblem(cause);
    } finally {
      if (!disposed && ticket === serial) loading.value = false;
    }
  }

  /** The services a turn of the switch restarts: those that run and have an approval, or reach outside now. */
  const restartedBySwitch = computed<EgressAdminService[]>(() => (state.value?.services ?? []).filter((row) => serviceUp(row.state) && (!!row.approved || !!row.running)));

  /** Turns the main switch, and reads again how every service stands. */
  async function setEnabled(on: boolean) {
    if (switching.value) return;
    switching.value = true;
    switchProblem.value = null;
    outcome.value = null;
    try {
      const result = await api.setEnabled(on);
      if (disposed) return;
      outcome.value = result;
      if (state.value) state.value = { ...state.value, enabled: result.enabled };
      await load();
    } catch (cause) {
      if (!disposed) switchProblem.value = adminProblem(cause);
    } finally {
      if (!disposed) switching.value = false;
    }
  }

  /** A service as the dialog saved it: its row at once, then all of them as the server has them. */
  function saved(result: EgressSaved) {
    const { restarted: _restarted, restart_error: _error, ...row } = result;
    if (state.value) state.value = { ...state.value, services: state.value.services.map((one) => (one.service_id === row.service_id ? { ...one, ...row } : one)) };
    void load();
  }

  watch(active, (now) => {
    if (!now || switching.value) return;
    outcome.value = null;
    switchProblem.value = null;
    void load();
  }, { immediate: true });
  onScopeDispose(() => { disposed = true; });

  return { state, problem, loading, off, known, load, restartedBySwitch, switching, switchProblem, outcome, setEnabled, saved };
}

export type EgressAdminStore = ReturnType<typeof useEgressAdmin>;

import { computed, onScopeDispose, ref, watch } from "vue";
import type { WebDependenciesApi } from "@/api/webDependencies";
import type { WebServicesAdminApi } from "@/api/webServicesAdmin";
import { useDependencies } from "./useDependencies";
import { useDependencyFill } from "./useDependencyFill";
import { useNetworkServices } from "./useNetworkServices";
import { useWebServicesAdmin } from "./useWebServicesAdmin";

/** How long the page waits for the sections that may not be there. */
export const SECTIONS_WAIT_MS = 1000;

/**
 * Everything the Web services settings page holds: the policy, the
 * repositories and the cache of dependencies, and the services to stop before
 * going back. One Save and one count for what is edited. How many versions of
 * a service are kept is not a setting (pogo/webunit/records.go).
 */
export function useWebServicesPage({ active, api, dependenciesApi }: { active: () => boolean; api?: WebServicesAdminApi; dependenciesApi?: WebDependenciesApi }) {
  const policy = useWebServicesAdmin({ active, ...(api ? { api } : {}) });
  // Where Web services are not set up there is nothing else to ask for.
  const more = () => active() && !!policy.state.value;
  const dependencies = useDependencies({ active: more, ...(dependenciesApi ? { api: dependenciesApi } : {}) });
  const fill = useDependencyFill({ active: more, store: dependencies });
  const network = useNetworkServices({ active: more, ...(api ? { api } : {}) });

  // Sections that turn up late would push the rest of the page down: the page
  // waits for them, though not for long.
  const waited = ref(false);
  let timer: ReturnType<typeof setTimeout> | undefined;
  watch(more, (now) => {
    clearTimeout(timer);
    if (now && !waited.value) timer = setTimeout(() => { waited.value = true; }, SECTIONS_WAIT_MS);
  }, { immediate: true });
  onScopeDispose(() => clearTimeout(timer));
  const ready = computed(() => !!policy.state.value && (waited.value || (dependencies.known.value && network.known.value)));

  const changeCount = computed(() => policy.changeCount.value + dependencies.changeCount.value);
  const saving = computed(() => policy.saving.value || dependencies.saving.value);

  /** Saves what the page holds. While something that was typed for a repository
   *  cannot be saved, or the policy's part is held back, none of it is. */
  async function save() {
    if (saving.value || !dependencies.check()) return;
    const both = policy.changeCount.value > 0;
    if (both) {
      await policy.save();
      if (policy.changeCount.value) return;
    }
    // Each part says it saved at most once between them: the policy's save says so first.
    if (dependencies.changeCount.value) await dependencies.save(both);
  }

  function discard() {
    policy.discard();
    dependencies.discard();
  }

  async function load() {
    const before = !!policy.state.value;
    await policy.load();
    // Otherwise they are read as soon as it is known that there is something to read.
    if (before) await Promise.all([dependencies.load(), network.load()]);
  }

  return { policy, dependencies, fill, network, ready, loadMessage: policy.loadMessage, load, changeCount, saving, save, discard };
}

export type WebServicesPageStore = ReturnType<typeof useWebServicesPage>;

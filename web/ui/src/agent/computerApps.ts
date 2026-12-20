import { computed, ref, shallowRef, watch, type Ref } from "vue";
import { computerApi, type ComputerApps } from "@/api/client";

const appKey = (name: string) => name.toUpperCase();
function validName(name: string) {
  return typeof name === "string" && /^[A-Za-z0-9_][A-Za-z0-9_. -]{0,63}$/.test(name) && !name.endsWith(" ");
}

export function validAppScope(names: string[]) {
  return names.length >= 2 && names.length <= 4 && names.every(validName) &&
    new Set(names.map(appKey)).size === names.length;
}

// A process name is usable only if it identifies exactly one eligible window.
// The foreground application is fixed at position zero for this selection.
export function appOptions(snapshot: ComputerApps) {
  const { apps, truncated } = snapshot;
  if (truncated !== false || !Array.isArray(apps) || apps.length > 64 ||
      apps.some(a => typeof a?.name !== "string" || typeof a.active !== "boolean")) return;
  const active = apps.filter(a => a.active);
  if (active.length !== 1) return;
  const counts = new Map<string, number>();
  for (const { name } of apps) {
    const key = appKey(name);
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  const foreground = active[0].name;
  if (!validName(foreground) || counts.get(appKey(foreground)) !== 1) return;
  const others = apps.filter(a => !a.active && validName(a.name) && counts.get(appKey(a.name)) === 1).map(a => a.name);
  return { foreground, others };
}

// Load once for the selected PC while the picker is open. Directory polling
// never refreshes this list or silently adds apps to an existing task.
export function useComputerApps(target: Ref<string | undefined>) {
  const refreshKey = ref(0);
  const pending = ref(false);
  const options = shallowRef<ReturnType<typeof appOptions>>();
  const selected = ref<string[]>([]);
  const scope = computed(() => {
    const view = options.value;
    if (!view || !selected.value.every(name => view.others.includes(name))) return;
    const names = [view.foreground, ...selected.value];
    return validAppScope(names) ? names : undefined;
  });
  watch([target, refreshKey], async ([id], _, onCleanup) => {
    options.value = undefined;
    selected.value = [];
    pending.value = !!id;
    if (!id) return;
    const controller = new AbortController();
    onCleanup(() => controller.abort());
    try {
      const snapshot = await computerApi.apps(id, controller.signal);
      if (!controller.signal.aborted) options.value = appOptions(snapshot);
    } catch {
      // Remain unselectable on an offline, stale or incomplete response.
    } finally {
      if (!controller.signal.aborted) pending.value = false;
    }
  }, { immediate: true, flush: "sync" });
  return { options, pending, selected, scope, refresh: () => { refreshKey.value++; } };
}

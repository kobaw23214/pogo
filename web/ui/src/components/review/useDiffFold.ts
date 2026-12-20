import { computed, ref, watch, type ComputedRef } from "vue";

// A large patch is revealed in pages so one click never mounts thousands of
// line widgets at once. A deep link to a review finding must still reach it.
export function useDiffFold<T>(rows: ComputedRef<T[]>, initial: () => number, identity: () => string, marked: (row: T) => boolean) {
  const limit = ref(initial());
  watch([identity, initial], () => { limit.value = initial(); }, { flush: "sync" });
  watch([() => rows.value.findIndex(marked), identity, initial], ([index]) => {
    if (index >= limit.value) limit.value = index + 1;
  }, { immediate: true, flush: "sync" });
  const shown = computed(() => rows.value.slice(0, limit.value));
  const collapsible = computed(() => rows.value.length > initial());
  const expanded = computed(() => limit.value >= rows.value.length);
  const next = computed(() => Math.min(200, Math.max(0, rows.value.length - limit.value)));
  function toggle() { limit.value = expanded.value ? initial() : limit.value + next.value; }
  return { shown, collapsible, expanded, next, toggle };
}

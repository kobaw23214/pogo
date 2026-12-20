import { onBeforeUnmount, onMounted, ref, watch, type Ref } from "vue";

/**
 * The current time, moving once a second while `running` says something on
 * screen is counting ("Running · 12 s"). It stands still otherwise, so a
 * conversation of finished cards keeps no timer.
 */
export function useNow(running: () => boolean): Ref<number> {
  const now = ref(Date.now());
  let timer: ReturnType<typeof setInterval> | undefined;
  const stop = () => { if (timer !== undefined) { clearInterval(timer); timer = undefined; } };
  const sync = (on: boolean) => {
    if (!on) return stop();
    now.value = Date.now();
    if (timer === undefined) timer = setInterval(() => { now.value = Date.now(); }, 1000);
  };
  // Mounted only: a server render has no clock to keep.
  onMounted(() => { sync(running()); watch(running, sync); });
  onBeforeUnmount(stop);
  return now;
}

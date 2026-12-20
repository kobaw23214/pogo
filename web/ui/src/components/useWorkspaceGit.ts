import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from "vue";
import { projectGitFolder, setProjectGitEnabled, type ProjectGitState } from "@/api/projectGit";

type Choice = { dir: string; mode: "enable" | "disable"; state?: ProjectGitState };

export function useWorkspaceGit(
  session: () => string | null | undefined, workspace: () => string | undefined,
  showGit: () => void, hideGit: () => void,
) {
  const dir = ref(".");
  const state = shallowRef<ProjectGitState>();
  const choice = shallowRef<Choice>();
  const problem = ref("");
  const busy = ref(false);
  const open = computed(() => !!choice.value);
  let epoch = 0;
  let probe: AbortController | undefined;
  let mounted = false;
  const key = () => "pogo:git-folder:" + JSON.stringify([session(), workspace()]);
  const reason = (err: unknown) => err instanceof Error ? err.message : String(err);

  function cancel() {
    if (busy.value) return;
    ++epoch;
    probe?.abort();
    choice.value = undefined;
    problem.value = "";
  }
  function adopt(target: string, next: ProjectGitState) {
    dir.value = target;
    state.value = next;
    try { sessionStorage.setItem(key(), target); } catch { /* storage unavailable */ }
  }
  async function lookup(target: string, intent?: Choice["mode"]) {
    const sid = session();
    if (!sid || busy.value) return;
    const ticket = ++epoch;
    probe?.abort();
    probe = new AbortController();
    if (intent) {
      choice.value = { dir: target, mode: intent };
      problem.value = "";
    }
    try {
      const next = await projectGitFolder(sid, target, probe.signal);
      if (ticket !== epoch) return;
      if (intent === "enable" && next.enabled) {
        choice.value = undefined;
        adopt(target, next);
        showGit();
      } else if (intent) {
        choice.value = { dir: target, mode: intent, state: next };
      } else {
        state.value = next;
        if (!next.enabled) hideGit();
      }
    } catch (err) {
      if (ticket === epoch && intent) problem.value = reason(err);
    }
  }
  async function confirm() {
    const sid = session(), current = choice.value;
    if (!sid || !current || busy.value) return;
    if (!current.state || problem.value) { await lookup(current.dir, current.mode); return; }
    if (current.mode === "enable" && current.state.parent) {
      await lookup(current.state.parent, "enable");
      return;
    }
    if (!current.state.canWrite) return;
    const ticket = ++epoch;
    busy.value = true;
    try {
      const next = await setProjectGitEnabled(sid, current.dir, current.mode === "enable");
      if (ticket !== epoch) return;
      choice.value = undefined;
      adopt(current.dir, next);
      if (next.enabled) showGit(); else hideGit();
    } catch (err) {
      if (ticket === epoch) problem.value = reason(err);
    } finally {
      if (ticket === epoch) busy.value = false;
    }
  }
  function reload() {
    if (mounted && !choice.value && !busy.value) void lookup(dir.value);
  }
  function reset() {
    ++epoch;
    probe?.abort();
    state.value = undefined;
    choice.value = undefined;
    busy.value = false;
    problem.value = "";
    hideGit();
    try { dir.value = sessionStorage.getItem(key()) || "."; } catch { dir.value = "."; }
    reload();
  }
  watch([session, workspace], reset, { flush: "sync" });
  onMounted(() => { mounted = true; reset(); });
  onBeforeUnmount(() => { ++epoch; probe?.abort(); });
  function update(next: ProjectGitState) {
    if (next.folder !== dir.value) return;
    state.value = next;
    if (!next.enabled) hideGit();
  }
  return { dir, state, choice, open, busy, problem, lookup, cancel, confirm, reload, update };
}

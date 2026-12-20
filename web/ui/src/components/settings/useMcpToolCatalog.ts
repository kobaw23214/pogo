import { computed, ref, shallowRef, watch, type Ref } from "vue";
import { api } from "@/api/client";
import type { McpServerGroup } from "@/api/types";

export function useMcpToolCatalog(server: Ref<string>) {
  const shownName = ref("");
  const group = shallowRef<McpServerGroup>();
  const query = ref("");
  const failed = ref(false);
  const attempt = ref(0);

  // Read one server's cached tools only while its dialog is open. Avoid a
  // probe, and discard late responses after closing or changing servers.
  watch([server, attempt], async ([name], _, onCleanup) => {
    if (!name) return;
    shownName.value = name;
    const controller = new AbortController();
    onCleanup(() => controller.abort());
    query.value = "";
    failed.value = false;
    group.value = undefined;
    try {
      const snapshot = await api.mcpServerTools(name, controller.signal);
      if (controller.signal.aborted) return;
      if (snapshot.name !== name || !Array.isArray(snapshot.tools)) {
        failed.value = true;
        return;
      }
      group.value = snapshot;
    } catch {
      if (!controller.signal.aborted) failed.value = true;
    }
  }, { immediate: true });

  const filtered = computed(() => {
    const all = group.value?.tools ?? [];
    const q = query.value.trim().toLowerCase();
    if (!q) return all;
    return all.filter(tool => [tool.name, tool.wire_name, tool.title, tool.description, tool.group,
      ...Object.keys(tool.input_schema?.properties ?? {})].some(text => text?.toLowerCase().includes(q)));
  });

  return { name: shownName, group, query, filtered, failed, retry: () => attempt.value++ };
}

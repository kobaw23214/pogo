<script setup lang="ts">
import { computed } from "vue";
import type { AssistantWorkReport } from "@/api/platform";
import type { SessionInfo } from "@/api/types";
import type { WorkspaceFileScope } from "@/agent/workspaceFileNavigation";
import { parseHTMLArtifact, resolveHTMLArtifact } from "@/agent/htmlArtifact";
import { previewSpecs } from "@/agent/reportArtifacts";
import HTMLArtifact from "../HTMLArtifact.vue";
import AssistantReplyText from "./AssistantReplyText.vue";

const props = defineProps<{
  report: AssistantWorkReport;
  agentId: string;
  workerSession: string;
  sessions?: SessionInfo[];
  previewScope?: (sessionId: string) => WorkspaceFileScope | null;
}>();

// The assistant and the worker may both have a file named report.html.
// Use the same verified catalog entry and attachment policy as the worker
// peek. Missing sessions and room workspaces keep their ordinary Open link.
const scope = computed(() => {
  if (!props.workerSession || !props.report.html_previews?.length) return null;
  const worker = props.sessions?.find(item => item.id === props.workerSession);
  if (!worker?.cwd || worker.room || worker.assistant?.role === "router" || (worker.agent_id && worker.agent_id !== props.agentId)) return null;
  const value = props.previewScope?.(worker.id);
  if (!value || value.conversationId !== worker.id || value.cwd !== worker.cwd) return null;
  // Downloads are addressed from the server root. Never turn a missing or
  // mismatched workspace into a link to the same filename at the root.
  const root = value.root?.replace(/\/$/, "");
  const relative = value.workspace?.replace(/\/$/, "") || "";
  if (root === undefined || (relative ? `${root}/${relative}` : root) !== worker.cwd.replace(/\/$/, "")) return null;
  return value;
});

const previews = computed(() => {
  const out = new Map<string, string>();
  if (!scope.value || !Array.isArray(props.report.html_previews)) return out;
  for (const entry of props.report.html_previews.slice(0, 3)) {
    const spec = parseHTMLArtifact(JSON.stringify(entry) ?? "");
    if (!spec) continue;
    const resolved = resolveHTMLArtifact(spec, scope.value);
    // A receipt names an exact cwd-relative file, never an absolute path,
    // a link with a fragment or a name to look up in another workspace.
    if (resolved?.target.path !== spec.path) continue;
    out.set(spec.path, JSON.stringify(spec));
  }
  return out;
});

// The host normalizes ./report.html and absolute worker paths in the receipt.
// A reference in the original summary can still use either spelling.
function shown(path: string) {
  if (!previews.value.size) return false;
  const target = resolveHTMLArtifact({ path }, scope.value)?.target;
  return !!target && previews.value.has(target.path);
}
const files = computed(() => (props.report.artifacts ?? []).filter(path => !shown(path)));
const summary = computed(() => {
  const text = props.report.summary;
  if (!previews.value.size || !text) return text;
  const lines = text.split(/\r\n?|\n/);
  previewSpecs(text, (spec, [first, end]) => {
    if (shown(spec.path)) lines.fill("", first, end);
  });
  return lines.join("\n").trim();
});
</script>

<template>
  <div class="assistant-report">
    <AssistantReplyText v-if="summary" :source="summary" />
    <HTMLArtifact v-for="[path, source] in previews" :key="JSON.stringify([workerSession, scope?.cwd, report.run_id, report.at, path])"
      :source="source" :scope="scope" receipt />
    <slot :files="files" />
  </div>
</template>

<style scoped>
.assistant-report { display: flex; flex-direction: column; gap: 6px; min-width: 0; }
</style>

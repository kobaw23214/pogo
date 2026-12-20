<script setup lang="ts">
import { inject, nextTick, onBeforeUnmount, ref, shallowRef, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { CodeReviewFinding } from "@/api/types";
import { codeReviewKey } from "@/agent/codeReview";
import { parseUnifiedPatch, type DiffLine } from "@/agent/displayDiff";
import { buildExchanges } from "@/agent/exchanges";
import { attachmentWorkspacePath, workspaceFilePath } from "@/agent/officeFiles";
import type { TimelineItem } from "@/agent/timeline";
import { legacyChangeLines, turnResultFiles } from "@/agent/turnResults";
import { workspaceRelativePath } from "@/agent/workspaceReference";
import { workspaceFileNavigationKey } from "@/agent/workspaceFileNavigation";
import ChangeDiff from "../ChangeDiff.vue";
import CodeReviewSection from "./CodeReviewSection.vue";
import ReviewFileLabel from "./ReviewFileLabel.vue";
import ReviewSubmitBar from "./ReviewSubmitBar.vue";

const props = defineProps<{ sessionId: string; workspace?: string; items: TimelineItem[]; hasChanges: boolean }>();
const emit = defineEmits<{ preview: [path: string] }>();
const { t } = useI18n();
const ctx = inject(codeReviewKey, null);
const navigation = inject(workspaceFileNavigationKey, null);
const detail = ref<HTMLElement | null>(null);
const selected = shallowRef<{ path: string; line?: number; turnId?: string; chunks: DiffLine[][] } | null>(null);
let request: AbortController | undefined;

function clear() {
  request?.abort();
  selected.value = null;
}
onBeforeUnmount(clear);
watch(() => [props.sessionId, ctx?.review.value?.id], clear);

function sessionPath(path: string) {
  const scope = navigation?.scope();
  if (path.startsWith("/") && scope?.conversationId === props.sessionId) {
    return workspaceRelativePath(path, scope.cwd);
  }
  return workspaceRelativePath(path, props.workspace ?? "") ?? workspaceFilePath(path);
}

// A finding refers to the newest retained edit of its file. Fetch only that
// turn's immutable patch, or use the tool receipt saved in older transcripts.
async function locate(finding: CodeReviewFinding): Promise<"shown" | "not-in-diff" | "not-changed"> {
  clear();
  const path = sessionPath(finding.file);
  if (!path) return "not-changed";
  const exchanges = buildExchanges(props.items, false);
  for (let index = exchanges.length - 1; index >= 0; index--) {
    const exchange = exchanges[index];
    if (exchange.user?.undone || (exchange.user?.turnChangeCount === 0 && !exchange.user.turnChangePartial)) continue;
    const file = turnResultFiles(exchange).find(file => sessionPath(file.path) === path);
    if (!file) continue;
    let chunks: DiffLine[][];
    const user = exchange.user;
    const frozen = !!user && (user.turnChangeCount !== undefined || !!user.turnChangePartial);
    const read = new AbortController();
    request = read;
    if (frozen) {
      try {
        const result = await api.turnChangeDiff(props.sessionId, user.id, path, read.signal);
        chunks = [parseUnifiedPatch(result.patch)];
      } catch { return "not-in-diff"; }
    } else {
      chunks = legacyChangeLines(exchange, file.path);
    }
    if (read.signal.aborted || !chunks.some(chunk => chunk.length)) return "not-in-diff";
    selected.value = { path, line: finding.line, turnId: frozen ? user.id : undefined, chunks };
    await nextTick();
    if (read.signal.aborted) return "not-in-diff";
    const line = finding.line ? detail.value?.querySelector?.<HTMLElement>(".marked") : detail.value;
    (line ?? detail.value)?.scrollIntoView?.({ block: "nearest" });
    return !finding.line || chunks.some(chunk => chunk.some(line => line.kind !== "del" && line.no === finding.line)) ? "shown" : "not-in-diff";
  }
  return "not-changed";
}
</script>

<template>
  <div class="code-review-panel">
    <CodeReviewSection :has-changes="hasChanges" :locate="locate" @preview="emit('preview', attachmentWorkspacePath(workspace, $event))" />
    <div v-if="selected" ref="detail" class="finding-diff">
      <div class="finding-path"><ReviewFileLabel :path="selected.path" /></div>
      <ChangeDiff v-for="(lines, index) in selected.chunks" :key="index" :lines="lines" :mark="selected.line"
        :path="selected.path" :label="t('files.diffOf', { name: selected.path })" :review="{ sessionId, path: selected.path, turnId: selected.turnId }" />
      <ReviewSubmitBar v-if="selected.turnId" :session-id="sessionId" :turn-id="selected.turnId" />
    </div>
    <ReviewSubmitBar :session-id="sessionId" />
  </div>
</template>

<style scoped>
.code-review-panel { display: grid; gap: 12px; min-width: 0; }
.finding-diff { min-width: 0; overflow: hidden; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); }
.finding-path { padding: 8px 12px; background: var(--el-fill-color-extra-light); }
</style>

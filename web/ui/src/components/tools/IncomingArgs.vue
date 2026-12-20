<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { incomingPath, incomingWorkItemArgs, previewLines } from "@/agent/argsPreview";
import { createIncomingSampler } from "@/agent/incomingSampler";
import { isLiveFileTool, type LiveFileTool } from "@/agent/liveFileArgs";
import LiveFileBody from "./LiveFileBody.vue";
import { resolveToolIdentity, useToolIdentityCatalog } from "@/agent/toolIdentity";
import type { ToolPresentation } from "@/agent/toolPresentation";
import type { IncomingArgs } from "@/api/types";
import type { OpenFileTarget } from "../dockSheets";
import ToolCallHeader from "../ToolCallHeader.vue";

const props = withDefaults(defineProps<{
  incoming: IncomingArgs;
  compact?: boolean;
  /** Draws a write's or an edit's lines under the row; a host that keeps its own across the call's start says false. */
  body?: boolean;
  /** The +N −M the host's lines show, for the row. */
  change?: { added: number; removed: number };
}>(), { body: true });
const emit = defineEmits<{ "open-file": [OpenFileTarget] }>();

const { t } = useI18n();
const catalog = useToolIdentityCatalog();
const fileTool = computed(() => isLiveFileTool(props.incoming.name));
// Other tools' arguments are a line of text that changes in place: once a
// second is plenty. A file being written is drawn every frame instead
// (LiveFileBody), so it reads from the arguments as they are.
const sampled = ref({ ...props.incoming });
const sampler = createIncomingSampler<IncomingArgs>(value => { sampled.value = value; });
watch(
  () => [props.incoming.head, props.incoming.tail, props.incoming.bytes, props.incoming.lines, props.incoming.preview_added, props.incoming.preview_removed, props.incoming.name],
  () => { if (fileTool.value) sampled.value = { ...props.incoming }; else sampler.push({ ...props.incoming }); },
  { immediate: true },
);
onBeforeUnmount(sampler.cancel);

const path = computed(() => incomingPath(sampled.value));
function openPath() {
  const target = path.value;
  if (target) emit("open-file", { path: target, name: target.split(/[\\/]/).pop() || target });
}
const kb = computed(() => (sampled.value.bytes / 1024).toFixed(1));
const lines = computed(() => sampled.value.lines ?? 0);
const added = computed(() => sampled.value.preview_added ?? (props.incoming.name === "write" ? lines.value : 0));
const removed = computed(() => sampled.value.preview_removed ?? 0);
// Plain text on purpose: syntax-highlighting a partial document on every
// fragment is the O(n²) trap the raw tail window exists to avoid.
const preview = computed(() => previewLines(sampled.value.tail ?? "", 10).join("\n"));
const workArgs = computed(() => incomingWorkItemArgs(props.incoming));
const presentation = computed<ToolPresentation>(() => {
  const identity = resolveToolIdentity(props.incoming.name, workArgs.value ?? (path.value ? { path: path.value } : undefined), undefined, catalog.value);
  return {
    ...identity,
    name: workArgs.value ? identity.name : t("toolDisclosure.generatingArguments"),
    secondary: workArgs.value ? undefined : identity.name,
    target: path.value || identity.target || t("toolDisclosure.objectPending"),
    protocolName: props.incoming.name,
    state: "done",
    statusLabel: t("toolDisclosure.notExecuted"),
  };
});
const fileTarget = computed<OpenFileTarget | undefined>(() => path.value ? { path: path.value, name: path.value.split(/[\\/]/).pop() || path.value } : undefined);

// A file being written is the same row the started call will be (ToolCall):
// its verb, the path, +N −M, and where it stands — so when the call starts
// only the words at the right change.
const ownChange = ref<{ added: number; removed: number } | null>(null);
const fileChange = computed(() => props.change ?? ownChange.value ?? { added: added.value, removed: removed.value });
const filePresentation = computed<ToolPresentation>(() => {
  const identity = resolveToolIdentity(props.incoming.name, path.value ? { path: path.value } : undefined, undefined, catalog.value);
  const change = fileChange.value;
  return {
    ...identity,
    name: identity.verb ?? identity.name,
    target: path.value || t("toolDisclosure.objectPending"),
    change: change.added + change.removed > 0 ? change : undefined,
    protocolName: props.incoming.name,
    state: "running",
    statusLabel: t("incomingArgs.generating", { kb: kb.value, lines: lines.value }),
  };
});
</script>

<template>
  <div class="incoming" :class="{ file: fileTool, compact }">
    <!-- A file being written: its row, and its lines typing in (unless the host draws them). -->
    <template v-if="fileTool">
      <ToolCallHeader :layered="compact" :presentation="filePresentation" data-testid="incoming-file-row">
        <span class="badge pending">{{ t("incomingArgs.notWritten") }}</span>
      </ToolCallHeader>
      <LiveFileBody v-if="body" :name="incoming.name as LiveFileTool" :incoming="incoming" live @stats="ownChange = $event" />
    </template>
    <ToolCallHeader v-else-if="compact" layered :presentation="presentation" :file-target="fileTarget" @open-file="emit('open-file', $event)" />
    <div v-else class="line">
      <span class="dot" />
      <span class="name">{{ workArgs ? presentation.name : incoming.name || t("incomingArgs.toolFallback") }}</span>
      <button v-if="path && !fileTool" type="button" class="path file-link" v-tip="t('toolCall.openFile', { path })" :data-open-file="path" @click="openPath">{{ path }}</button>
      <span v-else class="path">{{ path || (workArgs ? presentation.target : "…") }}</span>
      <span v-if="fileTool" class="diffstats">
        <span class="added">+{{ added }}</span>
        <span v-if="incoming.name === 'edit'" class="removed">-{{ removed }}</span>
      </span>
      <span class="badges">
        <span class="badge">{{ t(fileTool ? "incomingArgs.generating" : "incomingArgs.received", { kb, lines }) }}</span>
        <span v-if="fileTool" class="badge pending">{{ t("incomingArgs.notWritten") }}</span>
      </span>
    </div>
    <pre v-if="!fileTool && !compact && preview" class="preview">{{ preview }}</pre>
  </div>
</template>

<style scoped lang="scss">
/* Quieter than a running tool card on purpose: the call has not started yet,
   its arguments are still being generated, so everything here is muted. */
.incoming {
  margin: 6px 0;
}
.incoming.compact:not(.file) { margin: 0; }

.line {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.75rem;
}

.dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--el-text-color-secondary);
  flex: 0 0 auto;
  animation: var(--pg-breathe);
}

.name {
  font-family: ui-monospace, monospace;
  font-weight: 600;
  color: var(--el-text-color-regular);
}

.path {
  min-width: 0;
  font-family: ui-monospace, monospace;
  color: var(--el-text-color-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.file-link {
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--pg-link-color);
  text-align: left;
  cursor: pointer;
}
.file-link:hover { text-decoration: underline; text-underline-offset: 2px; }
.file-link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: 2px; }

.diffstats {
  display: inline-flex;
  gap: 4px;
  flex: 0 0 auto;
  font-size: var(--pg-font-note);
  font-variant-numeric: tabular-nums;
  .added { color: var(--pg-success-text); }
  .removed { color: var(--pg-danger-text); }
}

.badges {
  display: flex;
  align-items: center;
  gap: 5px;
  margin-left: auto;
  flex: 0 0 auto;
}

.badge {
  font-size: var(--pg-font-note);
  padding: 1px 6px;
  border-radius: 3px;
  background: var(--el-fill-color);
  color: var(--el-text-color-secondary);
  flex: 0 0 auto;
}

.badge.pending {
  background: var(--el-color-primary-light-9);
  color: var(--pg-accent-text);
}

.preview {
  margin: 6px 0 10px 14px;
  max-height: 220px;
  overflow: auto;
  font: 0.75rem/1.55 ui-monospace, monospace;
  color: var(--el-text-color-secondary);
  white-space: pre-wrap;
  word-break: break-all;
  border-left: 1px dashed var(--el-border-color);
  padding-left: 10px;
}
</style>

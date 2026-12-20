<script setup lang="ts">
import { onScopeDispose, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import type { ShellJobOutput, ShellJobRecord } from "@/api/types";
import { validShellJobRecord, shellJobActive } from "@/agent/shellTasks";
import LinkButton from "./LinkButton.vue";

const props = defineProps<{ sessionId: string; task: ShellJobRecord }>();
const emit = defineEmits<{ updated: [task: ShellJobRecord] }>();
const { t } = useI18n();
const page = ref<ShellJobOutput | null>(null);
const outputElement = ref<HTMLElement | null>(null);
let atBottom = true;
const reading = ref(false), stopping = ref(false);
const logError = ref(false), stopError = ref(false);
const lifetime = new AbortController();
let logRequest: AbortController | undefined;

function followTail() {
  logRequest?.abort();
  reading.value = false;
  logError.value = false;
  atBottom = true;
  page.value = null;
}

function noteScroll() {
  const el = outputElement.value;
  if (el && !page.value) atBottom = el.scrollHeight - el.scrollTop - el.clientHeight <= 4;
}

watch([outputElement, page, () => props.task.output_tail], ([el, currentPage], [, previousPage]) => {
  if (!el) return;
  if (currentPage && currentPage !== previousPage) el.scrollTop = 0;
  else if (!currentPage && atBottom) el.scrollTop = el.scrollHeight;
}, { flush: "post" });

async function readOutput(offset: number) {
  logRequest?.abort();
  const request = new AbortController();
  logRequest = request;
  reading.value = true;
  logError.value = false;
  try {
    const result = await api.shellTaskOutput(props.sessionId, props.task.task_id, offset, 65536, request.signal);
    if (request.signal.aborted) return;
    if (result.task_id !== props.task.task_id || result.offset !== offset) throw new Error("Unexpected command output");
    page.value = result;
  } catch {
    if (!request.signal.aborted) logError.value = true;
  } finally {
    if (!request.signal.aborted) reading.value = false;
  }
}

async function stop() {
  if (!shellJobActive(props.task.status) || stopping.value) return;
  stopping.value = true;
  stopError.value = false;
  try {
    const { task } = await api.stopShellTask(props.sessionId, props.task.task_id);
    if (lifetime.signal.aborted) return;
    if (!validShellJobRecord(task) || !task.background || task.task_id !== props.task.task_id) throw new Error("Unexpected command status");
    emit("updated", task);
  } catch {
    if (!lifetime.signal.aborted) stopError.value = true;
  } finally {
    if (!lifetime.signal.aborted) stopping.value = false;
  }
}

onScopeDispose(() => { lifetime.abort(); logRequest?.abort(); });
</script>

<template>
  <div class="bash-detail">
    <pre class="command"><span aria-hidden="true">$ </span>{{ task.command }}</pre>
    <div class="bash-meta">
      <span>{{ t('backgroundShell.state_' + task.status) }}</span>
      <span v-if="task.exit_code !== undefined && task.exit_code >= 0">{{ t('tasks.exitCode', { code: task.exit_code }) }}</span>
      <LinkButton v-if="shellJobActive(task.status)" :disabled="stopping" @click="stop">
        {{ t(stopping ? 'backgroundShell.stopping' : 'backgroundShell.stop') }}
      </LinkButton>
    </div>
    <p v-if="stopError" role="alert" class="issue">{{ t('backgroundShell.stopFailed') }}</p>
    <p v-if="task.error || task.persistence_error" class="issue">{{ task.error || task.persistence_error }}</p>
    <pre v-if="page?.output || (!page && task.output_tail)" ref="outputElement" class="output" tabindex="0" :aria-label="t('backgroundShell.output')" @scroll="noteScroll">{{ page ? page.output : task.output_tail }}</pre>
    <p v-else class="empty-output">{{ t('backgroundShell.noOutput') }}</p>
    <div v-if="page || task.output_truncated" class="log-actions">
      <template v-if="page">
        <small>{{ t('backgroundShell.logRange', { start: page.offset, end: page.next_offset, total: page.total_bytes }) }}</small>
        <LinkButton v-if="page.next_offset < page.total_bytes" :disabled="reading" @click="readOutput(page.next_offset)">{{ t('backgroundShell.nextPage') }}</LinkButton>
        <LinkButton @click="followTail">{{ t('backgroundShell.followTail') }}</LinkButton>
      </template>
      <LinkButton v-else :disabled="reading" @click="readOutput(0)">{{ t('backgroundShell.readLog') }}</LinkButton>
    </div>
    <p v-if="logError" role="alert" class="issue">{{ t('backgroundShell.outputFailed') }}</p>
  </div>
</template>

<style scoped>
.bash-detail { min-width: 0; padding: 4px 12px 12px; color: var(--el-text-color-primary); }
.command, .output {
  margin: 0; max-height: 18rem; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere;
  font-family: var(--pg-mono); font-size: var(--pg-font-code); line-height: 1.6;
}
.command span, .bash-meta, .empty-output, .log-actions { color: var(--el-text-color-secondary); }
.output { padding: 9px 12px; background: var(--el-bg-color); border-radius: var(--pg-radius-control); }
.bash-meta, .log-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 4px 12px; font-size: var(--pg-font-note); }
.bash-meta { margin: 4px 0 8px; }
.bash-meta :deep(button) { margin-inline-start: auto; }
.empty-output, .issue { margin: 0; font-size: var(--pg-font-aux); line-height: 1.5; }
.log-actions, .issue { margin-top: 8px; }
.issue { overflow-wrap: anywhere; color: var(--pg-danger-text); }
</style>

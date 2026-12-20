<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { useI18n } from "vue-i18n";
import CodeBlock from "../CodeBlock.vue";
import { formatDuration } from "@/agent/timeline";
import { bashDispatchStatus, dispatchStatusLabel } from "@/agent/shellTasks";
import { computed } from "vue";
import type { BashDetails, ToolResult } from "@/api/types";

const props = defineProps<{
  result: ToolResult;
  details: BashDetails;
  /** The step's row above already says how it ended — "失败 · 退出码 2" (board 17) — so the code is not said again here. */
  rowSaysCode?: boolean;
}>();

const { t } = useI18n();
// A command that ran and exited 0 has nothing to add above its output: the
// row already carries how long it took (board 02). The line is for what the
// row does not say — a failing code, a timeout, another directory, a cut-off
// output, a command still in the background. That it ran inside the boundary
// is said with a failure, where it changes what the failure means.
const plainSuccess = computed(() => props.details.exit_code === 0 && !props.details.background && !props.details.workdir &&
  !props.details.timed_out && !props.details.truncated);
const backgroundPending = computed(() => bashDispatchStatus(props.details));
const exited = computed(() => !backgroundPending.value && typeof props.details.exit_code === "number");
const duration = computed(() => typeof props.details.duration_ms === "number" && !backgroundPending.value
  ? formatDuration(props.details.duration_ms) : "");
// With the code said on the row, a failed command that has nothing else to
// report — no duration worth a word, no other directory, no cut-off — has no line.
const lineHasWords = computed(() => !plainSuccess.value && (!exited.value || !props.rowSaysCode || !!duration.value || !!props.details.workdir ||
  !!props.details.timed_out || !!props.details.sandboxed || !!props.details.truncated));
</script>

<template>
  <div class="bash">
    <div v-if="lineHasWords" class="meta">
      <span v-if="backgroundPending" class="background-status">{{ t(dispatchStatusLabel(backgroundPending)) }}</span>
      <template v-else-if="exited"><span v-if="!rowSaysCode" class="code" :class="{ bad: details.exit_code !== 0 }">{{ t("toolCall.exitCode", { code: details.exit_code }) }}</span></template>
      <span v-else-if="details.status" :class="{ bad: details.status !== 'completed' }">{{ t(`backgroundShell.state_${details.status}`) }}</span>
      <span v-if="duration">{{ duration }}</span>
      <!-- Only present when the command ran somewhere other than the session's own
           directory. Worth a line of its own: reading an exit code without knowing
           which directory produced it is the confusion the tool's description exists
           to prevent, and the same output can be right in one tree and wrong in
           another. -->
      <span v-if="details.workdir" class="where" v-tip="details.workdir">
        {{ t("bashResult.inDirectory", { dir: details.workdir }) }}
      </span>
      <span v-if="details.timed_out" class="bad">{{ t("bashResult.timedOut") }}</span>
      <!-- Facts of the run, not decoration: confinement changes what a failure
           means (a "permission denied" from a sandboxed command is the boundary
           working, not the tool breaking). -->
      <span v-if="details.sandboxed" class="sandboxed">{{ t("bashResult.sandboxed") }}</span>
      <span v-if="details.truncated" class="warn" v-tip="details.full_output_path">
        {{ details.full_output_path ? t("bashResult.truncated", { path: details.full_output_path }) : t("backgroundShell.tailHint") }}
      </span>
    </div>
    <!-- No lang: command output is not code, and highlighting a stack trace's
         keywords is noise. -->
    <CodeBlock :code="result.text || t('bashResult.noOutput')" terminal />
  </div>
</template>

<style scoped lang="scss">
.meta {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: var(--pg-font-note);
  color: var(--el-text-color-secondary);
  margin-bottom: 6px;
  flex-wrap: wrap;
}

.background-status { color: var(--pg-accent-text); }

.code {
  font-family: ui-monospace, monospace;
  color: var(--pg-success-text);
}

/* Clipped from the left: the tail of a path is the part that identifies it. */
.where {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  direction: rtl;
  text-align: left;
  font-family: ui-monospace, monospace;
}

.bad {
  color: var(--pg-danger-text);
}

.sandboxed {
  color: var(--el-color-info);
  border: 1px solid var(--el-border-color);
  border-radius: 3px;
  padding: 0 4px;
  font-size: var(--pg-font-note);
}

.warn {
  color: var(--pg-warning-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>

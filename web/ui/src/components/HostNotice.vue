<script setup lang="ts">
import { computed, inject, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { hostNoticeLines, taskViewer } from "@/agent/hostNotices";
import { openTaskCommandsKey } from "@/agent/taskCommands";

/**
 * A note the host wrote into the conversation for the model, as one line for
 * the person: "后台命令跑完了 · sleep 40 && echo done · 退出码 0".
 *
 * The note itself — twenty lines of instructions to the model, a task id, the
 * host's absolute path — is what the model was sent and stays what it was
 * sent; here it is only behind "技术详情", never in what is seen by default.
 */
const props = defineProps<{
  /** The whole user-role message, envelope and all. */
  text: string;
}>();
const { t, locale } = useI18n();
const lines = computed(() => {
  void locale.value; // the words follow the language
  return hostNoticeLines(props.text);
});
const base = `host-notice-${useId()}`;
// "查看": the command in the task panel, its row open and focused there.
const { can: canView, view } = taskViewer(inject(openTaskCommandsKey, null));
const opened = ref(new Set<number>());
function toggle(index: number) {
  const next = new Set(opened.value);
  if (next.has(index)) next.delete(index);
  else next.add(index);
  opened.value = next;
}
</script>

<template>
  <div v-for="(line, index) in lines" :key="index" class="host-notice" :class="{ failed: line.failed }" data-testid="host-notice" :data-notice-kind="line.kind">
    <div class="host-notice-row">
      <span class="host-notice-what">{{ line.what }}</span>
      <template v-if="line.target">
        <span class="host-notice-dot" aria-hidden="true">·</span>
        <code v-if="line.code" class="host-notice-target">{{ line.target }}</code>
        <span v-else class="host-notice-target">{{ line.target }}</span>
      </template>
      <template v-if="line.meta">
        <span class="host-notice-dot" aria-hidden="true">·</span>
        <span class="host-notice-meta">{{ line.meta }}</span>
      </template>
      <button v-if="line.taskId && canView" type="button" class="host-notice-view" :aria-label="t('hostNotice.viewLabel')" data-testid="host-notice-view" @click="view(line.taskId)">
        {{ t("hostNotice.view") }}
      </button>
      <button type="button" class="host-notice-details" :aria-expanded="opened.has(index)" :aria-controls="`${base}-${index}`" data-testid="host-notice-details" @click="toggle(index)">
        {{ t("runNotice.details") }}<BlockGlyph :name="opened.has(index) ? 'chevron-up' : 'chevron-down'" />
      </button>
    </div>
    <pre v-if="opened.has(index)" :id="`${base}-${index}`" class="host-notice-raw" tabindex="0">{{ line.raw }}</pre>
  </div>
</template>

<style scoped>
/* A quiet line in the work's own lane: nothing about it reads as a message
   someone typed. */
.host-notice { margin: 8px 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.host-notice-row { display: flex; align-items: center; gap: 6px; min-width: 0; }
.host-notice-what { flex: 0 0 auto; color: var(--el-text-color-regular); }
.host-notice.failed .host-notice-what { color: var(--pg-danger-text); }
.host-notice-dot { flex: 0 0 auto; }
/* The command gives way first: what happened and how it ended stay whole. */
.host-notice-target { flex: 0 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
code.host-notice-target { font-family: var(--pg-mono); font-size: var(--pg-font-note); color: var(--el-text-color-regular); }
.host-notice-meta { flex: 0 0 auto; font-variant-numeric: tabular-nums; }
.host-notice-details, .host-notice-view { flex: 0 0 auto; display: inline-flex; align-items: center; gap: 4px; min-height: 24px; margin-left: 6px; padding: 0 2px; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--el-text-color-secondary); font: inherit; cursor: pointer; }
/* "查看" leads somewhere: the link colour, the way the work log's own links read. */
.host-notice-view { color: var(--pg-accent-text); }
.host-notice-view + .host-notice-details { margin-left: 2px; }
.host-notice-details:hover { color: var(--el-text-color-primary); }
.host-notice-view:hover { text-decoration: underline; }
.host-notice-details:focus-visible, .host-notice-view:focus-visible, .host-notice-raw:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.host-notice-details .block-glyph { font-size: 0.75rem; }
.host-notice-raw { margin: 6px 0 0; padding: 8px 10px; max-height: 200px; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-regular); font: var(--pg-font-note) / var(--pg-line-note) var(--pg-mono); white-space: pre-wrap; overflow-wrap: anywhere; }
@media (max-width: 599px) {
  /* A phone: the line may wrap; the details keep a finger's height. */
  .host-notice-row { flex-wrap: wrap; }
  .host-notice-details, .host-notice-view { min-height: 44px; margin-left: 0; }
}
</style>

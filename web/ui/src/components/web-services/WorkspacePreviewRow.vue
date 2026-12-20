<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId } from "vue";
import type { WorkspacePreview } from "@/api/webUnits";
import StatusDot from "./StatusDot.vue";
import { OpenExternal } from "@/components/icons/lineIcons";
import { usePreviewWords } from "./previewWords";

/**
 * The last row of the service bar while the copy's preview is on (ui-details 57): 36 high, a dot, how
 * it is, when it stops by itself, and "打开" on the right, which shows it in its tab. Where its newest
 * change did not start, or it did not start at all, "看原因" shows what its build printed, here.
 */
const props = defineProps<{ preview: WorkspacePreview; since: number; problem?: string }>();
const emit = defineEmits<{ open: [] }>();
const now = ref(Date.now());
const tick = setInterval(() => { now.value = Date.now(); }, 1000);
onBeforeUnmount(() => clearInterval(tick));
const words = usePreviewWords(() => props.preview, () => props.since, () => now.value);
const why = ref(false);
const whyId = `${useId()}-why`;
const tone = computed(() => words.phase.value === "stale" ? "amber" : words.phase.value === "failed" ? "red" : "");
const canOpen = computed(() => !!props.preview.ready || words.phase.value === "building");
</script>

<template>
  <div class="preview-row" :class="tone && `is-${tone}`" data-testid="workspace-preview-row">
    <div class="line">
      <StatusDot :tone="words.dot.value" />
      <span class="what" role="status">{{ words.row.value }}<span v-if="words.rowNote.value" class="note"> · {{ words.rowNote.value }}</span></span>
      <button v-if="(words.phase.value === 'stale' || words.phase.value === 'failed') && words.excerpt.value" type="button" class="link" :aria-expanded="why" :aria-controls="whyId" data-testid="workspace-preview-why" @click="why = !why">{{ words.say(why ? "hideWhy" : "why") }}</button>
      <button v-if="canOpen" type="button" class="link open" data-testid="workspace-preview-open-tab" @click="emit('open')"><OpenExternal class="icon" />{{ words.say("open") }}</button>
    </div>
    <pre v-if="why && words.excerpt.value" :id="whyId" class="why">{{ words.excerpt.value }}</pre>
    <p v-if="problem" class="problem" role="alert">{{ problem }}</p>
  </div>
</template>

<style scoped>
.preview-row { border-top: 1px solid var(--el-border-color-lighter); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.line { display: flex; align-items: center; gap: 8px; min-height: 36px; padding: 0 12px 0 14px; min-width: 0; }
.what { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-primary); }
.note { color: var(--el-text-color-secondary); }
.is-amber .what { color: var(--pg-warning-text); }
.is-red .what { color: var(--pg-danger-text); }
.link { flex: none; display: inline-flex; align-items: center; gap: 4px; padding: 2px 4px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--pg-accent-text); font: inherit; cursor: pointer; }
.link:hover { background: var(--el-fill-color-light); }
.link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.icon { width: 14px; height: 14px; }
.is-amber .link:not(.open) { color: var(--pg-warning-text); }
.is-red .link:not(.open) { color: var(--pg-danger-text); }
.why { margin: 0 12px 10px; padding: 8px 10px; max-height: 12em; overflow: auto; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: 1.55; white-space: pre-wrap; overflow-wrap: anywhere; }
.problem { margin: 0 12px 8px; color: var(--pg-danger-text); overflow-wrap: anywhere; }
</style>

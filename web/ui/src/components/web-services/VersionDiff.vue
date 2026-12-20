<script setup lang="ts">
import { computed, onBeforeUnmount, ref, useId, watch } from "vue";
import { parseUnifiedPatch } from "@/agent/displayDiff";
import { failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type FileStatus, type UnitDiff } from "@/api/webUnits";
import ChangeDiff from "@/components/ChangeDiff.vue";
import { ChevronRight } from "@/components/icons/lineIcons";
import { shortPath } from "./model";
import { useServiceWords } from "./useServiceWords";

/**
 * One file two versions do not agree on: a row that opens to what is
 * different (ui-details 25). The difference is asked for when the row is
 * opened, or at once where there are few of them, for the counts at its end.
 */
const props = defineProps<{ unitId: string; version: number; base?: number; path: string; status: FileStatus; eager?: boolean; startOpen?: boolean }>();
const { say } = useServiceWords();
const uid = useId();
const open = ref(!!props.startOpen), diff = ref<UnitDiff | null>(null), error = ref("");
let controller: AbortController | undefined, asked = false;
async function load() {
  if (asked) return;
  asked = true; error.value = "";
  const abort = new AbortController(); controller = abort;
  try { diff.value = await webUnitsApi.diff(props.unitId, props.version, props.base, props.path, abort.signal); }
  catch (cause) { if (!abort.signal.aborted) { error.value = failureText(cause); asked = false; } }
}
watch(open, now => { if (now) void load(); }, { immediate: true });
if (props.eager) void load();
onBeforeUnmount(() => controller?.abort());
const lines = computed(() => diff.value?.patch ? parseUnifiedPatch(diff.value.patch) : []);
</script>

<template>
  <div class="version-diff" :class="{ open }">
    <button type="button" class="file" :aria-expanded="open" :aria-controls="`${uid}-diff`" @click="open = !open">
      <ChevronRight class="chev" :class="{ open }" aria-hidden="true" />
      <span class="path">{{ shortPath(path, 40) }}</span>
      <span class="status">{{ say(`versions.${status}`) }}</span>
      <span v-if="diff && diff.patch" class="counts"><span class="plus">+{{ diff.added ?? 0 }}</span> <span class="minus">−{{ diff.removed ?? 0 }}</span></span>
    </button>
    <div v-if="open" :id="`${uid}-diff`" class="diff">
      <p v-if="error" class="note error" role="alert">{{ error }}</p>
      <p v-else-if="!diff" class="note" role="status">{{ say('loading') }}</p>
      <p v-else-if="diff.binary" class="note">{{ say('versions.binary') }}</p>
      <p v-else-if="diff.too_big" class="note">{{ say('versions.tooBig') }}</p>
      <p v-else-if="!lines.length" class="note">{{ say('versions.modeOnly') }}</p>
      <ChangeDiff v-else :lines="lines" :path="path" :label="say('versions.diffOf', { path })" />
    </div>
  </div>
</template>

<style scoped>
.version-diff { min-width: 0; border-bottom: 1px solid var(--el-border-color-extra-light); }
.version-diff:last-of-type { border-bottom: 0; }
.version-diff.open { border-bottom: 0; }
.file { display: flex; align-items: center; gap: 8px; width: 100%; min-height: 36px; padding: 0; border: 0; background: none; color: var(--el-text-color-primary); font: inherit; text-align: left; cursor: pointer; }
.file:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; border-radius: var(--pg-radius-tag); }
.chev { flex: none; width: 14px; height: 14px; color: var(--el-text-color-secondary); transition: transform var(--pg-dur-fast) var(--pg-ease); }
.chev.open { transform: rotate(90deg); }
.path { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.status { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.counts { flex: none; min-width: 56px; text-align: right; font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
.plus { color: var(--pg-success-text); }
.minus { color: var(--pg-danger-text); }
.diff { margin-bottom: 8px; overflow: hidden; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-control); }
.note { margin: 0; padding: 10px 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.note.error { color: var(--pg-danger-text); }
</style>

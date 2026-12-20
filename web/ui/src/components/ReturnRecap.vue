<script setup lang="ts">
import { ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import PgIconButton from "./base/PgIconButton.vue";
import { api } from "@/api/client";
import type { Recap } from "@/api/types";

/**
 * Coming back to a conversation that went on without you: one line above
 * the composer, what it did and where it stopped (parity 1.6; the line is
 * written by core-context's web/recap.go after a run nobody was watching).
 *
 *   ◷ 你不在时  看了工作区：5 个目录、23 个文件，入口在 src/main.py；没有改动。  ×
 *
 * Shown once: the page tells the server it was read as soon as it is shown
 * (recap_seen), so a reload or another tab does not show it again, and keeps
 * its own copy until the person closes it, a run starts, or they go to
 * another conversation. A server without recaps never sends one.
 */
const props = defineProps<{
  /** The conversation's recap, as the stream holds it: gone once read or once a run starts. */
  recap: Recap | null;
  sessionId: string | null;
  /** A run is going: the line said where things stood before it. */
  busy: boolean;
}>();
/** Closed by its ×; `focused` says focus was on it, so it has to go somewhere (AgentComposer: the composer). */
const emit = defineEmits<{ closed: [focused: boolean] }>();
const { t } = useI18n();

const root = ref<HTMLElement | null>(null);
const shown = ref<Recap | null>(null);
let shownFor = "";

watch(() => [props.sessionId, props.recap] as const, ([sid, recap]) => {
  if ((sid ?? "") !== shownFor) { shown.value = null; shownFor = sid ?? ""; }
  if (!sid || !recap?.text || shown.value || props.busy) return;
  shown.value = recap;
  // Read: taken back here and on every other page. Nothing to do if the
  // server does not know the action or another tab said so first.
  void api.recapSeen(sid).catch(() => {});
}, { immediate: true });
watch(() => props.busy, (running) => { if (running) shown.value = null; });

// The × goes with the line, and with it focus, when it was there (a key, or a
// click that focused it): the page puts it back where typing continues.
function close() {
  const focused = typeof document !== "undefined" && !!root.value?.contains(document.activeElement);
  shown.value = null;
  emit("closed", focused);
}
</script>

<template>
  <div v-if="shown" ref="root" class="return-recap" role="status" data-testid="return-recap">
    <BlockGlyph class="return-recap-mark" name="clock" />
    <!-- A real space between the label and the line: without it innerText and a
         screen reader run them together ("While you were awayLooked at…"). -->
    <p class="return-recap-text"><span class="return-recap-label">{{ t("returnRecap.label") }}</span> {{ shown.text }}</p>
    <PgIconButton class="return-recap-close" :size="28" :label="t('returnRecap.close')" data-testid="return-recap-close" @click="close">
      <span class="return-recap-x" aria-hidden="true">×</span>
    </PgIconButton>
  </div>
</template>

<style scoped>
/* A quiet line in the stack above the composer: read once, then out of the way. */
.return-recap { display: flex; align-items: flex-start; gap: 8px; padding: 8px 10px 8px 12px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); background: var(--el-fill-color-extra-light); color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.return-recap-mark { flex: none; margin-top: 0.2em; color: var(--el-text-color-secondary); }
.return-recap-text { flex: 1 1 auto; min-width: 0; margin: 0; overflow-wrap: anywhere; }
.return-recap-label { margin-right: 4px; color: var(--el-text-color-secondary); }
.return-recap-close { flex: none; margin: -4px -6px -4px 0; }
.return-recap-x { font-size: 1.125rem; line-height: 1; }
</style>

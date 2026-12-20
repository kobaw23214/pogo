<script setup lang="ts">
import { useI18n } from "vue-i18n";
import BlockFrame from "./BlockFrame.vue";

/**
 * A content block that is still being written (board 14): the frame it will
 * have, its name, "正在生成", and grey bars where the content will be — a fixed
 * height, so the text below does not jump, until the block is replaced in
 * place once the answer is complete. Its source is not shown meanwhile: half
 * a chart's JSON tells the reader nothing.
 *
 * A block that waits for something else — written again by a model after a
 * format error (BlockRepair.vue) — keeps the same look, says what it waits
 * for in the status slot, and may offer an action and show its source below
 * the bars.
 */
defineProps<{ label: string }>();
const { t } = useI18n();
</script>

<template>
  <BlockFrame class="block-placeholder" :label="label" :aria-busy="true">
    <template #status><slot name="status"><span class="state">{{ t("contentBlock.generating") }}</span></slot></template>
    <template v-if="$slots.actions" #actions><slot name="actions" /></template>
    <div class="bars" aria-hidden="true">
      <div v-for="row in 3" :key="row" class="row"><i /><i /><i /></div>
    </div>
    <slot />
  </BlockFrame>
</template>

<style scoped>
/* Eight after the name: the head's own gap. */
.state { margin-right: auto; }
/* Three rows of bars, as the board draws them: 12 high, a 96 one a step
   darker, one that takes the room, and a 120 one — 16 between bars, 14
   between rows and around them. */
.bars { display: grid; gap: 14px; padding: 14px; }
.row { display: grid; grid-template-columns: 96px minmax(0, 1fr) 120px; gap: 16px; }
.row i { height: 12px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); }
.row i:first-child { background: var(--el-fill-color); }
@media (max-width: 480px) { .row { grid-template-columns: 64px minmax(0, 1fr) 72px; } }
</style>

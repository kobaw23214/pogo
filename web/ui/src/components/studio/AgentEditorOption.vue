<script setup lang="ts">
import { useId } from "vue";

/**
 * One of the editor's optional settings (ui-details 37): a row 52 high that
 * says what the setting is and what it is now, and opens in place.
 *
 *   Model            demo-model                            Change
 *
 * The whole row is the button, so there is one stop per setting for a
 * keyboard and the value is read out with the name. The panel stays mounted
 * while closed: what is inside may be working (a skill check in flight), and
 * what was typed there is still there when it opens again.
 */
defineProps<{
  title: string;
  /** What the setting is now, in a few words. */
  value: string;
  open: boolean;
  /** The word at the right: "Change" while closed, "Close" while open. */
  action: string;
  /** Paints the value red (something must be fixed) or dim (still loading). */
  tone?: "bad" | "muted";
}>();
const emit = defineEmits<{ toggle: [] }>();
const id = useId();
</script>

<template>
  <div class="option" :class="{ open }">
    <button type="button" class="option-row" :aria-expanded="open" :aria-controls="`${id}-panel`" @click="emit('toggle')">
      <span class="option-title">{{ title }}</span>
      <span class="option-value" :class="tone">{{ value }}</span>
      <span class="option-action">{{ action }}</span>
    </button>
    <div v-show="open" :id="`${id}-panel`" class="option-panel" role="group" :aria-label="title">
      <slot />
    </div>
  </div>
</template>

<style scoped>
/* Board 37: every row is 52 with its divider counted in. */
.option + .option { border-top: 1px solid var(--el-border-color-extra-light); }
.option + .option > .option-row { min-height: 51px; }
.option-row {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-height: 52px;
  padding: 0 14px;
  border: 0;
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}
.option-row:hover { background: var(--el-fill-color-lighter); transition-duration: 0s; }
.option-row:focus-visible { outline-offset: -2px; }
.option-title { flex: none; width: 88px; font-weight: 500; }
.option-value {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.option-value.bad { color: var(--pg-danger-text); }
.option-value.muted { color: var(--el-text-color-secondary); }
.option-action { flex: none; padding: 4px 6px; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); text-decoration: underline; text-underline-offset: 3px; }
.option.open > .option-row { background: var(--el-fill-color-lighter); }
.option-panel { padding: 16px 14px; border-top: 1px solid var(--el-border-color-extra-light); }
@media (max-width: 560px) {
  .option-row { gap: 10px; padding: 0 12px; }
  .option-title { width: auto; max-width: 40%; }
}
</style>

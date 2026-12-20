<script setup lang="ts">
import { Search } from "@/components/icons/lineIcons";
/**
 * The search field of a Studio toolbar (ui-details 36): 260 by 32, a lens and
 * one short line of placeholder. Focus is the field's own border and glow
 * (ui-details 27), not the outline ring — the caret already says where typing
 * goes.
 */
defineProps<{
  placeholder: string;
  /** The field's accessible name, when the placeholder is not enough of one. */
  label?: string;
}>();
const model = defineModel<string>({ required: true });
</script>

<template>
  <label class="studio-search">
    <Search class="studio-search__icon" />
    <input v-model="model" type="search" :placeholder="placeholder" :aria-label="label || placeholder" />
  </label>
</template>

<style scoped>
.studio-search {
  flex: 0 1 260px;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 140px;
  height: 2rem; /* in rem, like the words typed in it (ui-details 46) */
  padding: 0 10px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  transition:
    border-color var(--pg-dur-fast) var(--pg-ease),
    box-shadow var(--pg-dur-fast) var(--pg-ease);
}

.studio-search:focus-within {
  border-color: var(--el-border-color-hover);
  box-shadow: var(--pg-ring);
}

.studio-search__icon {
  flex: none;
  width: 16px;
  height: 16px;
  fill: none;
  stroke: var(--el-text-color-secondary);
  stroke-width: 1.5px;
  stroke-linecap: round;
  stroke-linejoin: round;
}

/* The family's line: 1.5 pixels at any size (styles/_icons.scss). */
.studio-search__icon :is(path, circle) {
  vector-effect: non-scaling-stroke;
}

.studio-search input {
  flex: 1 1 auto;
  min-width: 0;
  height: 100%;
  padding: 0;
  border: 0;
  outline: 0;
  background: none;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
}

.studio-search input::placeholder {
  color: var(--el-text-color-placeholder);
}

/* The browser's own clear button, in the skin's ink rather than its blue. */
.studio-search input::-webkit-search-cancel-button {
  -webkit-appearance: none;
  appearance: none;
}
</style>

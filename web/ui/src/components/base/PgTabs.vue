<script setup lang="ts" generic="T extends string">
import { ref, useId } from "vue";
import { rovingIndex, rovingMove } from "./roving";

/**
 * Tabs, underlined (ui-details 36): they switch between the parts of one
 * page. The current tab is ink with a 2px underline — no fill, no accent.
 * (A side panel's narrow top bar uses the small pills of ui-details 25, and
 * narrowing a list is PgSegmented; this is neither.)
 *
 * To a keyboard it is one stop: Tab reaches the current tab, the left and
 * right arrows move to the next one and show it at once, Home and End jump.
 *
 * The panel belongs to the page. To tie the two together for a screen reader,
 * give the tabs an `id` and mark the panel with the ids they derive from it:
 *
 *   <PgTabs id="skills" v-model="tab" :tabs="tabs" :label="t('views')" />
 *   <div role="tabpanel" id="skills-panel-library" aria-labelledby="skills-tab-library">
 */
export interface PgTab<V extends string = string> {
  value: V;
  label: string;
  /** A count after the label, in the secondary colour. */
  count?: number | string;
  disabled?: boolean;
}

const props = defineProps<{
  tabs: readonly PgTab<T>[];
  /** What the tabs switch — "Skill views". Read out, not shown. */
  label: string;
  /** Prefix for the tab and panel ids. Generated when left out. */
  id?: string;
}>();

const model = defineModel<T>({ required: true });
const root = ref<HTMLElement | null>(null);
const generated = useId();
const base = () => props.id ?? generated;

const enabled = (index: number) => !props.tabs[index]?.disabled;

function tabStop(): number {
  const current = props.tabs.findIndex((tab) => tab.value === model.value && !tab.disabled);
  return current >= 0 ? current : props.tabs.findIndex((tab) => !tab.disabled);
}

function onKey(event: KeyboardEvent) {
  const move = rovingMove(event.key, "horizontal");
  if (!move) return;
  event.preventDefault();
  const buttons = Array.from(root.value?.querySelectorAll<HTMLElement>("[role='tab']") ?? []);
  const current = buttons.indexOf(document.activeElement as HTMLElement);
  const next = rovingIndex(props.tabs.length, current >= 0 ? current : tabStop(), move, enabled);
  const tab = props.tabs[next];
  if (!tab || tab.disabled) return;
  model.value = tab.value;
  buttons[next]?.focus();
}
</script>

<template>
  <div ref="root" class="pg-tabs" role="tablist" :aria-label="label" @keydown="onKey">
    <button
      v-for="(tab, index) in tabs"
      :id="`${base()}-tab-${tab.value}`"
      :key="tab.value"
      type="button"
      role="tab"
      class="pg-tabs__tab"
      :class="{ 'is-on': tab.value === model }"
      :aria-selected="tab.value === model"
      :aria-controls="`${base()}-panel-${tab.value}`"
      :tabindex="index === tabStop() ? 0 : -1"
      :disabled="tab.disabled"
      @click="model = tab.value"
    >
      <span class="pg-tabs__label" :data-bold="tab.label">{{ tab.label }}</span>
      <span v-if="tab.count !== undefined" class="pg-tabs__count">{{ tab.count }}</span>
    </button>
  </div>
</template>

<style scoped>
.pg-tabs {
  display: flex;
  align-items: stretch;
  gap: 20px;
  height: 36px;
  border-bottom: 1px solid var(--el-border-color-lighter);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  overflow-x: auto;
  scrollbar-width: none;
}

.pg-tabs::-webkit-scrollbar {
  display: none;
}

.pg-tabs__tab {
  position: relative;
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--pg-dur-fast) var(--pg-ease);
}

.pg-tabs__tab:hover {
  color: var(--el-text-color-primary);
  transition-duration: 0s;
}

.pg-tabs__tab.is-on {
  color: var(--el-text-color-primary);
}

/* The underline is the tab list's own bottom line, thickened under the
   current tab. */
.pg-tabs__tab::after {
  content: "";
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: 2px;
  background: transparent;
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}

.pg-tabs__tab.is-on::after {
  background: var(--el-text-color-primary);
}

/* The current tab is a weight heavier. The label keeps the width of its bold
   form at all times, so choosing a tab does not nudge the ones after it. */
.pg-tabs__label {
  display: inline-grid;
}

.pg-tabs__label::after {
  content: attr(data-bold);
  grid-area: 1 / 1;
  height: 0;
  overflow: hidden;
  font-weight: 500;
  visibility: hidden;
}

.pg-tabs__tab.is-on .pg-tabs__label {
  font-weight: 500;
}

.pg-tabs__count {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.pg-tabs__tab:disabled {
  color: var(--el-text-color-disabled);
  cursor: default;
}

/* The list scrolls sideways when it must, so it clips: the ring goes inside. */
.pg-tabs__tab:focus-visible {
  outline-offset: -2px;
  border-radius: var(--pg-radius-tag);
}
</style>

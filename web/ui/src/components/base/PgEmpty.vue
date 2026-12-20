<script setup lang="ts">
import type { Component } from "vue";

/**
 * An empty place: a panel with nothing in it yet, a list that found nothing, a
 * place that could not be loaded. What would be here, said once, where the
 * first row would be — and the one thing to do about it.
 *
 *   <PgEmpty :icon="Lightning" title="还没有快捷方式" body="把常用的指令…存在这里">
 *     <template #action><PgButton @click="add">新建快捷方式</PgButton></template>
 *   </PgEmpty>
 *
 * The right side's panels each drew this their own way — at the top left with
 * a mark, a title, a sentence and a button; centred with a mark and one
 * sentence; a title and a sentence with no mark; one small sentence in the
 * corner — so the same thing looked like four different things. This is the
 * one drawing, the files panel's and the task centre's (ui-details 40, 41): no
 * frame of its own, 16 from the panel's left edge, a 32px mark of what the
 * place holds, the title 10 under it, the sentence 4 under that, the action
 * 12 under that. Every part is optional but one of the title and the sentence.
 *
 * The title is a heading: it names the place for someone moving through the
 * page by headings, and the files and tasks panels wrote it as one. `level`
 * is its level in the page it is on: 2 under a panel with no heading of its
 * own, 3 under one that has ("后台任务").
 *
 * `tone="danger"`: the place could not be loaded; the mark is the warning and
 * takes the danger colours. The caller sets role="alert" (or "status") and any
 * test id on it: attributes fall through to the root.
 */
withDefaults(defineProps<{
  /** What this place holds, or the warning when it failed. */
  icon?: Component;
  title?: string;
  /** The title's heading level. */
  level?: 2 | 3 | 4;
  /** The sentence. The default slot replaces it, for one with a link in it. */
  body?: string;
  tone?: "plain" | "danger";
  /** Inside a body that already keeps its 16 from the panel's edge: no padding of its own. */
  flush?: boolean;
}>(), { level: 2 });
</script>

<template>
  <div class="pg-empty" :class="{ 'pg-empty--flush': flush }">
    <span v-if="icon" class="pg-empty__mark" :class="{ 'pg-empty__mark--danger': tone === 'danger' }" aria-hidden="true"><component :is="icon" /></span>
    <component :is="`h${level}`" v-if="title" class="pg-empty__title">{{ title }}</component>
    <p v-if="body || $slots.default" class="pg-empty__body"><slot>{{ body }}</slot></p>
    <div v-if="$slots.action" class="pg-empty__action"><slot name="action" /></div>
  </div>
</template>

<style scoped>
.pg-empty {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  padding: 12px 16px 16px;
}
.pg-empty--flush {
  padding: 0;
}
.pg-empty__mark {
  display: flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: 32px;
  height: 32px;
  margin-bottom: 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
}
.pg-empty__mark :deep(svg) {
  width: 16px;
  height: 16px;
}
.pg-empty__mark--danger {
  background: var(--el-color-danger-light-9);
  color: var(--pg-danger-text);
}
.pg-empty__title {
  margin: 0;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  font-weight: 600;
}
.pg-empty__body {
  margin: 0;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.pg-empty__title + .pg-empty__body {
  margin-top: 4px;
}
.pg-empty__action {
  margin-top: 12px;
}
</style>

<script setup lang="ts">
/**
 * The toolbar under a Studio page's head (ui-details 36): 48 high, a hairline
 * above and below. Finding and narrowing on the left — a StudioSearch, a
 * PgSegmented filter — and, in #end, how the list is shown.
 *
 * `flush` drops the line above, for a toolbar that sits under a row of tabs,
 * which already ends in a line.
 */
defineProps<{ flush?: boolean }>();
</script>

<template>
  <div class="studio-toolbar" :class="{ 'is-flush': flush }">
    <slot />
    <span class="studio-toolbar__space" />
    <slot name="end" />
  </div>
</template>

<style scoped>
.studio-toolbar {
  flex: none;
  display: flex;
  align-items: center;
  gap: 12px;
  min-height: 48px;
  padding: 0 24px;
  border-top: 1px solid var(--el-border-color-extra-light);
  border-bottom: 1px solid var(--el-border-color-extra-light);
  background: var(--el-bg-color);
}

.studio-toolbar.is-flush {
  border-top: 0;
}

.studio-toolbar__space {
  flex: 1 1 0;
}

/* Narrow: the controls wrap onto a second line rather than run off the edge. */
@media (max-width: 860px) {
  .studio-toolbar {
    flex-wrap: wrap;
    row-gap: 8px;
    padding: 8px 16px;
  }
}
</style>

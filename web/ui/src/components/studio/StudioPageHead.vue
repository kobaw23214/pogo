<script setup lang="ts">
/**
 * The head of every Studio page (ui-details 36): one row, 64 high. The title,
 * then a count or one sentence in the secondary colour, and at the right at
 * most one solid button — the page's primary action.
 *
 * A page fills in the title, the note and the action; it does not draw a
 * header of its own. Statistics, a second sentence and a row of buttons are
 * what this replaced.
 *
 *   #leading  before the title: the navigation toggle on a narrow screen
 *   #actions  the right end: one PgButton variant="solid", or the
 *             unsaved-changes controls of a configuration page
 */
defineProps<{
  title: string;
  /** A count ("2") or one sentence. Cut with an ellipsis when it runs out of room. */
  note?: string;
}>();
</script>

<template>
  <header class="studio-head">
    <slot name="leading" />
    <h1 class="studio-head__title">{{ title }}</h1>
    <p v-if="note" class="studio-head__note">{{ note }}</p>
    <span class="studio-head__space" />
    <div v-if="$slots.actions" class="studio-head__actions"><slot name="actions" /></div>
  </header>
</template>

<style scoped>
.studio-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 10px;
  min-height: 64px;
  padding: 0 24px;
  background: var(--el-bg-color);
}

.studio-head__title {
  flex: none;
  max-width: 60%;
  margin: 0;
  overflow: hidden;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-title);
  font-weight: 600;
  line-height: var(--pg-line-title);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.studio-head__note {
  flex: 0 1 auto;
  min-width: 0;
  margin: 0;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.studio-head__space {
  flex: 1 1 0;
}

.studio-head__actions {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
}

@media (max-width: 860px) {
  .studio-head {
    padding: 0 16px;
  }
}
</style>

<script setup lang="ts">
import { useId } from "vue";

/** One block of the Web services settings page (ui-details 55): a name, a line
 *  on what it is, and what it holds. What is done to all of it (62: export,
 *  import, clean) is beside the name; at phone width it is a row under it,
 *  where Tab reaches it in the same order. */
defineProps<{ title: string; hint?: string; /** 4 inside a group of cards with a heading of its own. */ level?: 3 | 4 }>();
const titleId = useId();
</script>

<template>
  <section class="ws-card" :aria-labelledby="titleId">
    <header class="ws-card__head" :class="{ 'has-actions': !!$slots.actions }">
      <div class="ws-card__words">
        <component :is="level === 4 ? 'h4' : 'h3'" :id="titleId" class="ws-card__title">{{ title }}</component>
        <p v-if="hint" class="ws-card__hint">{{ hint }}</p>
      </div>
      <div v-if="$slots.actions" class="ws-card__actions"><slot name="actions" /></div>
    </header>
    <slot />
  </section>
</template>

<style scoped>
.ws-card {
  display: flex;
  flex-direction: column;
  min-width: 0;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}

.ws-card__head {
  padding: 14px 16px 10px;
}

.ws-card__head.has-actions {
  display: flex;
  align-items: flex-start;
  gap: 8px 16px;
}

.ws-card__words {
  flex: 1 1 auto;
  min-width: 0;
}

.ws-card__title {
  margin: 0;
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}

.ws-card__hint {
  margin: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.ws-card__actions {
  flex: none;
  display: flex;
  gap: 8px;
}

/* 62 at phone width: the three of them in a row, a third each. */
@media (max-width: 600px) {
  .ws-card__head.has-actions {
    flex-wrap: wrap;
  }

  .ws-card__actions {
    flex: 1 1 100%;
    padding-top: 4px;
  }

  .ws-card__actions > :deep(*) {
    flex: 1 1 0;
    min-width: 0;
  }
}
</style>

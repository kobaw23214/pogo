<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { highlightParts } from "@/agent/slashMenu";
import PgBreathingDot from "@/components/base/PgBreathingDot.vue";

/**
 * One row of the command palette (ui-details 24), and of a list on a page
 * that shows the same things the same way — the Agents page's recent
 * conversations and the ones its search finds:
 *
 *   [icon] name   a sentence that was said in it…      where · its state, or a detail  [end]
 *
 * What was typed is set in bold in the name and in the sentence. A row found
 * by what was said keeps its name short so the sentence has the room.
 *
 * The palette's rows are options of its one field (role and ids are the
 * palette's own); on a page a row is a link, `tag="a"`. `stack` lets the row
 * fold to lines on a narrow page: the name, then the sentence, then where it
 * is and when. The palette is a narrow box of its own and keeps one line.
 *
 *   #icon  the 20-wide mark in front (a line icon, a swatch, an Agent's picture)
 *   #end   after everything: the keys of an action, the arrow of a list
 */
withDefaults(defineProps<{
  tag?: string;
  label: string;
  /** What was typed, marked where it appears in the name and the sentence. */
  query?: string;
  /** What was said in that session that matched. */
  quote?: string;
  /** Where the session is, in a list across them: its Agent's name. */
  where?: string;
  status?: "waiting" | "running";
  /** Shown at the right when there is no state: a time, a place. */
  detail?: string;
  /** The row the arrows are on (the palette); a link's own hover and focus need none. */
  active?: boolean;
  stack?: boolean;
}>(), { tag: "div", query: "" });
const { t } = useI18n();
</script>

<template>
  <component :is="tag" class="pal-row" :class="{ active, stack }">
    <slot name="icon" />
    <span class="pal-label" :class="{ quoted: quote }"><template v-for="(part, i) in highlightParts(label, query)" :key="i"><b v-if="part.match" class="hit">{{ part.text }}</b><template v-else>{{ part.text }}</template></template></span>
    <span v-if="quote" class="pal-quote"><template v-for="(part, i) in highlightParts(quote, query)" :key="i"><b v-if="part.match" class="hit">{{ part.text }}</b><template v-else>{{ part.text }}</template></template></span>
    <span v-if="where || status || detail" class="pal-meta">
      <span v-if="where" class="pal-where">{{ where }}</span>
      <span v-if="where && (status || detail)" class="pal-sep" aria-hidden="true">·</span>
      <span v-if="status === 'waiting'" class="pal-status waiting">{{ t("commandPalette.statusWaiting") }}</span>
      <span v-else-if="status === 'running'" class="pal-status running"><PgBreathingDot :size="6" />{{ t("commandPalette.statusRunning") }}</span>
      <span v-else-if="detail" class="pal-detail">{{ detail }}</span>
    </span>
    <slot name="end" />
  </component>
</template>

<style scoped>
.pal-row {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  min-height: 40px;
  padding: 0 10px;
  border-radius: var(--pg-radius-control);
  color: inherit;
  text-decoration: none;
  cursor: pointer;
}
/* Mixed from the surface the row is on (the palette's box unless the list
   names its own), so it shows on a dark skin too. */
.pal-row.active, a.pal-row:hover { background: color-mix(in srgb, var(--el-text-color-primary) 6%, var(--pal-surface, var(--el-bg-color-overlay))); }
.pal-label { flex: 1; min-width: 0; overflow: hidden; font-size: var(--pg-font-ui); line-height: 1.375rem; text-overflow: ellipsis; white-space: nowrap; }
.pal-label .hit { font-weight: 700; }
/* A session found by what was said in it: its name, then the sentence, which
   takes the room that is left and ends in an ellipsis. */
.pal-label.quoted { flex: 0 1 auto; max-width: 40%; }
.pal-quote { flex: 1; min-width: 0; overflow: hidden; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: 1.25rem; text-overflow: ellipsis; white-space: nowrap; }
.pal-quote .hit { color: var(--el-text-color-primary); font-weight: 600; }
.pal-row.active .pal-quote, a.pal-row:hover .pal-quote { color: var(--el-text-color-regular); }
/* Where and when, at the right: where gives way first, the state never. */
.pal-meta { display: inline-flex; flex: 0 1 auto; align-items: center; gap: 6px; min-width: 0; max-width: 45%; }
.pal-where, .pal-sep { color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: 1.25rem; white-space: nowrap; }
.pal-where { min-width: 0; overflow: hidden; text-overflow: ellipsis; }
.pal-sep { flex: none; }
.pal-status, .pal-detail { flex: none; font-size: var(--pg-font-aux); line-height: 1.25rem; white-space: nowrap; }
.pal-detail { color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; }
/* On the active row's fill the secondary grey drops under 4.5:1 on dark skins. */
.pal-row.active :is(.pal-detail, .pal-where, .pal-sep), a.pal-row:hover :is(.pal-detail, .pal-where, .pal-sep) { color: var(--el-text-color-regular); }
.pal-status { display: inline-flex; align-items: center; gap: 6px; }
.pal-status.waiting { color: var(--el-color-warning-dark-2, var(--el-color-warning)); font-weight: 600; }
.pal-status.running { color: var(--pg-accent-text, var(--el-color-primary)); }

/* On a narrow page: the mark and the name on the first line; the sentence,
   and where and when, each on a line of their own under the name. */
@media (max-width: 720px) {
  .pal-row.stack { display: grid; grid-template-columns: 20px minmax(0, 1fr); column-gap: 10px; align-items: center; padding: 8px 10px; }
  .pal-row.stack > :first-child { grid-row: 1; grid-column: 1; }
  .pal-row.stack .pal-label, .pal-row.stack .pal-quote, .pal-row.stack .pal-meta { grid-column: 2; max-width: none; }
  .pal-row.stack .pal-label.quoted { max-width: none; }
  .pal-row.stack .pal-meta { justify-self: start; }
}
</style>

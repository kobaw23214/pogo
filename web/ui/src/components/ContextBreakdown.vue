<script setup lang="ts">
import { computed, reactive, useId } from "vue";
import { useI18n } from "vue-i18n";
import { ChevronRight } from "@/components/icons/lineIcons";
import { vTip } from "@/components/base/tip";
import { barSentence, formatShare, formatTokens, formatWindow, type BreakdownItem, type BreakdownView, type RowKey, type DeferredKey } from "@/agent/contextBreakdown";

const props = defineProps<{
  view: BreakdownView;
  unknown?: boolean;
  /** Figures are the last idle snapshot while a run owns the conversation. */
  stale?: boolean;
}>();
const emit = defineEmits<{ inspect: [item: BreakdownItem, category: RowKey | DeferredKey, trigger: HTMLElement] }>();
const { t, te, locale } = useI18n();
const uid = useId();
const open = reactive(new Set<string>());
const COLOR: Record<RowKey, string> = {
  messages: "var(--pg-ctx-messages)", systemTools: "var(--pg-ctx-system-tools)",
  mcpTools: "var(--pg-ctx-mcp-tools)", systemPrompt: "var(--pg-ctx-system-prompt)",
  skills: "var(--pg-ctx-skills)", memory: "var(--pg-ctx-memory)",
  memoryRead: "color-mix(in srgb, var(--pg-ctx-memory) 65%, var(--el-text-color-primary))",
  mcpInstructions: "var(--pg-ctx-mcp-instructions)", reserve: "var(--pg-ctx-reserve)",
  free: "var(--el-fill-color)",
};
const approx = computed(() => (props.view.estimated ? "~" : ""));
const barText = computed(() => (locale.value, `${t("contextBreakdown.barLabel")}${t("contextBreakdown.listSeparator")}${barSentence(props.view)}`));
const segments = computed(() => props.view.rows.filter((row) => row.tokens > 0));
function toggle(key: string) {
  if (open.has(key)) open.delete(key);
  else open.add(key);
}
function itemName(item: BreakdownItem, category: RowKey | DeferredKey): string {
  const key = `contextBreakdown.parts.${item.name}`;
  return (category === "systemPrompt" || category === "mcpInstructions") && te(key) ? t(key) : item.name;
}
function countLabel(item: BreakdownItem, category: RowKey | DeferredKey): string {
  return item.count && (category === "mcpTools" || category === "systemTools")
    ? t("contextBreakdown.toolsCount", { n: item.count }, item.count) : "";
}
function statusLabel(item: BreakdownItem, category: RowKey | DeferredKey): string {
  if (item.status === "preference") return t("contextBreakdown.preference");
  if (category === "skills" && item.status === "available") return t("contextBreakdown.available");
  if (category === "skills" && item.status === "declared") return t("contextBreakdown.declared");
  if (category === "skills" && item.status === "loaded") return t("contextBreakdown.loaded");
  if ((category === "skills" || category === "memoryRead") && item.status === "partial") return t("contextBreakdown.partial");
  return "";
}
function inspect(item: BreakdownItem, category: RowKey | DeferredKey, event: MouseEvent) {
  if (item.detailId && event.currentTarget instanceof HTMLElement) emit("inspect", item, category, event.currentTarget);
}
</script>

<template>
  <div class="cb" data-testid="context-breakdown">
    <div class="cb-head">
      <span class="cb-big">{{ unknown ? t("contextBreakdown.usedUnknown") : t("contextBreakdown.used", { pct: Math.round(view.usedPct) }) }}</span>
      <span v-if="!unknown" class="cb-total" data-testid="context-total">{{ approx }}{{ formatTokens(view.used) }} / {{ formatWindow(view.window) }}</span>
    </div>
    <p v-if="stale" class="cb-model" data-testid="context-stale">{{ t("contextBreakdown.stale") }}</p>
    <p v-if="view.modelWindow" class="cb-model" data-testid="context-model-window">{{ t("contextBreakdown.modelWindow", { size: formatWindow(view.modelWindow) }) }}</p>
    <template v-if="!unknown">
      <div class="cb-bar" role="img" :aria-label="barText" data-testid="context-bar">
        <span v-for="segment in segments" :key="segment.key" class="cb-seg" :class="`is-${segment.key}`" :style="{ flexGrow: segment.tokens, backgroundColor: COLOR[segment.key] }" :data-key="segment.key" />
      </div>
      <ul class="cb-rows" data-testid="context-rows">
        <li v-for="row in view.rows" :key="row.key" class="cb-item" :data-key="row.key">
          <button v-if="row.group" type="button" class="cb-row is-group" :aria-expanded="open.has(row.key)" :aria-controls="`${uid}-${row.key}`" :data-testid="`context-group-${row.key}`" @click="toggle(row.key)">
            <span class="cb-dot" :style="{ backgroundColor: COLOR[row.key] }" aria-hidden="true" />
            <span class="cb-name">{{ t(`contextBreakdown.rows.${row.key}`) }}<span class="cb-count">{{ row.group.count }}</span></span>
            <el-icon class="cb-chev" aria-hidden="true"><ChevronRight /></el-icon>
            <span class="cb-num">{{ formatTokens(row.tokens) }}</span>
            <span class="cb-pct">{{ formatShare(row.pct) }}</span>
          </button>
          <div v-else class="cb-row">
            <span class="cb-dot" :class="`is-${row.key}`" :style="{ backgroundColor: COLOR[row.key] }" aria-hidden="true" />
            <span class="cb-name">{{ t(`contextBreakdown.rows.${row.key}`) }}<span v-if="row.key === 'memory' || row.key === 'memoryRead'" class="cb-count">0</span></span>
            <span />
            <span class="cb-num">{{ formatTokens(row.tokens) }}</span>
            <span class="cb-pct">{{ formatShare(row.pct) }}</span>
          </div>
          <p v-if="row.key === 'memory'" class="cb-note">{{ t("contextBreakdown.memoryIndexHint") }}<template v-if="view.memoryPreferences"> {{ t("contextBreakdown.memoryPreferences", { n: view.memoryPreferences }) }}</template><template v-if="view.memoryOmitted"> {{ t("contextBreakdown.memoryLimited", { shown: row.group?.count ?? 0, total: view.memoryTotal ?? 0, omitted: view.memoryOmitted }) }}</template></p>
          <p v-if="row.key === 'memoryRead'" class="cb-note">{{ t(row.group ? "contextBreakdown.memoryReadHint" : "contextBreakdown.memoryReadEmpty") }}</p>
          <ul v-if="row.group && open.has(row.key)" :id="`${uid}-${row.key}`" class="cb-parts">
            <li v-for="item in row.group.items" :key="item.detailId || item.path || item.name">
              <button v-if="item.detailId" type="button" class="cb-part is-detail" v-tip="itemName(item, row.key)" :aria-label="t('contextBreakdown.viewDetail', { name: itemName(item, row.key) })" @click="inspect(item, row.key, $event)">
                <span class="cb-part-name">{{ itemName(item, row.key) }}<span v-if="statusLabel(item, row.key)" class="cb-status">{{ statusLabel(item, row.key) }}</span></span>
                <span class="cb-part-count">{{ countLabel(item, row.key) }}</span>
                <span class="cb-num">{{ formatTokens(item.tokens) }}</span>
                <el-icon class="cb-detail-arrow" aria-hidden="true"><ChevronRight /></el-icon>
              </button>
              <div v-else class="cb-part" v-tip="itemName(item, row.key)">
                <span class="cb-part-name">{{ itemName(item, row.key) }}</span>
                <span class="cb-part-count">{{ countLabel(item, row.key) }}</span>
                <span class="cb-num">{{ formatTokens(item.tokens) }}</span><span />
              </div>
            </li>
          </ul>
        </li>
      </ul>
      <ul v-if="view.deferred.length" class="cb-rows is-deferred" data-testid="context-deferred">
        <li v-for="row in view.deferred" :key="row.key">
          <button v-if="row.items?.length" type="button" class="cb-row is-group" :aria-expanded="open.has(`deferred-${row.key}`)" :aria-controls="`${uid}-deferred-${row.key}`" @click="toggle(`deferred-${row.key}`)">
            <span class="cb-dot is-hollow" aria-hidden="true" />
            <span class="cb-name">{{ t(`contextBreakdown.deferred.${row.key}`) }}</span>
            <el-icon class="cb-chev" aria-hidden="true"><ChevronRight /></el-icon>
            <span class="cb-num">{{ formatTokens(row.tokens) }}</span><span class="cb-pct">—</span>
          </button>
          <div v-else class="cb-row">
            <span class="cb-dot is-hollow" aria-hidden="true" /><span class="cb-name">{{ t(`contextBreakdown.deferred.${row.key}`) }}</span><span />
            <span class="cb-num">{{ formatTokens(row.tokens) }}</span><span class="cb-pct">—</span>
          </div>
          <p class="cb-note">{{ t("contextBreakdown.notCounted") }}</p>
          <ul v-if="row.items?.length && open.has(`deferred-${row.key}`)" :id="`${uid}-deferred-${row.key}`" class="cb-parts">
            <li v-for="item in row.items" :key="item.detailId || item.name">
              <button v-if="item.detailId" type="button" class="cb-part is-detail" v-tip="item.name" :aria-label="t('contextBreakdown.viewDetail', { name: item.name })" @click="inspect(item, row.key, $event)">
                <span class="cb-part-name">{{ item.name }}</span><span class="cb-part-count">{{ countLabel(item, row.key) }}</span><span class="cb-num">{{ formatTokens(item.tokens) }}</span><el-icon class="cb-detail-arrow" aria-hidden="true"><ChevronRight /></el-icon>
              </button>
              <div v-else class="cb-part" v-tip="item.name"><span class="cb-part-name">{{ item.name }}</span><span /><span class="cb-num">{{ formatTokens(item.tokens) }}</span><span /></div>
            </li>
          </ul>
        </li>
      </ul>
    </template>
  </div>
</template>

<style scoped>
.cb {
  display: flex;
  flex-direction: column;
  gap: 8px;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}
.cb-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
}
.cb-big {
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  font-weight: 600;
  line-height: var(--pg-line-ui);
}
.cb-total,
.cb-model {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
}
.cb-model { margin: -6px 0 0; }

/* One bar, a segment a category, two pixels between (the panel's own surface shows through). */
.cb-bar {
  display: flex;
  gap: 2px;
  height: 8px;
  overflow: hidden;
  border-radius: var(--pg-radius-full);
}
.cb-seg {
  flex: 0 1 0;
  min-width: 2px;
}
/* The room kept back for compaction: a neutral with a hatch, so it reads as held, not as a category. */
.cb-seg.is-reserve {
  background-image: repeating-linear-gradient(135deg, transparent 0 3px, var(--el-bg-color-overlay) 3px 4px);
}

.cb-rows {
  display: flex;
  flex-direction: column;
  margin: 0;
  padding: 0;
  list-style: none;
}
.cb-rows.is-deferred {
  padding-top: 6px;
  border-top: 1px solid var(--el-border-color-extra-light);
}
/* Name to the left, the numbers right-aligned in their own columns on every row. */
.cb-row {
  display: grid;
  grid-template-columns: 8px minmax(0, 1fr) 14px 56px 48px;
  align-items: center;
  column-gap: 8px;
  width: 100%;
  min-height: 28px;
  box-sizing: border-box;
  padding: 0 4px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: none;
  color: inherit;
  font: inherit;
  text-align: left;
}
.cb-row.is-group { cursor: pointer; }
.cb-row.is-group:hover { background: var(--el-fill-color-lighter); }
.cb-row.is-group:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: -2px;
}
.cb-dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
}
/* The free room is the track's own fill: an edge so the dot is seen. */
.cb-dot.is-free { box-shadow: inset 0 0 0 1px var(--el-border-color); }
.cb-dot.is-hollow {
  background: transparent;
  box-shadow: inset 0 0 0 1px var(--el-border-color-hover);
}
.cb-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.is-deferred .cb-name { color: var(--el-text-color-secondary); }
.cb-count {
  margin-left: 6px;
  color: var(--el-text-color-secondary);
  font-variant-numeric: tabular-nums;
}
.cb-chev {
  color: var(--el-text-color-secondary);
  font-size: 0.875rem;
  transition: transform var(--pg-dur-fast) var(--pg-ease);
}
.cb-row[aria-expanded="true"] .cb-chev { transform: rotate(90deg); }
.cb-num,
.cb-pct {
  text-align: right;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}
.cb-pct {
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
}

/* A category's parts: a server and its tools, a file, a skill. */
.cb-parts {
  margin: 0 0 4px;
  padding: 0 4px 0 20px;
  list-style: none;
}
.cb-part {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto 48px 14px;
  align-items: center;
  column-gap: 8px;
  width: 100%;
  min-height: 28px;
  box-sizing: border-box;
  padding: 2px 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  font: inherit;
  text-align: left;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}
.cb-part-name {
  min-width: 0;
  overflow: hidden;
  color: var(--el-text-color-regular);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cb-part.is-detail { cursor: pointer; }
.cb-part.is-detail:hover { background: var(--el-fill-color-lighter); }
.cb-part.is-detail:hover .cb-part-name { color: var(--pg-accent-text); }
.cb-part.is-detail:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.cb-detail-arrow { font-size: var(--pg-font-note); color: var(--el-text-color-secondary); }
.cb-status { margin-left: 6px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.cb-note { margin: 0 4px 6px 20px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.5; }

.cb-sr {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
}

/* Forced colours take every fill away: the segments and dots keep theirs, edged, so the bar still says something. */
@media (forced-colors: active) {
  .cb-seg,
  .cb-dot {
    forced-color-adjust: none;
    outline: 1px solid CanvasText;
    outline-offset: -1px;
  }
}
@media (prefers-reduced-motion: reduce) {
  .cb-chev { transition: none; }
}
</style>

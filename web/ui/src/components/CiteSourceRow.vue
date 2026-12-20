<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, inject, ref, useId, watch } from "vue";
import { useI18n } from "vue-i18n";
import PgButton from "./base/PgButton.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { citePresentation } from "@/agent/citePresentation";
import { summarizeSource } from "@/agent/citeSummary";
import { canJumpToCite, jumpToCite } from "@/agent/citeJump";
import { citeNavigationKey } from "@/agent/citeNavigation";
import { useFullContent } from "@/agent/fullContent";
import { safeSourceURL, sourcePreview } from "@/agent/citePreview";
import { sourceCallKey, sourceCallTitle } from "@/agent/sourceCalls";
import { useToolIdentityCatalog } from "@/agent/toolIdentity";
import type { CiteSource } from "@/api/types";

/**
 * One source in the list at the end of an answer (ui-details 19): a row 36
 * high — its number, what it is, its name, and on the right what kind of
 * thing it is and where ("文件 · 第 4 行"). `lit` is set while the reader
 * points at its marker in the answer. Pressing the row opens what was read
 * there, with the ways to open the source itself.
 */
const props = defineProps<{ source: CiteSource; num?: number; context?: string; lit?: boolean }>();
const { t, locale } = useI18n();
const navigation = inject(citeNavigationKey, null);
const root = ref<HTMLElement | null>(null);
const open = ref(false);
// A recorded result a lite snapshot shortened is fetched whole when its row
// opens (agent/fullContent.ts); the preview follows the source it is given.
const fullContent = useFullContent();
watch(open, (value) => {
  if (value && props.source.call_id && fullContent?.resultClipped(props.source.call_id)) void fullContent.complete({ calls: [props.source.call_id] }).catch(() => {});
});
const bodyId = `source-evidence-${useId()}`;
const presentation = computed(() => citePresentation(props.source));
// A tool source says what its call read, in the words of its step's row.
const sourceCalls = inject(sourceCallKey, undefined);
const toolCatalog = useToolIdentityCatalog();
const summary = computed(() => summarizeSource(props.source, sourceCallTitle(props.source, sourceCalls, toolCatalog.value)));
const sourceURL = computed(() => safeSourceURL(props.source));
// Like the inline card, this only selects an unmodified recorded passage by
// word overlap. A preview does not certify that the answer is supported.
// Uncited records have no answer context and simply show their opening text.
const preview = computed(() => open.value ? sourcePreview(props.source, props.context ?? "") : null);
const outputExcerpt = computed(() => preview.value?.browserContent === "output"
  || (presentation.value.iconType !== "file_read"
    && !["web_page", "file_read", "file_write", "search_result", "information"].includes(props.source.type)));
const excerptLabel = computed(() => t(outputExcerpt.value ? "cite.toolExcerpt"
  : props.source.type === "search_result" ? "cite.searchExcerpt" : "cite.originalExcerpt"));
const recordedAt = computed(() => {
  if (!props.source.ts) return "";
  const value = new Date(props.source.ts);
  return Number.isNaN(value.getTime()) ? "" : value.toLocaleString(locale.value, {
    year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit",
  });
});

function recordScope(): ParentNode | null {
  const local = root.value?.closest(".worklog, .turn");
  if (local && canJumpToCite(props.source.label, local)) return local;
  // An answer can explicitly reuse an earlier source, so fall back within its
  // own conversation. Never search the document or a neighboring subagent pane.
  return root.value?.closest(".conv-inner, .subsheet, .share-page") ?? null;
}
function recordAvailable(): boolean {
  const scope = recordScope();
  return !!scope && canJumpToCite(props.source.label, scope);
}
function locateRecord() {
  const scope = recordScope();
  if (scope) jumpToCite(props.source.label, scope);
}
function fileAvailable(): boolean {
  return !!root.value?.closest(".conv-inner") && !root.value.closest(".subsheet, .share-page")
    && !!navigation?.canOpen(props.source);
}
function openFile() {
  if (fileAvailable()) navigation?.open(props.source);
}
</script>

<template>
  <div ref="root" class="source-row" :class="{ expanded: open, lit }">
    <button
      type="button"
      class="source-summary"
      :aria-expanded="open"
      :aria-controls="bodyId"
      :aria-label="num === undefined ? `${t('cite.uncited')} · ${presentation.title}` : t('cite.refLabel', { n: num, desc: presentation.title })"
      @click="open = !open"
    >
      <span class="source-number" :class="{ uncited: num === undefined }" aria-hidden="true">{{ num ?? '·' }}</span>
      <BlockGlyph class="source-glyph" :name="summary.glyph" />
      <span class="source-title" :class="{ mono: summary.mono }">{{ summary.title }}</span>
      <span class="source-meta">{{ summary.meta }}</span>
    </button>
    <div v-if="open" :id="bodyId" class="source-evidence">
      <div class="excerpt-label">{{ excerptLabel }}</div>
      <div v-if="preview?.text" class="source-excerpt" :class="{ 'source-output': outputExcerpt }">{{ preview.text }}</div>
      <p v-else class="source-note">{{ t("cite.noExcerpt") }}</p>
      <p v-if="preview?.text && !preview.matched" class="source-note">{{ t("cite.fallbackExcerpt") }}</p>
      <p v-if="recordedAt" class="source-note">{{ t("cite.capturedAt", { time: recordedAt }) }}</p>
      <p v-if="summary.failure" class="source-note source-error">{{ summary.failure }}</p>
      <p v-else-if="source.error" class="source-note source-error">{{ t('cite.toolError') }}</p>
      <div v-if="sourceURL || fileAvailable() || recordAvailable()" class="source-actions">
        <a v-if="sourceURL" class="source-link" :href="sourceURL" target="_blank" rel="noopener noreferrer">{{ t("cite.openSource") }} <span aria-hidden="true">↗</span></a>
        <PgButton v-else-if="fileAvailable()" variant="text" size="sm" v-tip="t(source.type === 'information' ? 'cite.informationVersionHint' : 'cite.currentFileHint')" @click="openFile">{{ t(source.type === 'information' ? 'cite.openInformationVersion' : presentation.location ? "cite.openLocation" : "cite.openFile") }}</PgButton>
        <PgButton v-if="recordAvailable()" variant="text" size="sm" @click="locateRecord">{{ t("cite.viewRecord") }}</PgButton>
      </div>
    </div>
  </div>
</template>

<style scoped lang="scss">
.source-row {
  min-width: 0;
}

/* 36 high: number, icon, name; what and where on the right. */
.source-summary {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-height: 36px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-align: start;
  cursor: pointer;
  transition: background-color var(--pg-transition);

  &:hover {
    background: var(--el-fill-color-lighter);
    transition-duration: 0s;
  }

  /* The list sits in a card that clips nothing, but a ring outside a row
     would run into its neighbours. */
  &:focus-visible {
    outline-offset: -2px;
  }
}

.lit .source-summary,
.expanded .source-summary {
  background: var(--el-fill-color-lighter);
}

/* The same tag as the marker in the answer, and dark while that marker is pointed at. */
.source-number {
  flex: none;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  font-weight: 500;
  line-height: 1.125rem;
  text-align: center;
  font-variant-numeric: tabular-nums;
  transition: background-color var(--pg-transition), color var(--pg-transition);

  &.uncited {
    background: transparent;
    color: var(--el-text-color-placeholder);
  }
}

.lit .source-number {
  background: var(--pg-solid);
  color: var(--pg-on-solid);
}

.source-glyph {
  flex: none;
  font-size: 1rem;
  color: var(--el-text-color-secondary);
}

.source-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  font-weight: 500;
  text-overflow: ellipsis;
  white-space: nowrap;

  &.mono {
    font-family: var(--pg-mono);
    font-weight: 400;
  }
}

.source-meta {
  flex: none;
  max-width: 45%;
  overflow: hidden;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  text-overflow: ellipsis;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

/* What was read there, under the row, from the name's edge. */
.source-evidence {
  min-width: 0;
  margin: 4px 8px 12px 62px;
}

.excerpt-label {
  margin-bottom: 4px;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.source-excerpt {
  max-height: 240px;
  overflow: auto;
  overscroll-behavior: contain;
  padding: 8px 10px;
  border-radius: var(--pg-radius-control);
  background: var(--el-fill-color-lighter);
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.source-output {
  font-family: var(--pg-mono);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.source-note {
  margin: 6px 0 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.source-error {
  color: var(--pg-danger-text);
}

.source-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 12px;
  margin-top: 8px;
}

.source-link {
  display: inline-flex;
  align-items: center;
  height: 28px;
  color: var(--pg-link-color);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-decoration: none;

  &:hover {
    text-decoration: underline;
    text-underline-offset: 3px;
  }
}

@media (max-width: 600px) {
  .source-summary {
    min-height: 44px;
  }

  .source-evidence {
    margin-left: 8px;
  }
}
</style>

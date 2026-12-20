<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, inject, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { CiteSource } from "@/api/types";
import type { CiteCardItem } from "@/agent/cite";
import { safeSourceURL } from "@/agent/citePreview";
import { summarizeSource } from "@/agent/citeSummary";
import { sourceCallKey, sourceCallTitle } from "@/agent/sourceCalls";
import { useToolIdentityCatalog } from "@/agent/toolIdentity";
import PgBreathingDot from "./base/PgBreathingDot.vue";
import PgButton from "./base/PgButton.vue";
import PgIconButton from "./base/PgIconButton.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";

/**
 * What a citation marker points at, on hover or from the keyboard
 * (ui-details 19): 340 wide — the source's name and where in it, two or
 * three lines of what was actually read there, how it was obtained, and a
 * way to open it.
 *
 * The excerpt is the recorded passage, never a summary; the whole record is
 * one click further (open the file, the page, or the run's own row).
 */

// The parent owns positioning and dismissal. Events come from the actual
// teleported section, not fallthrough listeners on Teleport.
const props = defineProps<{
  id: string;
  items: CiteCardItem[];
  left: number;
  top: number;
  above: boolean;
  pinned: boolean;
  canOpenFile?: (src: CiteSource) => boolean;
  canLocate?: (label: string) => boolean;
}>();
const emit = defineEmits<{
  close: [];
  locate: [label: string];
  openFile: [src: CiteSource];
  enter: [];
  leave: [];
  blur: [event: FocusEvent];
  resize: [];
}>();
const { t } = useI18n();
const card = ref<HTMLElement | null>(null);
const page = ref(0);
let observer: ResizeObserver | undefined;

// Streaming rebuilds item objects repeatedly. Preserve the selected label
// until group membership changes, and preserve it then if still available.
watch(
  () => props.items.map((item) => item.label).join("\u0000"),
  (labels, previous) => {
    const selected = previous?.split("\u0000")[page.value];
    const next = selected ? labels.split("\u0000").indexOf(selected) : -1;
    page.value = next >= 0 ? next : 0;
  },
);
const current = computed(() => props.items[Math.min(page.value, props.items.length - 1)]);
const src = computed(() => current.value?.src);
const sourceCalls = inject(sourceCallKey, undefined);
const toolCatalog = useToolIdentityCatalog();
const summary = computed(() => src.value ? summarizeSource(src.value, sourceCallTitle(src.value, sourceCalls, toolCatalog.value)) : undefined);
const sourceURL = computed(() => src.value ? safeSourceURL(src.value) : undefined);
const pending = computed(() => current.value?.state === "pending");
const ready = computed(() => current.value?.state === "ready" && Boolean(src.value));
const excerpt = computed(() => current.value?.preview?.text ?? src.value?.excerpt ?? "");
// Command and tool output keeps its line breaks and is set in the mono face;
// prose from a file or a page reads as prose.
const outputExcerpt = computed(() => current.value?.preview?.browserContent === "output"
  || (src.value && !["web_page", "file_read", "file_write", "search_result", "information"].includes(src.value.type)));
const title = computed(() => ready.value
  ? summary.value?.title ?? t("cite.sourceLabel")
  : t(pending.value ? "cite.loadingTitle" : "cite.unavailableTitle"));
const fileAvailable = computed(() => Boolean(src.value && props.canOpenFile?.(src.value)));
const recordAvailable = computed(() => Boolean(current.value && props.canLocate?.(current.value.label)));

watch(card, (element) => {
  observer?.disconnect();
  if (!element || typeof ResizeObserver === "undefined") return;
  observer = new ResizeObserver(() => emit("resize"));
  observer.observe(element);
}, { flush: "post" });

function openCurrentFile() {
  if (src.value && fileAvailable.value) emit("openFile", src.value);
}
function locateCurrent() {
  if (current.value && recordAvailable.value) emit("locate", current.value.label);
}
onBeforeUnmount(() => {
  observer?.disconnect();
});
</script>

<template>
  <Teleport to="body">
    <section
      :id="id"
      ref="card"
      class="cite-card"
      :class="{ above, pinned }"
      :style="{ left: left + 'px', top: top + 'px' }"
      role="dialog"
      :aria-label="t('cite.dialogLabel')"
      :aria-busy="pending"
      tabindex="-1"
      @mouseenter="emit('enter')"
      @mouseleave="emit('leave')"
      @focusin="emit('enter')"
      @focusout="emit('blur', $event)"
      @keydown.esc.stop.prevent="emit('close')"
    >
      <header class="cc-head">
        <BlockGlyph class="cc-glyph" :name="ready && summary ? summary.glyph : 'file'" />
        <span class="cc-title" :class="{ mono: ready && summary?.mono }">{{ title }}</span>
        <span v-if="ready && summary?.place" class="cc-place">{{ summary.place }}</span>
        <span v-else-if="current?.num !== undefined && items.length > 1" class="cc-place">{{ current.num }}</span>
      </header>
      <p v-if="!ready" class="cc-state" role="status">
        <PgBreathingDot v-if="pending" :size="6" />
        <span>{{ t(pending ? 'cite.loadingBody' : 'cite.unavailableBody') }}</span>
      </p>
      <template v-else>
        <div v-if="excerpt" class="cc-excerpt" :class="{ output: outputExcerpt }">{{ excerpt }}</div>
        <p v-else class="cc-state">{{ t('cite.noExcerpt') }}</p>
      </template>
      <div v-if="items.length > 1" class="cc-pager" :aria-label="t('cite.pagerLabel')">
        <PgIconButton :label="t('cite.pagerPrev')" :size="28" :disabled="page === 0" @click="page--"><BlockGlyph class="flip" name="chevron-right" /></PgIconButton>
        <span class="cc-position" aria-live="polite">{{ t('cite.pagerPosition', { n: page + 1, total: items.length }) }}</span>
        <PgIconButton :label="t('cite.pagerNext')" :size="28" :disabled="page >= items.length - 1" @click="page++"><BlockGlyph name="chevron-right" /></PgIconButton>
      </div>
      <footer v-if="ready || recordAvailable" class="cc-foot">
        <span class="cc-via" :class="{ bad: ready && summary?.failure }">{{ ready && summary ? summary.failure ?? summary.via : "" }}</span>
        <PgButton v-if="recordAvailable && (sourceURL || fileAvailable)" variant="text" size="sm" @click="locateCurrent">{{ t('cite.viewRecord') }}</PgButton>
        <a v-if="ready && sourceURL" class="cc-open" :href="sourceURL" target="_blank" rel="noopener noreferrer">{{ t('sourceList.open') }}<span aria-hidden="true"> ↗</span></a>
        <PgButton v-else-if="ready && fileAvailable" size="sm" v-tip="t(src?.type === 'information' ? 'cite.informationVersionHint' : 'cite.currentFileHint')" @click="openCurrentFile">{{ t('sourceList.open') }}</PgButton>
        <PgButton v-else-if="recordAvailable" size="sm" @click="locateCurrent">{{ t('cite.viewRecord') }}</PgButton>
      </footer>
    </section>
  </Teleport>
</template>

<style lang="scss">
/* Teleported to <body>, so not scoped: every rule hangs off .cite-card. */
.cite-card {
  position: fixed;
  z-index: var(--pg-z-popup);
  box-sizing: border-box;
  width: min(340px, calc(100vw - 24px));
  max-height: calc(100vh - 24px);
  max-height: calc(100dvh - 24px);
  overflow: auto;
  overscroll-behavior: contain;
  padding: 12px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  color: var(--el-text-color-primary);
  box-shadow: var(--el-box-shadow);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  text-align: start;
  animation: cite-card-in var(--pg-dur-fast) var(--pg-ease);

  p { margin: 0; }

  .cc-head { display: flex; align-items: center; gap: 8px; min-width: 0; }
  .cc-glyph { flex: none; font-size: 1rem; color: var(--el-text-color-secondary); }
  .cc-title { flex: 1 1 auto; min-width: 0; overflow: hidden; font-weight: 500; text-overflow: ellipsis; white-space: nowrap; }
  .cc-title.mono { font-family: var(--pg-mono); font-size: var(--pg-font-code); }
  .cc-place { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }

  /* Two or three lines of what was read, as it was read. */
  .cc-excerpt {
    display: -webkit-box;
    margin-top: 8px;
    /* The room under the last line is a border, not padding: a clamped box
       clips at its padding edge, and padding there let the top of the next
       line show through. */
    padding: 8px 10px 0;
    border-bottom: 8px solid transparent;
    overflow: hidden;
    border-radius: var(--pg-radius-control);
    background: var(--el-fill-color-lighter);
    color: var(--el-text-color-regular);
    font-size: var(--pg-font-aux);
    line-height: var(--pg-line-aux);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    -webkit-box-orient: vertical;
    -webkit-line-clamp: 3;
  }
  .cc-excerpt.output { font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); -webkit-line-clamp: 4; }

  .cc-state { display: flex; align-items: center; gap: 8px; margin-top: 8px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }

  .cc-pager { display: flex; align-items: center; justify-content: center; gap: 8px; margin-top: 8px; }
  .cc-position { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); font-variant-numeric: tabular-nums; }
  .flip { transform: rotate(180deg); }

  .cc-foot { display: flex; align-items: center; gap: 8px; margin-top: 8px; }
  .cc-via { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
  .cc-via.bad { color: var(--pg-danger-text); }

  /* The page opens in a tab of its own: a link, drawn as the small outline button. */
  .cc-open {
    flex: none;
    display: inline-flex;
    align-items: center;
    height: 28px;
    padding: 0 10px;
    border: 1px solid var(--el-border-color);
    border-radius: var(--pg-radius-control);
    background: var(--el-bg-color);
    color: var(--el-text-color-primary);
    font-size: var(--pg-font-aux);
    line-height: var(--pg-line-aux);
    text-decoration: none;
    white-space: nowrap;
    transition: background-color var(--pg-transition), border-color var(--pg-transition);

    &:hover { border-color: var(--el-border-color-hover); background: var(--el-fill-color-lighter); transition-duration: 0s; }
  }
}
@keyframes cite-card-in { from { opacity: 0; transform: translateY(4px); } }
</style>

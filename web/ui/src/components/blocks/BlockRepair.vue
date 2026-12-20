<script setup lang="ts">
import { useI18n } from "vue-i18n";
import { vTip } from "@/components/base/tip";
import CodeBlock from "../CodeBlock.vue";
import BlockPlaceholder from "./BlockPlaceholder.vue";

/**
 * The looks a drawn block has when what is drawn is not simply what was
 * written (blockRepair.ts), shared by the chart, the diagram, the formula and
 * the data table:
 *
 *  - waiting: a model is writing the block again, or will once the answer is
 *    complete. It keeps the look it had while it was being written — its
 *    frame, its name, grey bars where it will be — and says why it is still
 *    not drawn and what it waits for, with its source one click away.
 *  - fixed, redrawn: a short note for the drawn block's header — mended here,
 *    or written again by a model — with the original source behind a toggle;
 *    the block shows that source in its own body.
 *  - failed: why it does not draw, and the source, as a block that does not
 *    draw has always been shown; when the block has no closing fence — the
 *    answer stopped inside it, or the model left it open — a line saying it
 *    may be incomplete; when a model was asked and could not mend it either,
 *    or the server could not be reached, the block says which and offers to
 *    ask again.
 *
 * Nothing here is announced: an answer is not read out as it is drawn
 * (ui-details 46).
 */
const props = withDefaults(
  defineProps<{
    state: "waiting" | "fixed" | "redrawn" | "failed";
    /** The block's name: "图表", "流程图", "公式", "表格". */
    label?: string;
    /** What was written, as it was written. */
    source?: string;
    /** The source's language, for its colouring. */
    lang?: string;
    /** What a waiting block waits for. */
    hint?: string;
    /** Why a failed block does not draw: "ECharts: …". */
    reason?: string;
    /** The parser's own message, under the reason. */
    detail?: string;
    /** A model was asked and could not mend it either, or the server could not be reached: it may be asked again. */
    retryable?: boolean;
    /** It was the server that could not be reached, not the model that could not mend it. */
    unavailable?: boolean;
    /** The block has no closing fence: the answer stopped inside it, or the model left it open. */
    cut?: boolean;
    /** The original source is shown. */
    open?: boolean;
    /** The note offers the toggle; off where the block has a source view of its own. */
    toggle?: boolean;
  }>(),
  { label: "", source: "", lang: "", hint: "", reason: "", detail: "", retryable: false, unavailable: false, cut: false, open: false, toggle: true },
);
const emit = defineEmits<{ "update:open": [open: boolean]; retry: [] }>();
const { t } = useI18n();

function flip() {
  emit("update:open", !props.open);
}
</script>

<template>
  <span v-if="state === 'fixed' || state === 'redrawn'" class="block-repair-note" data-block-repair="note">
    <span class="note-text">{{ t(state === "redrawn" ? "blockRepair.redrawn" : "blockRepair.fixed") }}</span>
    <button v-if="toggle" type="button" class="block-repair-toggle" :aria-expanded="open" data-block-action="source" @click="flip">
      {{ t(open ? "blockRepair.hideSource" : "blockRepair.showSource") }}
    </button>
  </span>
  <BlockPlaceholder v-else-if="state === 'waiting'" class="block-repair" data-block-repair="waiting" :label="label">
    <!-- Cut short on a narrow screen; the whole of it on hover. -->
    <template #status><span v-tip="hint" class="hint">{{ hint }}</span></template>
    <template #actions>
      <button type="button" class="block-repair-toggle" :aria-expanded="open" data-block-action="source" @click="flip">
        {{ t(open ? "blockRepair.hideSource" : "blockRepair.showSource") }}
      </button>
    </template>
    <CodeBlock v-if="open" class="block-repair-source" :code="source" :lang="lang" :collapsed-height="240" />
  </BlockPlaceholder>
  <div v-else class="block-repair failed" data-block-repair="failed">
    <p class="reason">{{ reason }}</p>
    <p v-if="detail" class="detail">{{ detail }}</p>
    <p v-if="cut" class="cut">{{ t("blockRepair.cut") }}</p>
    <p v-if="retryable" class="again">
      <span>{{ t(unavailable ? "blockRepair.unavailable" : "blockRepair.failed") }}</span>
      <button type="button" class="block-repair-retry" data-block-action="retry" @click="emit('retry')">{{ t("blockRepair.retry") }}</button>
    </p>
    <CodeBlock :code="source" :lang="lang" :collapsed-height="240" />
  </div>
</template>

<style scoped>
.block-repair {
  min-width: 0;
}

/* Where "正在生成" stands: eight after the name, and cut short rather than
   pushing the action off the header on a narrow screen. */
.hint {
  min-width: 0;
  margin-right: auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.block-repair-note {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  color: var(--pg-block-ink, var(--el-text-color-secondary));
}

.note-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* A word, not an icon: what it shows is not the block's content but where
   the content came from. */
.block-repair-toggle,
.block-repair-retry {
  flex: none;
  padding: 2px 4px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: none;
  color: var(--pg-accent-text);
  font: inherit;
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  white-space: nowrap;
  cursor: pointer;
}

.block-repair-toggle:hover,
.block-repair-retry:hover {
  text-decoration: underline;
  text-underline-offset: 2px;
}

.block-repair-toggle:focus-visible,
.block-repair-retry:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 1px;
}

/* The source is the frame's own content here, so the code block drops its
   frame and header rather than drawing a box in a box. */
.block-repair-source {
  border: 0;
  border-top: 1px solid var(--el-border-color-extra-light);
  border-radius: 0;
}

.block-repair-source :deep(.bar) {
  display: none;
}

.failed .reason,
.failed .detail,
.failed .cut,
.failed .again {
  margin: 0 0 8px;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
}

.failed .reason {
  color: var(--pg-danger-text);
}

.failed .detail {
  color: var(--el-text-color-secondary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.failed .cut {
  color: var(--el-text-color-secondary);
}

.failed .again {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--el-text-color-secondary);
}
</style>

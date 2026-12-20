<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import WorkLogGlyph from "./WorkLogGlyph.vue";
import Chevron from "./Chevron.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import type { ToolPresentation } from "@/agent/toolPresentation";
import type { OpenFileTarget } from "./dockSheets";

const props = defineProps<{
  presentation: ToolPresentation;
  expandable?: boolean;
  open?: boolean;
  controls?: string;
  fileTarget?: OpenFileTarget;
  layered?: boolean;
}>();
const emit = defineEmits<{ toggle: []; "open-file": [OpenFileTarget] }>();
const { t } = useI18n();
const commandCollapsed = computed(() => props.layered && props.expandable && !props.open && props.presentation.protocolName === "bash");
const displayTarget = computed(() => {
  const target = props.presentation.target;
  if (!target || !commandCollapsed.value) return target;
  const characters = Array.from(target.replace(/\s+/g, " ").trim());
  return characters.length > 96 ? characters.slice(0, 95).join("") + "…" : characters.join("");
});

const failedPhrase = computed(() => props.layered && props.presentation.state === "error" && props.presentation.statusLabel
  ? [props.presentation.statusLabel, props.presentation.meta].filter(Boolean).join(" · ") : "");

function toggle() {
  if (!props.expandable || (typeof window !== "undefined" && window.getSelection?.()?.toString())) return;
  emit("toggle");
}
function clickHeader(event: MouseEvent) {
  // The file/slot controls are siblings of the disclosure button. Their
  // actions must never also toggle the result. Plain row space remains a
  // convenient mouse target, while the native button owns keyboard access.
  if ((event.target as Element | null)?.closest?.("button, a, input, select, textarea")) return;
  toggle();
}
</script>

<template>
  <div
    class="tool-call-header"
    :class="[presentation.state, presentation.tone ? `tone-${presentation.tone}` : '', { expandable, layered, 'command-collapsed': commandCollapsed, quiet: presentation.quiet }]"
    :data-tool-kind="presentation.glyph"
    :data-tool-state="presentation.state"
    @click="clickHeader"
  >
    <span class="tool-glyph"><WorkLogGlyph :kind="presentation.glyph" /></span>
    <span class="tool-identity">
      <component :is="expandable ? 'button' : 'span'" class="tool-label" :type="expandable ? 'button' : undefined"
        :aria-expanded="expandable ? !!open : undefined" :aria-controls="expandable ? controls : undefined"
        @click.stop="toggle">
        <span class="tool-name" v-tip="presentation.protocolName">{{ presentation.name }}</span>
        <span v-if="presentation.secondary" class="tool-secondary">{{ presentation.secondary }}</span>
        <span v-if="!fileTarget && presentation.target" class="tool-target" :class="{ plain: presentation.plainTarget }" v-tip="commandCollapsed ? presentation.target : undefined">{{ displayTarget }}</span>
        <!-- How it went, after the object: "· 通过", "· 编译没过" (board 54). In the row's name, so a reader hears it with the step. -->
        <span v-if="presentation.outcome" class="tool-outcome" :class="presentation.tone">· {{ presentation.outcome }}</span>
      </component>
      <button v-if="fileTarget" type="button" class="tool-target tool-file-link" v-tip="t('toolCall.openFile', { path: fileTarget.path })" :data-open-file="fileTarget.path" :data-skill="fileTarget.skill" :data-skill-path="fileTarget.skillPath" @click.stop="emit('open-file', fileTarget)">{{ fileTarget.path }}</button>
      <!-- What a write did to the file, next to its name: "+5", "+3 −1" (board 02). -->
      <span v-if="presentation.change" class="tool-change"><span v-if="presentation.change.added" class="add">+{{ presentation.change.added }}</span><span v-if="presentation.change.removed" class="del">−{{ presentation.change.removed }}</span></span>
      <slot />
    </span>
    <!-- A failed step in the opened work is one phrase at the right, in the danger ink and with no pill: "失败 · 退出码 2" (board 17). -->
    <span v-if="failedPhrase" class="tool-status failed-phrase">{{ failedPhrase }}</span>
    <template v-else>
      <span v-if="presentation.meta" class="tool-meta">{{ presentation.meta }}</span>
      <!-- Read where it stands, not announced: a run is said once by the page (ui-details 46). -->
      <span v-if="presentation.statusLabel" class="tool-status">{{ presentation.statusLabel }}</span>
    </template>
    <!-- In the opened work a row says it is open with its tint and a thin chevron; a closed row carries neither (board 02). -->
    <BlockGlyph v-if="expandable && layered && open" class="tool-chevron" name="chevron-down" />
    <Chevron v-else-if="expandable && !layered" class="tool-chevron" :open="!!open" />
  </div>
</template>

<style scoped lang="scss">
.tool-call-header {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  width: 100%;
  min-width: 0;
  color: var(--el-text-color-primary);
  font-size: 0.75rem;
  line-height: 1.5;
  text-align: left;

  &.expandable {
    border: 0;
    border-radius: var(--pg-radius-tag);
    background: transparent;
    padding: 3px 0;
    cursor: pointer;
    &:hover { background: var(--el-fill-color-light); }
    &:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
  }
}
.tool-glyph { width: 16px; height: 16px; flex: 0 0 16px; margin-top: 2px; color: var(--el-text-color-secondary); }
.tool-identity { display: flex; flex-wrap: wrap; gap: 2px 8px; min-width: 0; flex: 1; align-items: baseline; }
.tool-label { display: inline-flex; align-items: baseline; flex-wrap: wrap; gap: 2px 8px; min-width: 0; padding: 0; border: 0; border-radius: 3px; background: transparent; color: inherit; font: inherit; text-align: left; }
button.tool-label { cursor: pointer; }
button.tool-label:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.tool-name { font-weight: 600; overflow-wrap: anywhere; }
/* A skipped step is said in passing (a tool the conversation does not have): a sentence in the secondary ink, not a verb in bold. */
.quiet .tool-name { font-weight: 400; color: var(--el-text-color-secondary); }
.tool-secondary { color: var(--el-text-color-secondary); font-size: var(--pg-font-note); overflow-wrap: anywhere; }
.tool-target { color: var(--el-text-color-secondary); font-family: var(--pg-mono); white-space: pre-wrap; overflow-wrap: anywhere; min-width: 0; }
/* A button does not take its font from the row by itself: without this a file's name is a different size from a command. */
.tool-file-link { padding: 0; border: 0; background: transparent; color: var(--pg-link-color); font: inherit; font-family: var(--pg-mono); text-align: left; cursor: pointer; }
.tool-file-link:hover { text-decoration: underline; text-underline-offset: 2px; }
.tool-file-link:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; border-radius: 2px; }
.tool-change { display: inline-flex; gap: 6px; font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; font-variant-numeric: tabular-nums; white-space: nowrap; }
.tool-change .add { color: var(--pg-success-text); }
.tool-change .del { color: var(--pg-danger-text); }
.tool-meta { color: var(--el-text-color-secondary); white-space: nowrap; font-size: var(--pg-font-note); font-variant-numeric: tabular-nums; padding-top: 1px; }
.tool-status { font-size: var(--pg-font-note); white-space: nowrap; padding: 1px 7px; border-radius: var(--pg-radius-full); background: var(--el-fill-color-light); color: var(--el-text-color-secondary); }
.running .tool-status { color: var(--pg-accent-text); background: var(--el-color-primary-light-9); }
.running .tool-status::before { content: ""; display: inline-block; width: 5px; height: 5px; margin-right: 5px; border-radius: 50%; background: currentColor; animation: var(--pg-breathe); }
/* Waiting on a person (board 01): the one accent on the row — a dot and two
   words, no pill. The answer is given above the composer, not here. */
.gate .tool-status { display: inline-flex; align-items: center; gap: 6px; padding: 0; background: transparent; color: var(--pg-accent-text); font-size: 0.75rem; line-height: 1.125rem; font-weight: 500; }
.gate .tool-status::before { content: ""; width: 8px; height: 8px; border-radius: 50%; background: var(--el-color-primary); }
.error .tool-status, .orphaned .tool-status { color: var(--pg-danger-text); background: var(--el-color-danger-light-9); }
.tool-call-header.layered .tool-status.failed-phrase { padding: 1px 0 0; background: transparent; color: var(--pg-danger-text); font-size: var(--pg-font-note); font-weight: 500; line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.tool-chevron { flex: 0 0 auto; margin-top: 3px; color: var(--el-text-color-secondary); }
/* A step in the opened work (board 02): one row 32 high in 13/20 — the icon,
   the verb a step heavier, the object in mono, and at the right the time or
   the count in the note size. The row's tint reaches 8px past its text, and
   stays while the row is open. A long object wraps; the icon and the numbers
   keep to its first line. */
.tool-call-header.layered { box-sizing: border-box; width: calc(100% + 16px); min-height: 32px; margin: 0 -8px; padding: 6px 8px; gap: 10px; border-radius: var(--pg-radius-control); color: var(--pg-activity-text, var(--el-text-color-regular)); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.tool-call-header.layered.expandable { padding: 6px 8px; }
.tool-call-header.layered.expandable:hover, .tool-call-header.layered:has(.tool-label[aria-expanded="true"]) { background: var(--el-fill-color-lighter); }
.layered .tool-glyph { width: 16px; height: 16px; flex-basis: 16px; }
.layered .tool-name { font-weight: 500; }
/* Centred, not on the baseline: the sans verb and the mono object sit on different baselines, and lining those up made the row 33 high. */
.layered .tool-identity, .layered .tool-label { column-gap: 10px; align-items: center; }
.layered .tool-meta { padding-top: 1px; line-height: var(--pg-line-note); }
.layered .tool-chevron { margin-top: 3px; font-size: 0.875rem; }
/* The object is the row's own colour: only the icon, the time and the count step back. A file's name is a link by its underline on hover. */
.layered .tool-secondary, .layered .tool-glyph, .layered .tool-chevron { color: var(--pg-activity-muted, var(--el-text-color-regular)); }
.layered .tool-target, .layered .tool-file-link { color: inherit; }
.layered .tool-meta { color: var(--el-text-color-secondary); }
.layered:not(.gate) .tool-status { color: var(--pg-activity-text, var(--el-text-color-regular)); }
.layered.running .tool-glyph, .layered.running .tool-status::before { color: var(--pg-activity-live, var(--el-color-primary)); }
.layered.gate .tool-glyph { color: var(--pg-activity-warning, var(--el-color-warning)); }
.layered.error .tool-glyph, .layered.orphaned .tool-glyph { color: var(--pg-activity-error, var(--el-color-danger)); }
/* A name in words, not a path: the text's own face (board 54, "构建 扩线原料"). */
.tool-target.plain { font-family: inherit; white-space: normal; }
/* How a step went: secondary ink, and red or amber with its icon when that is the news. */
.tool-outcome { color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.tool-outcome.bad { color: var(--pg-danger-text); }
.tool-outcome.wait { color: var(--pg-warning-text); }
.tool-outcome.accent { color: var(--pg-accent-text); }
.tone-accent .tool-glyph, .layered.tone-accent .tool-glyph { color: var(--pg-accent-text); }
.tone-bad .tool-glyph { color: var(--pg-activity-error, var(--el-color-danger)); }
.tone-wait .tool-glyph, .layered.tone-wait .tool-glyph { color: var(--pg-activity-warning, var(--pg-warning-text)); }
@media (prefers-reduced-motion: reduce) { .running .tool-status::before { animation: none; } }
@media (max-width: 480px) { .tool-call-header { gap: 6px; flex-wrap: wrap; } .tool-identity { flex-basis: calc(100% - 25px); } .tool-meta { margin-left: 21px; } }
/* In a narrow column a row of the work stays one row: the icon, the words —
   which wrap in the room they have — and the time or count at the right.
   (The rule above, for the older rows, would put each on a line of its own.) */
@media (max-width: 480px) {
  .tool-call-header.layered { flex-wrap: nowrap; gap: 10px; }
  .layered .tool-identity { flex: 1 1 0; }
  .layered .tool-meta { margin-left: 0; }
}
/* A row that opens is 44 high under a finger (ui-details 13); its parts stay where they are. */
@media (max-width: 600px) { .tool-call-header.layered.expandable { min-height: 44px; padding-top: 12px; padding-bottom: 12px; } }
/* Only the command preview is shortened. Opening the row restores the exact
   command, including newlines, quoting and indentation. */
.tool-call-header.command-collapsed { flex-wrap: nowrap; align-items: center; }
.command-collapsed .tool-identity { flex-basis: 0; flex-wrap: nowrap; overflow: hidden; }
.command-collapsed .tool-label { flex: 1; min-width: 0; flex-wrap: nowrap; overflow: hidden; }
.command-collapsed .tool-name { flex: 0 0 auto; white-space: nowrap; }
.command-collapsed .tool-target { display: block; max-width: 64ch; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.command-collapsed .tool-meta, .command-collapsed .tool-status, .command-collapsed .tool-chevron { flex: 0 0 auto; margin-left: 0; }
</style>

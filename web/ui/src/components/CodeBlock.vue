<script setup lang="ts">
import { computed, ref, useId } from "vue";
import { useI18n } from "vue-i18n";
import AnsiText from "./AnsiText.vue";
import BlockCopy from "./blocks/BlockCopy.vue";
import BlockFrame from "./blocks/BlockFrame.vue";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { collapsedRows, showLineNumbers } from "./blocks/codeLayout";
import { detectLanguage, highlightLines, type Token } from "./highlight";

// A code viewer with syntax colouring, a collapse and a copy button, in the
// frame every content block shares (ui-details 06): the language on the left
// of a 36px header, copy on the right, the code at 13/20 with nothing over it.
//
// Every token is rendered as a text node, never through v-html, so nothing a
// tool prints can inject markup — a coding agent displays file contents it did
// not write all day long. That is also why the highlighter produces tokens
// instead of HTML.
const props = withDefaults(
  defineProps<{
    code: string;
    /** lang is a file extension or language name; unknown ones render plain. */
    lang?: string;
    /** A preview can supply a language-specific tokenizer. Copy uses code directly. */
    highlightSource?: (code: string) => Token[][];
    /** collapsedHeight in px; content taller than this starts folded. */
    collapsedHeight?: number;
    expandedHeight?: number;
    lineNumbers?: boolean;
    /**
     * terminal styling for command output. Output is not code, so it is never
     * highlighted: colouring a stack trace's keywords is noise. The colours a
     * command itself prints (ANSI SGR) are honoured, though — a red error
     * line is information.
     */
    terminal?: boolean;
    startLine?: number;
    /** Full-file previews scroll their own container when revealing a citation. */
    uncollapsed?: boolean;
    plain?: boolean;
    preserveTrailingLine?: boolean;
    highlightStart?: number;
    highlightEnd?: number;
  }>(),
  { collapsedHeight: 140, expandedHeight: 460, lineNumbers: false, terminal: false, startLine: 1 },
);

const { t } = useI18n();
const bodyId = `code-${useId()}`;

const expanded = ref(false);

const plain = computed(() => props.preserveTrailingLine ? props.code : props.code.replace(/\n$/, ""));
const sourceLines = computed(() => plain.value.split("\n"));
const language = computed(() => detectLanguage(props.lang));
const lines = computed(() => {
  if (props.highlightSource && !props.terminal) {
    try {
      return props.highlightSource(plain.value);
    } catch { /* Keep the source readable if the optional tokenizer fails. */ }
  }
  return highlightLines(plain.value, language.value);
});
// In terminal mode the rows come from AnsiText, but escapes never change the
// newline count, so the label can count lines without parsing them.
const rowCount = computed(() => (props.terminal ? sourceLines.value.length : lines.value.length));
// Folded, the block shows a whole number of lines and a row underneath that
// says how many there are: nothing is laid over the code, not even a fade.
const foldedRows = computed(() => collapsedRows(props.collapsedHeight));
const collapsible = computed(() => !props.uncollapsed && rowCount.value > foldedRows.value + 2);
const maxHeight = computed(() => {
  if (props.uncollapsed || !collapsible.value) return props.uncollapsed ? "none" : `${props.expandedHeight}px`;
  return expanded.value ? `${props.expandedHeight}px` : `${12 + foldedRows.value * 20}px`;
});

function highlighted(line: number): boolean {
  return props.highlightStart !== undefined && line >= props.highlightStart && line <= (props.highlightEnd ?? props.highlightStart);
}

// A short snippet is read at a glance and its line numbers are noise; a file
// excerpt's numbers are where it sits in the file, and stay.
const numbered = computed(() => showLineNumbers({
  asked: props.lineNumbers || props.terminal,
  rows: rowCount.value,
  startLine: props.startLine,
  highlighted: props.highlightStart !== undefined,
}));
const gutterDigits = computed(() => Math.max(2, String(props.startLine + rowCount.value - 1).length));

const label = computed(() => {
  if (props.terminal) return t("codeBlock.output");
  return props.lang || t("codeBlock.text");
});

function lineClass(index: number): string[] {
  const classes = highlighted(props.startLine + index) ? ["cited-line"] : [];
  if (props.lang?.toLowerCase() !== "diff") return classes;
  const line = sourceLines.value[index] ?? "";
  if (line.startsWith("+") && !line.startsWith("+++")) classes.push("diff-add");
  else if (line.startsWith("-") && !line.startsWith("---")) classes.push("diff-delete");
  else if (line.startsWith("@@")) classes.push("diff-hunk");
  else if (line.startsWith("+++") || line.startsWith("---")) classes.push("diff-meta");
  return classes;
}
</script>

<template>
  <BlockFrame
    class="code-block"
    :class="{ terminal }"
    :label="label"
    :meta="collapsible ? t('codeBlock.lineCount', { n: rowCount }) : undefined"
    :terminal="terminal"
    :plain="props.plain"
  >
    <template #actions>
      <slot name="actions" />
      <BlockCopy :content="() => code" :label="t(terminal ? 'contentBlock.copyOutput' : 'contentBlock.copyCode')" />
    </template>
    <div :id="bodyId" class="body" :class="{ folded: collapsible && !expanded }" :style="{ maxHeight, '--ln-digits': gutterDigits }">
      <AnsiText v-if="terminal" :text="plain" :line-numbers="numbered" />
      <pre v-else><code><span v-for="(line, i) in lines" :key="i" class="row"
        :data-source-line="startLine + i" :class="lineClass(i)"><span
        v-if="numbered" class="ln">{{ startLine + i }}</span><span class="txt"><span
        v-for="(tok, j) in line" :key="j" :class="tok.kind">{{ tok.text }}</span></span></span></code></pre>
    </div>
    <button v-if="collapsible" type="button" class="more" :aria-expanded="expanded" :aria-controls="bodyId" @click="expanded = !expanded">
      <BlockGlyph :name="expanded ? 'chevron-up' : 'chevron-down'" />
      <span>{{ expanded ? t("contentBlock.collapse") : t("contentBlock.showAllLines", { n: rowCount }) }}</span>
    </button>
  </BlockFrame>
</template>

<style scoped lang="scss">
.body {
  min-width: 0;
  overflow: auto;

  /* Folded: whole lines, cut cleanly; sideways scrolling still works. */
  &.folded {
    overflow-x: auto;
    overflow-y: hidden;
  }

  pre {
    margin: 0;
    padding: 12px 14px;
    font: var(--pg-font-code) / var(--pg-line-code) var(--pg-mono);
    white-space: pre;
  }

  code {
    display: block;
    /* As wide as the longest line, so a highlighted row's tint runs the full
       scroll width instead of stopping at the frame's edge. */
    width: max-content;
    min-width: 100%;
    font: inherit;
  }

  /* Command output keeps its own renderer (AnsiText); only the metrics are
     brought to the code scale here. */
  :deep(.ansi) {
    padding: 12px 14px;
    font: var(--pg-font-code) / var(--pg-line-code) var(--pg-mono);
  }
}

.row {
  display: flex;
  min-height: var(--pg-line-code);

  &.cited-line {
    background: color-mix(in srgb, var(--el-color-primary) 12%, transparent);
    box-shadow: -3px 0 var(--el-color-primary);

    .ln {
      color: var(--pg-accent-text);
      font-weight: 600;
    }
  }
  &.diff-add { background: color-mix(in srgb, var(--el-color-success) 11%, transparent); }
  &.diff-delete { background: color-mix(in srgb, var(--el-color-danger) 10%, transparent); }
  &.diff-hunk {
    background: color-mix(in srgb, var(--el-color-primary) 8%, transparent);
    color: var(--pg-accent-text);
  }
  &.diff-meta { color: var(--el-text-color-secondary); }
}

/* The gutter is as wide as the largest number needs, and no wider. */
.ln {
  flex: none;
  box-sizing: content-box;
  width: calc(var(--ln-digits, 2) * 1ch);
  padding-right: 14px;
  color: var(--el-text-color-placeholder);
  text-align: right;
  user-select: none;
}

.txt {
  white-space: pre;
}

/* The row under a folded block: how much there is, and the way to see it. */
.more {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  width: 100%;
  height: 32px;
  padding: 0 14px;
  border: 0;
  border-top: 1px solid var(--pg-block-head-line);
  background: transparent;
  color: var(--pg-block-ink);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  cursor: pointer;
  transition: background-color var(--pg-transition), color var(--pg-transition);

  &:hover {
    background: var(--pg-block-hover);
    color: var(--pg-block-ink-strong);
  }

  /* The frame clips, so the ring is drawn inside it. */
  &:focus-visible {
    outline-offset: -2px;
  }

  .block-glyph {
    font-size: 0.875rem;
  }
}

// A restrained palette: the point is to find a string or a comment at a glance,
// not to turn the file into a rainbow. Six slots, mapped onto colours the skin
// already declares (theme/build.ts), so a code block is in the same family as the
// interface around it and is legible on a dark skin without a second theme file.
.comment {
  color: var(--pg-syn-comment);
  font-style: italic;
}

.string {
  color: var(--pg-syn-string);
}

.number {
  color: var(--pg-syn-number);
}

.keyword {
  color: var(--pg-syn-keyword);
}

.type {
  color: var(--pg-syn-type);
}

.func {
  color: var(--pg-syn-func);
}

@media (max-width: 600px) {
  .more {
    height: 44px;
  }
}
</style>

<script setup lang="ts">
/**
 * The frame a content block lives in (ui-details 06). A code block, a table,
 * a diagram, a chart and a formula all wear the same one:
 *
 *   ┌──────────────────────────────────────────────┐
 *   │ python                               ⧉       │  36 high: the name on
 *   ├──────────────────────────────────────────────┤  the left, what can be
 *   │ def summarize(items):                        │  done on the right
 *   │     …                                        │
 *   └──────────────────────────────────────────────┘
 *
 * Twelve-pixel corners, one hairline, and nothing floating over the content:
 * every action is in the header, so a toolbar can never sit on a diagram's
 * last node again.
 *
 * The header keeps the class `bar` and the root takes its caller's class
 * (`code-block`, …): several previews elsewhere hide a code block's header or
 * its border through those names.
 *
 * `terminal` repaints the same frame on the dark output ramp. `fullscreen` is
 * the in-page fallback for a browser that refuses the Fullscreen API; the
 * native case is styled through :fullscreen.
 */
defineProps<{
  /** What the block is: a language, "表格", "流程图". */
  label: string;
  /** A count after the name: "4 行". */
  meta?: string;
  terminal?: boolean;
  fullscreen?: boolean;
  /** Name the region for assistive tech; the visible label when omitted. */
  ariaLabel?: string;
  /** A surrounding file viewer supplies the toolbar and frame. */
  plain?: boolean;
}>();
</script>

<template>
  <section
    class="pg-block"
    :class="{ 'is-terminal': terminal, 'is-fullscreen': fullscreen, 'is-plain': plain }"
    :aria-label="ariaLabel ?? (meta ? `${label} · ${meta}` : label)"
  >
    <header v-if="!plain" class="pg-block-head bar">
      <span class="pg-block-name">{{ label }}<template v-if="meta"> · {{ meta }}</template></span>
      <span class="pg-block-status"><slot name="status" /></span>
      <span class="pg-block-actions"><slot name="actions" /></span>
    </header>
    <slot />
  </section>
</template>

<style scoped lang="scss">
.pg-block.is-plain { margin: 0; border: 0; border-radius: 0; background: transparent; }
.pg-block {
  /* The frame's own palette, so the dark output variant is five overrides
     rather than a second stylesheet. */
  --pg-block-bg: var(--el-bg-color);
  --pg-block-line: var(--el-border-color-lighter);
  --pg-block-head-bg: var(--el-fill-color-extra-light);
  --pg-block-head-line: var(--el-border-color-extra-light);
  --pg-block-ink: var(--el-text-color-secondary);
  --pg-block-ink-strong: var(--el-text-color-primary);
  --pg-block-hover: var(--el-fill-color-light);
  --pg-block-ok: var(--pg-success-text);

  position: relative;
  display: flex;
  flex-direction: column;
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
  border: 1px solid var(--pg-block-line);
  border-radius: var(--pg-radius-card);
  background: var(--pg-block-bg);
  color: var(--el-text-color-primary);

  &.is-terminal {
    --pg-block-bg: var(--pg-term-bg);
    --pg-block-line: var(--pg-term-line);
    --pg-block-head-bg: var(--pg-term-fill);
    --pg-block-head-line: var(--pg-term-line);
    --pg-block-ink: var(--pg-term-fg);
    --pg-block-ink-strong: var(--pg-term-fg);
    --pg-block-hover: var(--pg-term-line);
    --pg-block-ok: var(--pg-term-fg);

    color: var(--pg-term-fg);
  }

  /* Filling the window: the header stays where it is, the content takes the
     rest. The native backdrop is black, so the surface is painted here. */
  &.is-fullscreen {
    position: fixed;
    inset: 0;
    z-index: var(--pg-z-popup);
    max-width: none;
    margin: 0;
    border: 0;
    border-radius: 0;
  }

  &:fullscreen {
    border: 0;
    border-radius: 0;
    background: var(--pg-block-bg);
  }
}

.pg-block-head {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  height: 36px;
  padding: 0 8px 0 14px;
  border-bottom: 1px solid var(--pg-block-head-line);
  background: var(--pg-block-head-bg);
}

.pg-block-name {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  color: var(--pg-block-ink);
  font-size: var(--pg-font-note);
  font-weight: 600;
  line-height: var(--pg-line-note);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pg-block-status {
  flex: 1 1 auto;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  min-width: 0;
  color: var(--pg-block-ink);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
}

.pg-block-actions {
  flex: none;
  display: flex;
  align-items: center;
  gap: 2px;
}

/* The base icon button, in the frame's quieter ink. */
.pg-block-actions :deep(.pg-iconbtn) {
  position: relative;
  color: var(--pg-block-ink);
}

.pg-block-actions :deep(.pg-iconbtn:hover),
.pg-block-actions :deep(.pg-iconbtn.is-active) {
  background: var(--pg-block-hover);
  color: var(--pg-block-ink-strong);
}

.pg-block-actions :deep(.pg-iconbtn:disabled) {
  background: transparent;
  color: var(--el-text-color-disabled);
}

/* Under a finger the header is 44 high and every action answers on 44 square
   (ui-details 13), without the icons themselves growing. */
@media (max-width: 600px) {
  .pg-block-head {
    height: 44px;
    padding-right: 12px;
  }

  .pg-block-actions {
    gap: 16px;
  }

  .pg-block-actions :deep(.pg-iconbtn)::after {
    content: "";
    position: absolute;
    inset: -8px;
  }
}
</style>

<script setup lang="ts">
import { computed } from "vue";
import { vTip, type TipPlacement, type TipValue } from "./tip";

/**
 * A button that is only an icon (ui-details 35).
 *
 * Two things are not optional. It has a name: `label` is required, becomes the
 * aria-label, and is the hover tip unless `tip` says otherwise — an icon
 * nobody can name is a guess for everyone and nothing at all for a screen
 * reader. And it can be hit: 32 square in a toolbar, never under 28.
 *
 * The icon is the slot. It takes the button's colour and the icon size
 * (16 by default; 14 beside 12px text, 18 in the composer's bar and the
 * top bar).
 *
 * `active` deepens the fill for "this is the open panel" or "this view is
 * on". What that means to a screen reader depends on the control, so the
 * caller says it: aria-pressed, aria-expanded or aria-current pass through.
 */
const props = withDefaults(
  defineProps<{
    label: string;
    size?: 28 | 32;
    iconSize?: 14 | 16 | 18;
    /** The tip's text if it should differ from the label; false for none. */
    tip?: string | false;
    /** A key or chord shown after the tip's text. */
    shortcut?: string;
    tipPlacement?: TipPlacement;
    active?: boolean;
    disabled?: boolean;
  }>(),
  { size: 32, iconSize: 16, tip: undefined, shortcut: undefined, tipPlacement: "top", active: false, disabled: false },
);

const tipValue = computed<TipValue>(() =>
  props.tip === false ? null : { text: props.tip ?? props.label, shortcut: props.shortcut, placement: props.tipPlacement },
);
</script>

<template>
  <button
    v-tip="tipValue"
    type="button"
    class="pg-iconbtn"
    :class="[`pg-iconbtn--${size}`, { 'is-active': active }]"
    :style="{ fontSize: `${iconSize}px` }"
    :aria-label="label"
    :disabled="disabled"
  >
    <!-- The button has its name; the icon is not read out (ui-details 46).
         The wrapper takes no box, so the icon is laid out as before. -->
    <span class="pg-iconbtn__icon" aria-hidden="true"><slot /></span>
  </button>
</template>

<style scoped>
.pg-iconbtn {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  line-height: 1;
  cursor: pointer;
  transition:
    background-color var(--pg-dur-fast) var(--pg-ease),
    color var(--pg-dur-fast) var(--pg-ease),
    transform var(--pg-dur-fast) var(--pg-ease);
}

.pg-iconbtn--28 {
  width: 28px;
  height: 28px;
}

.pg-iconbtn:hover {
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
  transition-duration: 0s;
}

.pg-iconbtn:active:not(:disabled) {
  transform: scale(0.97);
}

.pg-iconbtn.is-active {
  background: var(--el-fill-color);
  color: var(--el-text-color-primary);
}

.pg-iconbtn:disabled {
  background: transparent;
  color: var(--el-text-color-disabled);
  cursor: default;
}

.pg-iconbtn__icon {
  display: contents;
}

/* A raw <svg> in the slot is sized like an icon font glyph would be. */
.pg-iconbtn :slotted(svg) {
  width: 1em;
  height: 1em;
}
</style>

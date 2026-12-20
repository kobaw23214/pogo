<script setup lang="ts">
import { toastStore, type ToastStore } from "./toastStore";
import { Check, Warning } from "@/components/icons/lineIcons";

/**
 * Where the toast is drawn: bottom centre, a dark chip 36 high, one at a time
 * (ui-details 27, 33). It rises 8px with a fade over 180ms and leaves with a
 * 120ms fade; the clock stops while the pointer or focus is on it.
 *
 * Nothing mounts this by hand — toast() mounts one on first use (toast.ts).
 * The store is a prop only so a test can hand it a toast directly.
 *
 * The live region is the host itself, which is always in the document: a
 * region inserted together with its text is not announced by every screen
 * reader, an existing one whose text changes is.
 */
const props = withDefaults(defineProps<{ store?: ToastStore }>(), { store: () => toastStore });
</script>

<template>
  <div
    class="pg-toast-host"
    :role="props.store.current.value?.tone === 'error' ? 'alert' : 'status'"
    :aria-live="props.store.current.value?.tone === 'error' ? 'assertive' : 'polite'"
    aria-atomic="true"
  >
    <Transition name="pg-toast">
      <div
        v-if="props.store.current.value"
        :key="props.store.current.value.id"
        class="pg-toast"
        :class="[`is-${props.store.current.value.tone}`, { 'has-action': props.store.current.value.action }]"
        @pointerenter="props.store.pause()"
        @pointerleave="props.store.resume()"
        @focusin="props.store.pause()"
        @focusout="props.store.resume()"
        @keydown.esc="props.store.dismiss()"
      >
        <Check v-if="props.store.current.value.tone === 'success'" class="pg-toast__icon" />
        <Warning v-else-if="props.store.current.value.tone === 'error'" class="pg-toast__icon" />
        <span class="pg-toast__text">{{ props.store.current.value.message }}</span>
        <button v-if="props.store.current.value.action" type="button" class="pg-toast__action" @click="props.store.act()">
          {{ props.store.current.value.action.label }}
        </button>
      </div>
    </Transition>
  </div>
</template>

<style scoped>
.pg-toast-host {
  position: fixed;
  left: 0;
  right: 0;
  bottom: 24px;
  z-index: var(--pg-z-toast);
  display: flex;
  justify-content: center;
  padding: 0 16px;
  pointer-events: none;
}

.pg-toast {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 36px;
  max-width: min(560px, 100%);
  padding: 8px 12px;
  border-radius: var(--pg-radius-control);
  background: var(--pg-tooltip-bg);
  box-shadow: var(--el-box-shadow);
  color: var(--pg-tooltip-fg);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  pointer-events: auto;
}

.pg-toast.has-action {
  gap: 12px;
  padding: 5px 6px 5px 12px;
}

.pg-toast__icon {
  flex: none;
  width: 16px;
  height: 16px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.5px;
  stroke-linecap: round;
  stroke-linejoin: round;
}

/* The family's line: 1.5 pixels at any size (styles/_icons.scss). */
.pg-toast__icon :is(path, circle) {
  vector-effect: non-scaling-stroke;
}

/* The warning sign is a red the dark chip can carry: the danger colour let
   down with the chip's own text colour, in either mode. */
.pg-toast.is-error .pg-toast__icon {
  stroke: color-mix(in srgb, var(--el-color-danger) 45%, var(--pg-tooltip-fg));
}

.pg-toast__text {
  min-width: 0;
  overflow-wrap: anywhere;
}

.pg-toast__action {
  flex: none;
  height: 26px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: color-mix(in srgb, var(--pg-tooltip-fg) 16%, transparent);
  color: var(--pg-tooltip-fg);
  font: inherit;
  font-weight: 500;
  cursor: pointer;
  transition: background-color var(--pg-dur-fast) var(--pg-ease);
}

.pg-toast__action:hover {
  background: color-mix(in srgb, var(--pg-tooltip-fg) 26%, transparent);
  transition-duration: 0s;
}

/* On the dark chip the accent ring would disappear; the ring is the chip's
   own text colour here. */
.pg-toast__action:focus-visible {
  outline-color: var(--pg-tooltip-fg);
}

.pg-toast-enter-active {
  transition:
    opacity var(--pg-dur-mid) var(--pg-ease),
    transform var(--pg-dur-mid) var(--pg-ease);
}

.pg-toast-leave-active {
  position: absolute;
  transition: opacity var(--pg-dur-fast) var(--pg-ease);
}

.pg-toast-enter-from {
  opacity: 0;
  transform: translateY(8px);
}

.pg-toast-leave-to {
  opacity: 0;
}
</style>

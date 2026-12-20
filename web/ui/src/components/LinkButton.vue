<script setup lang="ts">
/**
 * An action written into a line of text: "显示", "重试", "不再显示".
 *
 * The boards draw these underlined, in the regular ink, 28 high — a thing to
 * do that belongs to the sentence or the row it sits in, and so has no box.
 * It is a button (it does something here), not a link (it goes nowhere).
 * `danger` is for the one that belongs to a line already written in red;
 * `accent` for the one that leads somewhere else — "打开会话" at the end of a
 * row — which the boards draw in the link colour.
 *
 * components/settings draws the same thing as .cfg-link; this is that look as
 * a component, for the pages outside the settings.
 */
withDefaults(defineProps<{ danger?: boolean; accent?: boolean; disabled?: boolean }>(), { danger: false, accent: false, disabled: false });
</script>

<template>
  <button type="button" class="link-btn" :class="{ 'is-danger': danger, 'is-accent': accent }" :disabled="disabled"><slot /></button>
</template>

<style scoped>
.link-btn {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0 4px;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  text-decoration: underline;
  text-underline-offset: 3px;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--pg-dur-fast) var(--pg-ease);
}
.link-btn:hover {
  color: var(--el-text-color-primary);
  transition-duration: 0s;
}
.link-btn.is-danger {
  color: var(--pg-danger-text);
}
.link-btn.is-accent {
  color: var(--pg-accent-text);
}
.link-btn.is-accent:hover {
  color: color-mix(in srgb, var(--pg-accent-text) 80%, var(--el-text-color-primary));
}
.link-btn:disabled {
  color: var(--el-text-color-disabled);
  cursor: default;
}

/* A phone: the target is 44 high, but the box — and so the focus ring — stays
   the words' size, whatever height the page gives it: an invisible margin
   above and below makes up the difference, without moving the line. (Growing
   the box itself drew the ring as a tall capsule across whatever was around
   it.) */
@media (max-width: 600px) {
  .link-btn {
    position: relative;
  }
  .link-btn::before {
    content: "";
    position: absolute;
    top: min(0px, calc((100% - 44px) / 2));
    bottom: min(0px, calc((100% - 44px) / 2));
    left: 0;
    right: 0;
  }
}
</style>

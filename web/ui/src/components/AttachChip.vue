<script setup lang="ts">
import { computed } from "vue";
import { useI18n } from "vue-i18n";
import { Icon } from "@iconify/vue/offline";
import { vTip } from "@/components/base/tip";
import { fileIcon, folderIcon } from "@/components/fileIcons";
import { Close, Warning } from "@/components/icons/lineIcons";

/**
 * One attachment as a small card (ui-details 21): 28 high, radius 8, what it
 * is and its name. It is the same card in the input, where the file waits to
 * be sent, and in the bubble of a message whose files are still going up.
 *
 *   ready       the name; a click on it opens the quick look
 *   uploading   a percentage and a 2px line along the bottom edge — or
 *               "处理中" while the browser is only preparing the file
 *   error       a red edge, a mark, and the reason in a few words; the
 *               whole reason is the tip
 *
 * The name is a button only when it opens something, and the cross is its
 * own button, so both are reachable by keyboard.
 */
const props = withDefaults(
  defineProps<{
    name: string;
    /** "image", "folder", or anything else for a file. */
    kind?: string;
    /** An image's thumbnail, when there is one to show. */
    preview?: string;
    status?: "ready" | "uploading" | "error";
    /** 0–100 while bytes go up; leave out while the file is only being prepared. */
    percent?: number;
    /** A few words on an error card. */
    note?: string;
    /** The whole reason, or anything else worth a tip. */
    tip?: string;
    /** A folder's count: "3", or "2/5" while it goes up. */
    count?: string;
    removable?: boolean;
    /** The name opens a quick look. */
    opens?: boolean;
  }>(),
  { kind: "file", preview: undefined, status: "ready", percent: undefined, note: undefined, tip: undefined, count: undefined, removable: false, opens: false },
);
const emit = defineEmits<{ remove: []; open: [] }>();
const { t } = useI18n();

const shown = computed(() => (props.percent === undefined ? undefined : Math.max(0, Math.min(100, Math.round(props.percent)))));
const state = computed(() => {
  if (props.status === "uploading") return shown.value === undefined ? t("attach.processing") : `${shown.value}%`;
  if (props.status === "error") return props.note ?? "";
  return "";
});
</script>

<template>
  <span class="attach-chip" :class="`is-${status}`" data-testid="attach-chip" :data-status="status">
    <component
      :is="opens ? 'button' : 'span'"
      class="body"
      :type="opens ? 'button' : undefined"
      :aria-label="opens ? t('attach.open', { name }) : undefined"
      v-tip="tip"
      @click="opens && emit('open')"
    >
      <Warning v-if="status === 'error'" class="mark" width="14" height="14" />
      <img v-else-if="kind === 'image' && preview" class="thumb" :src="preview" alt="" />
      <Icon v-else class="kind" :icon="kind === 'folder' ? folderIcon : fileIcon(name)" aria-hidden="true" />
      <span class="name">{{ name }}</span>
      <span v-if="count" class="count">{{ count }}</span>
      <span v-if="state" class="state">{{ state }}</span>
    </component>
    <button v-if="removable" type="button" class="x" :aria-label="t('attach.remove', { name })" v-tip="t('attach.remove', { name })" @click.stop="emit('remove')">
      <Close width="12" height="12" />
    </button>
    <span
      v-if="status === 'uploading' && shown !== undefined"
      class="line"
      role="progressbar"
      :aria-label="t('attach.uploaded', { name, pct: shown })"
      :aria-valuenow="shown"
      aria-valuemin="0"
      aria-valuemax="100"
    ><span :style="{ width: `${shown}%` }" /></span>
  </span>
</template>

<style scoped>
.attach-chip {
  position: relative;
  display: inline-flex;
  align-items: center;
  max-width: 260px;
  height: 28px;
  box-sizing: border-box;
  overflow: hidden;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: var(--el-bg-color);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  white-space: nowrap;
}
.attach-chip.is-error { border-color: var(--el-color-danger); }
.body {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  height: 100%;
  padding: 0 8px;
  border: 0;
  background: none;
  color: inherit;
  font: inherit;
}
.attach-chip:has(.x) .body { padding-right: 2px; }
button.body { cursor: pointer; }
button.body:hover { background: var(--el-fill-color-light); }
button.body:focus-visible,
.x:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: -2px;
}
.mark {
  flex: none;
  color: var(--pg-danger-text);
}
.thumb {
  flex: none;
  width: 18px;
  height: 18px;
  border-radius: 4px;
  object-fit: cover;
}
.kind {
  flex: none;
  width: 16px;
  height: 16px;
}
.name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.count,
.state {
  flex: none;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  font-variant-numeric: tabular-nums;
}
.is-error .state { color: var(--pg-danger-text); }
.x {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 100%;
  padding: 0;
  border: 0;
  background: none;
  color: var(--el-text-color-secondary);
  cursor: pointer;
}
.x:hover {
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
}
/* The 2px line along the bottom edge: how far the bytes have got. */
.line {
  position: absolute;
  right: 0;
  bottom: 0;
  left: 0;
  height: 2px;
  background: transparent;
  pointer-events: none;
}
.line > span {
  display: block;
  height: 100%;
  background: var(--el-color-primary);
  transition: width var(--pg-dur-mid) var(--pg-ease);
}
@media (prefers-reduced-motion: reduce) {
  .line > span { transition: none; }
}
</style>

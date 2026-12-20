<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch, type Component } from "vue";
import { useI18n } from "vue-i18n";
import { At, Copy, Delete, Download, Edit, Upload, View } from "@/components/icons/lineIcons";
import type { WorkspaceFileTarget } from "./workspaceFileActions";

/**
 * A file's menu in the file panel (ui-details 41): the right-click on a row
 * and the row's "更多" open this same list. 打开, 引用到输入框, 下载, 复制路径,
 * then — behind a line — 重命名 and 删除. A folder has no 打开 and offers
 * 上传到这里 instead; a reader of a room's files gets only what does not
 * change anything.
 *
 * Keyboard: it opens with focus on its first row; ↑↓ move and wrap, Enter
 * chooses, Esc and Tab close. The panel puts focus back on the row.
 */
export type FileMenuAction = "open" | "reference" | "download" | "copyPath" | "uploadHere" | "rename" | "delete" | "git";
const props = withDefaults(defineProps<{ target: WorkspaceFileTarget | null; x: number; y: number; referenceable?: boolean; readOnly?: boolean; gitAvailable?: boolean }>(), { referenceable: false, readOnly: false });
const emit = defineEmits<{ close: []; action: [action: FileMenuAction, target: WorkspaceFileTarget] }>();
const { t } = useI18n();
const menu = ref<HTMLElement | null>(null);

const rows = computed(() => {
  const target = props.target;
  if (!target) return [];
  const list: { key: FileMenuAction; label: string; icon?: Component; danger?: boolean; separator?: boolean }[] = [];
  if (!target.dir) list.push({ key: "open", label: t("files.open"), icon: View });
  if (props.referenceable && !target.dir) list.push({ key: "reference", label: t("files.reference") });
  if (!target.dir) list.push({ key: "download", label: t("files.download"), icon: Download });
  list.push({ key: "copyPath", label: t("files.copyPath"), icon: Copy });
  if (target.dir && !props.readOnly) list.push({ key: "uploadHere", label: t("files.uploadHere"), icon: Upload });
  if (target.dir && props.gitAvailable) list.push({ key: "git", label: t("projectGit.manageFolder"), icon: View });
  if (!props.readOnly) {
    list.push({ key: "rename", label: t("files.rename"), icon: Edit, separator: true });
    list.push({ key: "delete", label: t("files.delete"), icon: Delete, danger: true });
  }
  return list;
});
const position = computed(() => ({ left: `${Math.max(8, Math.min(props.x, window.innerWidth - 228))}px`, top: `${Math.max(8, Math.min(props.y, window.innerHeight - (rows.value.length * 36 + 24)))}px` }));
function close() { emit("close"); }
function choose(key: FileMenuAction) { const target = props.target; if (target) emit("action", key, target); }
function outside(event: Event) { if (!menu.value?.contains(event.target as Node)) close(); }
function key(event: KeyboardEvent) {
  if (event.key === "Escape" || event.key === "Tab") { event.preventDefault(); close(); return; }
  if (event.key !== "ArrowDown" && event.key !== "ArrowUp" && event.key !== "Home" && event.key !== "End") return;
  event.preventDefault();
  const buttons = [...menu.value?.querySelectorAll<HTMLButtonElement>("button") || []];
  const index = buttons.indexOf(document.activeElement as HTMLButtonElement);
  const next = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 : (index + (event.key === "ArrowDown" ? 1 : buttons.length - 1)) % buttons.length;
  buttons[next]?.focus();
}
function removeListeners() { window.removeEventListener("pointerdown", outside, true); window.removeEventListener("keydown", key, true); window.removeEventListener("resize", close); window.removeEventListener("scroll", close, true); }
watch(() => props.target, async (target) => {
  removeListeners();
  if (!target) return;
  window.addEventListener("pointerdown", outside, true); window.addEventListener("keydown", key, true); window.addEventListener("resize", close); window.addEventListener("scroll", close, true);
  await nextTick(); menu.value?.querySelector<HTMLButtonElement>("button")?.focus();
});
onBeforeUnmount(removeListeners);
</script>

<template>
  <Teleport to="body">
    <div v-if="target" ref="menu" class="workspace-file-menu" role="menu" :aria-label="target.name" :style="position" @contextmenu.prevent>
      <template v-for="row in rows" :key="row.key">
        <div v-if="row.separator" class="sep" role="separator" />
        <button type="button" role="menuitem" :class="{ danger: row.danger }" :data-action="row.key" @click="choose(row.key)">
          <At v-if="row.key === 'reference'" class="ico" />
          <el-icon v-else class="ico" aria-hidden="true"><component :is="row.icon" /></el-icon>
          <span>{{ row.label }}</span>
        </button>
      </template>
    </div>
  </Teleport>
</template>

<style scoped>
.workspace-file-menu {
  position: fixed;
  z-index: 3600;
  width: 224px;
  padding: 6px;
  box-sizing: border-box;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--el-box-shadow);
  transform-origin: top left;
  animation: file-menu-in var(--pg-dur-fast) var(--pg-ease);
}
@keyframes file-menu-in {
  from { opacity: 0; transform: scale(0.96); }
}
button {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  height: 36px;
  padding: 0 8px;
  border: none;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-primary);
  font: inherit;
  font-size: var(--pg-font-ui);
  text-align: left;
  cursor: pointer;
}
button:hover,
button:focus-visible {
  background: var(--el-fill-color-lighter);
}
/* From the keyboard the row also takes the app's ring, inside the menu's clipped box. */
button:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: -2px;
}
button.danger {
  color: var(--pg-danger-text);
}
.ico {
  flex: none;
  width: 16px;
  height: 16px;
  color: var(--el-text-color-regular);
  font-size: 1rem;
}
button.danger .ico { color: inherit; }
.sep {
  height: 1px;
  margin: 6px 8px;
  background: var(--el-border-color-extra-light);
}
</style>

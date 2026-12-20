<script setup lang="ts">
/**
 * Where an item moves to (ui-details 48): only the folders, as a tree that
 * opens where the item is now. The item itself and the folders under it are
 * not listed, so every row is a place it can go; the one it is in now says
 * so. The dialog around it writes where the item will end up.
 */
import { vTip } from "@/components/base/tip";
import { computed, nextTick, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Book, Check, ChevronDown, ChevronRight, Folder, FolderOpened } from "@/components/icons/lineIcons";
import type { InformationEntry } from "@/api/information";
import { informationDescendants, informationPath } from "@/agent/informationLibrary";
import { informationCanMoveTo, informationMoveInitialExpansion, informationMoveTargetRows } from "./informationMoveTargets";

const props = withDefaults(defineProps<{ entries: readonly InformationEntry[]; movingId: string; currentParent: string; modelValue: string; disabled?: boolean }>(), { disabled: false });
const emit = defineEmits<{ "update:modelValue": [id: string] }>();
const { t } = useI18n();
const expanded = ref<string[]>([]), focused = ref(""), treeElement = ref<HTMLElement>();
/** Folders the item can go into: not itself, nothing under it. */
const excluded = computed(() => informationDescendants(props.entries, props.movingId));
const rows = computed(() => informationMoveTargetRows(props.entries, props.movingId, expanded.value).filter(row => !row.blocked));
/** A folder with somewhere to go inside it shows its arrow; one whose only folder is the item does not. */
const openable = computed(() => new Set(props.entries.filter(entry => entry.kind === "folder" && !excluded.value.has(entry.id)).map(entry => entry.parent_id)));
const visibleIDs = computed(() => ["", ...rows.value.map(row => row.entry.id)]);
const rootValid = computed(() => informationCanMoveTo(props.entries, props.movingId, ""));
function pathLabel(id: string) { return [t("information.root"), ...informationPath(props.entries, id).map(entry => entry.name)].join(" / "); }
watch(() => props.movingId, () => { expanded.value = informationMoveInitialExpansion(props.entries, props.currentParent); focused.value = props.currentParent; }, { immediate: true });
watch(visibleIDs, ids => { if (!ids.includes(focused.value)) focused.value = ids.includes(props.modelValue) ? props.modelValue : ""; });
function select(id: string) {
  if (!props.disabled && informationCanMoveTo(props.entries, props.movingId, id)) emit("update:modelValue", id);
}
function toggle(id: string) {
  if (props.disabled) return;
  expanded.value = expanded.value.includes(id) ? expanded.value.filter(value => value !== id) : [...expanded.value, id];
}
async function focus(id: string) {
  focused.value = id;
  await nextTick();
  if (!props.disabled) Array.from(treeElement.value?.querySelectorAll<HTMLElement>("[role=treeitem]") || []).find(item => item.dataset.targetId === id)?.focus();
}
function onKey(event: KeyboardEvent, id: string) {
  if (props.disabled) return;
  const index = visibleIDs.value.indexOf(id), row = rows.value.find(item => item.entry.id === id), canOpen = !!row && openable.value.has(id);
  if (event.key === "ArrowDown") void focus(visibleIDs.value[Math.min(index + 1, visibleIDs.value.length - 1)] || "");
  else if (event.key === "ArrowUp") void focus(visibleIDs.value[Math.max(index - 1, 0)] || "");
  else if (event.key === "Home") void focus("");
  else if (event.key === "End") void focus(visibleIDs.value[visibleIDs.value.length - 1] || "");
  else if (event.key === "ArrowRight" && canOpen) { if (!row!.expanded) toggle(id); else void focus(visibleIDs.value[index + 1] || id); }
  else if (event.key === "ArrowLeft" && row) { if (canOpen && row.expanded) toggle(id); else void focus(row.entry.parent_id); }
  else if (event.key === "Enter" || event.key === " ") select(id);
  else return;
  event.preventDefault();
}
</script>

<template>
  <div ref="treeElement" class="move-tree" role="tree" :aria-label="t('information.moveTreeLabel')" :aria-disabled="disabled" data-testid="information-move-tree">
    <div class="move-row" :class="{ selected: modelValue === '' }" role="treeitem" :aria-level="1" :aria-selected="modelValue === ''" :aria-disabled="disabled || !rootValid" :tabindex="!disabled && focused === '' ? 0 : -1" data-target-id="" @focus="focused = ''" @click="select('')" @keydown="onKey($event, '')">
      <span class="move-chev" /><el-icon class="move-icon"><Book /></el-icon><span class="move-name">{{ t('information.root') }}</span><span v-if="currentParent === ''" class="move-here">{{ t('information.currentLocation') }}</span><el-icon v-if="modelValue === ''" class="move-check"><Check /></el-icon>
    </div>
    <div v-for="row in rows" :key="row.entry.id" class="move-row" :class="{ selected: modelValue === row.entry.id }" :style="{ '--depth': Math.min(row.depth + 1, 8) }" role="treeitem" :aria-level="row.depth + 2" :aria-expanded="openable.has(row.entry.id) ? row.expanded : undefined" :aria-selected="modelValue === row.entry.id" :aria-disabled="disabled" :tabindex="!disabled && focused === row.entry.id ? 0 : -1" :data-target-id="row.entry.id" v-tip="pathLabel(row.entry.id)" @focus="focused = row.entry.id" @click="select(row.entry.id)" @keydown="onKey($event, row.entry.id)">
      <button v-if="openable.has(row.entry.id)" type="button" class="move-chev" tabindex="-1" :disabled="disabled" :aria-label="`${t(row.expanded ? 'information.collapse' : 'information.expand')} ${row.entry.name}`" @click.stop="toggle(row.entry.id)"><el-icon><ChevronDown v-if="row.expanded" /><ChevronRight v-else /></el-icon></button><span v-else class="move-chev" />
      <el-icon class="move-icon" aria-hidden="true"><FolderOpened v-if="row.expanded" /><Folder v-else /></el-icon><span class="move-name">{{ row.entry.name }}</span><span v-if="currentParent === row.entry.id" class="move-here">{{ t('information.currentLocation') }}</span><el-icon v-if="modelValue === row.entry.id" class="move-check"><Check /></el-icon>
    </div>
  </div>
</template>

<style scoped>
.move-tree {
  max-height: min(42dvh, 360px);
  min-height: 120px;
  overflow: auto;
  padding: 4px;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  background: var(--el-bg-color);
}
.move-row {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  height: 36px;
  padding: 0 8px 0 calc(8px + var(--depth, 0) * 20px);
  border-radius: var(--pg-radius-control);
  color: var(--el-text-color-primary);
  font-size: var(--pg-font-ui);
  line-height: var(--pg-line-ui);
  cursor: pointer;
  outline: none;
}
.move-row:hover { background: var(--el-fill-color-light); }
.move-row.selected { background: var(--el-fill-color); font-weight: 500; }
.move-row[aria-disabled="true"] { cursor: not-allowed; }
.move-row:focus-visible, .move-chev:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.move-chev { flex: none; display: inline-grid; place-items: center; width: 14px; height: 14px; padding: 0; border: 0; border-radius: var(--pg-radius-tag); background: transparent; color: var(--el-text-color-secondary); font-size: 0.875rem; cursor: pointer; }
.move-icon { flex: none; width: 16px; height: 16px; font-size: 1rem; color: var(--el-text-color-secondary); }
.move-name { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.move-here { flex: none; padding: 0 6px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-tag); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 400; }
.move-check { flex: none; width: 16px; height: 16px; font-size: 1rem; color: var(--el-text-color-primary); }
@media (max-width: 520px) {
  .move-row { height: 44px; }
}
</style>

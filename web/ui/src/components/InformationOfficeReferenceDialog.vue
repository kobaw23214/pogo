<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { getLocale } from "@/i18n";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Close, Document, Expand, Fold, Lock, Refresh, Search } from "@/components/icons/lineIcons";
import { PgButton } from "@/components/base";
import { Icon } from "@iconify/vue/offline";
import { informationApi, type InformationEntry } from "@/api/information";
import type { OfficeReferenceSnapshot } from "@/api/types";
import { fileIcon } from "./fileIcons";
import InformationOfficeViewer from "./InformationOfficeViewer.vue";
import OfficeReference from "./OfficeReference.vue";

const props = withDefaults(defineProps<{ modelValue: boolean; disabled?: boolean; error?: string }>(), { disabled: false, error: "" });
const emit = defineEmits<{ "update:modelValue": [value: boolean]; select: [value: OfficeReferenceSnapshot] }>();
const { t } = useI18n();
const entries = ref<InformationEntry[]>([]), query = ref(""), listLoading = ref(false), listError = ref("");
const chosen = ref<InformationEntry | null>(null), selected = ref<OfficeReferenceSnapshot | null>(null), viewerError = ref("");
const filesCollapsed = ref(false), viewerVersion = ref(0), detailsOpen = ref(false);
let listSequence = 0, disposed = false, listController: AbortController | undefined;
const files = computed(() => entries.value.filter(entry => entry.kind === "file" && entry.file && /\.(?:docx|xlsx)$/i.test(entry.file.name)).sort((a, b) => a.name.localeCompare(b.name, getLocale())));
const visibleFiles = computed(() => files.value.filter(entry => entry.name.toLocaleLowerCase().includes(query.value.trim().toLocaleLowerCase())));
const viewerKey = computed(() => chosen.value ? `${chosen.value.id}:${chosen.value.version}:${viewerVersion.value}` : "");
const canInsert = computed(() => !props.disabled && !!selected.value);
function folderPath(entry: InformationEntry) {
  const names: string[] = [], seen = new Set<string>(); let parent = entry.parent_id;
  while (parent && !seen.has(parent) && seen.size < 32) { seen.add(parent); const folder = entries.value.find(value => value.id === parent); if (!folder) break; names.unshift(folder.name); parent = folder.parent_id; }
  return names.join(" / ");
}
async function loadList() {
  const ticket = ++listSequence; listController?.abort(); const controller = new AbortController(); listController = controller; listLoading.value = true; listError.value = "";
  try { const result = await informationApi.tree(controller.signal); if (!disposed && ticket === listSequence && props.modelValue) entries.value = result.entries; }
  catch (value) { if (!disposed && ticket === listSequence && !controller.signal.aborted) listError.value = value instanceof Error ? value.message : t("informationOffice.unavailable"); }
  finally { if (!disposed && ticket === listSequence) listLoading.value = false; }
}
function choose(entry: InformationEntry) {
  if (props.disabled || !props.modelValue || !files.value.some(value => value.id === entry.id && value.version === entry.version)) return;
  if (chosen.value?.id === entry.id && chosen.value.version === entry.version && !viewerError.value) return;
  chosen.value = entry; selected.value = null; detailsOpen.value = false; viewerError.value = ""; viewerVersion.value++;
  if (typeof window !== "undefined" && window.innerWidth < 760) filesCollapsed.value = true;
}
function acceptSelection(snapshot: OfficeReferenceSnapshot, key: string) {
  if (!props.modelValue || props.disabled || key !== viewerKey.value || !chosen.value || snapshot.information?.entry_id !== chosen.value.id || snapshot.information.version !== chosen.value.version || !snapshot.text.trim() || snapshot.dirty) return;
  selected.value = JSON.parse(JSON.stringify(snapshot)) as OfficeReferenceSnapshot;
  detailsOpen.value = false;
}
function failed(message: string, key: string) { if (props.modelValue && key === viewerKey.value) viewerError.value = message; }
function retry() { if (props.disabled || !chosen.value) return; viewerError.value = ""; selected.value = null; viewerVersion.value++; }
function insert() { if (canInsert.value && selected.value) emit("select", JSON.parse(JSON.stringify(selected.value)) as OfficeReferenceSnapshot); }
function close(value: boolean) { if (!props.disabled) emit("update:modelValue", value); }
watch(() => props.modelValue, open => {
  chosen.value = null; selected.value = null; viewerError.value = ""; detailsOpen.value = false; viewerVersion.value++;
  if (open) { query.value = ""; filesCollapsed.value = false; void loadList(); }
  else { ++listSequence; listController?.abort(); }
}, { immediate: true, flush: "sync" });
onBeforeUnmount(() => { disposed = true; ++listSequence; listController?.abort(); });
</script>

<template>
  <el-dialog :model-value="modelValue" :title="t('informationOffice.title')" width="calc(100vw - 24px)" top="12px" class="information-office-dialog" append-to-body :close-on-click-modal="false" :close-on-press-escape="!disabled" :show-close="!disabled" @update:model-value="close">
    <div class="office-workspace" :class="{ 'files-collapsed': filesCollapsed }" data-testid="information-office-workspace">
      <aside v-show="!filesCollapsed" class="office-files">
        <header><strong>{{ t('informationOffice.files') }}</strong><span>{{ files.length }}</span><button type="button" :disabled="disabled" data-testid="office-files-collapse" v-tip="t('informationOffice.collapseFiles')" :aria-label="t('informationOffice.collapseFiles')" @click="filesCollapsed = true"><el-icon><Fold /></el-icon></button></header>
        <el-input v-model="query" clearable :placeholder="t('informationOffice.search')" :prefix-icon="Search" :disabled="disabled" />
        <div class="office-file-list"><p v-if="listLoading" class="office-state" role="status">{{ t('information.loading') }}</p><div v-else-if="listError" class="office-state office-error" role="alert">{{ listError }}<PgButton variant="text" size="sm" @click="loadList">{{ t('informationOffice.retry') }}</PgButton></div><div v-else-if="!files.length" class="office-state"><el-icon class="office-state-icon"><Document /></el-icon><strong>{{ t('informationOffice.empty') }}</strong><span>{{ t('informationOffice.emptyHint') }}</span></div><p v-else-if="!visibleFiles.length" class="office-state">{{ t('informationOffice.noResults') }}</p>
          <button v-for="entry in visibleFiles" :key="entry.id" type="button" class="office-file" :data-testid="`office-file-${entry.id}`" :class="{ active: chosen?.id === entry.id }" :aria-current="chosen?.id === entry.id ? 'true' : undefined" :disabled="disabled" v-tip="entry.name" @click="choose(entry)"><Icon :icon="fileIcon(entry.file?.name || entry.name)" aria-hidden="true" /><span><strong>{{ entry.name }}</strong><small>{{ folderPath(entry) || t('information.root') }} · {{ t('information.version', { n: entry.version }) }}</small></span></button>
        </div>
      </aside>
      <section class="office-main">
        <InformationOfficeViewer v-if="modelValue && chosen" :key="viewerKey" :entry-id="chosen.id" :version="chosen.version" :disabled="disabled" @reference="acceptSelection($event, viewerKey)" @error="failed($event, viewerKey)">
          <template #lead><button v-if="filesCollapsed" type="button" class="office-files-toggle" data-testid="office-files-expand" :disabled="disabled" @click="filesCollapsed = false"><el-icon><Expand /></el-icon>{{ t('informationOffice.files') }}</button><strong class="office-doc">{{ chosen.name }}</strong><span class="office-doc-version">{{ t('information.version', { n: chosen.version }) }}</span></template>
          <template #error><PgButton :disabled="disabled" @click="retry"><template #icon><Refresh /></template>{{ t('informationOffice.retry') }}</PgButton></template>
        </InformationOfficeViewer>
        <div v-else class="office-state office-main-state"><el-icon class="office-state-icon"><Document /></el-icon><strong>{{ t('informationOffice.choose') }}</strong><span>{{ t('informationOffice.chooseHint') }}</span></div>
      </section>
    </div>
    <section v-if="selected" class="office-selection" data-testid="office-selected-card" :class="{ expanded: detailsOpen }" aria-live="polite">
      <div class="office-selection-row"><span class="office-selection-status">{{ t('informationOffice.selected') }}</span><div class="office-selection-card"><OfficeReference :office="selected" /></div><button type="button" class="office-details-toggle" :aria-expanded="detailsOpen" @click="detailsOpen = !detailsOpen">{{ t(detailsOpen ? 'informationOffice.hideDetails' : 'informationOffice.showDetails') }}</button><button type="button" class="office-selection-clear" :disabled="disabled" :aria-label="t('informationOffice.clearSelection')" v-tip="t('informationOffice.clearSelection')" @click="selected = null; detailsOpen = false"><el-icon><Close /></el-icon></button></div>
      <pre v-if="detailsOpen">{{ selected.text }}</pre>
    </section>
    <p v-if="props.error" class="office-parent-error office-error" role="alert">{{ props.error }}</p>
    <template #footer><div class="office-footer"><span><el-icon><Lock /></el-icon>{{ t('informationOffice.savedHint') }}</span><div><PgButton :disabled="disabled" @click="close(false)">{{ t('informationOffice.cancel') }}</PgButton><PgButton variant="solid" data-testid="office-insert-selection" :disabled="!canInsert" @click="insert">{{ t('informationOffice.insert') }}</PgButton></div></div></template>
  </el-dialog>
</template>

<style scoped>
/* "从 Word 或 Excel 里引用一段" (ui-details 48): the files at the left, the
   document with what to do and 引用选区 above it, what is chosen under it,
   and the one sentence about what is referenced in the footer. */
.office-workspace { display: grid; grid-template-columns: 260px minmax(0, 1fr); flex: 1; min-height: 0; overflow: hidden; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-card); background: var(--el-bg-color); transition: grid-template-columns var(--pg-dur-mid) var(--pg-ease); }
.office-workspace.files-collapsed { grid-template-columns: minmax(0, 1fr); }
.office-files { display: flex; flex-direction: column; gap: 10px; min-height: 0; padding: 12px; border-right: 1px solid var(--el-border-color-extra-light); background: var(--el-bg-color-page); }
.office-files > header { display: flex; align-items: center; gap: 6px; min-height: 28px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.office-files > header > strong { font-weight: 600; }
.office-files > header > span { color: var(--el-text-color-secondary); }
.office-files > header > button { display: flex; align-items: center; justify-content: center; width: 28px; height: 28px; margin-left: auto; border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--el-text-color-secondary); cursor: pointer; }
.office-files > header > button:hover { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
.office-file-list { flex: 1; min-height: 0; overflow: auto; margin: 0 -4px; padding: 0 4px; }
.office-file { display: flex; align-items: center; gap: 10px; width: 100%; min-height: 52px; margin-bottom: 2px; padding: 6px 10px; border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--el-text-color-primary); text-align: left; cursor: pointer; transition: background var(--pg-dur-fast) var(--pg-ease); }
.office-file:hover { background: var(--el-fill-color-light); }
.office-file.active { background: var(--el-fill-color); }
.office-file:disabled { cursor: default; opacity: .65; }
.office-file > svg { flex: none; width: 18px; height: 18px; }
.office-file > span { display: flex; flex-direction: column; min-width: 0; }
.office-file strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 400; }
.office-file.active strong { font-weight: 500; }
.office-file small { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.office-file:focus-visible, .office-files > header > button:focus-visible, .office-files-toggle:focus-visible, .office-details-toggle:focus-visible, .office-selection-clear:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.office-main { display: flex; flex-direction: column; min-width: 0; min-height: 0; }
.office-doc { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 500; }
.office-doc-version { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.office-files-toggle { display: flex; flex: none; align-items: center; gap: 6px; height: 28px; padding: 0 10px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: var(--el-text-color-regular); font: inherit; font-size: var(--pg-font-aux); cursor: pointer; }
.office-state { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 4px; padding: 28px 12px; text-align: center; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.office-state-icon { width: 32px; height: 32px; margin-bottom: 6px; padding: 7px; box-sizing: border-box; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: 1.125rem; }
.office-state > strong { color: var(--el-text-color-primary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 600; }
.office-main-state { flex: 1; min-height: 0; }
.office-main-state > strong { font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); }
.office-main-state > span { max-width: 26rem; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.office-error { color: var(--pg-danger-text); }
.office-selection { flex: none; max-height: 26dvh; overflow: auto; margin-top: 8px; }
.office-selection-row { display: flex; align-items: center; gap: 8px; min-width: 0; min-height: 44px; padding: 0 6px 0 12px; border: 1px solid var(--el-border-color-lighter); border-radius: var(--pg-radius-control); background: var(--el-bg-color); }
.office-selection-status { flex: none; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 500; }
.office-selection-card { flex: 1 1 auto; min-width: 0; }
.office-selection-card :deep(.office-reference) { max-width: 100%; margin: 0; padding: 0; border: 0; background: transparent; font-size: var(--pg-font-aux); }
.office-details-toggle { flex: none; height: 28px; padding: 0 8px; border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--pg-accent-text); font: inherit; font-size: var(--pg-font-aux); cursor: pointer; }
.office-selection-clear { display: flex; flex: none; align-items: center; justify-content: center; width: 28px; height: 28px; border: 0; border-radius: var(--pg-radius-control); background: transparent; color: var(--el-text-color-secondary); cursor: pointer; }
.office-selection-clear:hover, .office-details-toggle:hover { background: var(--el-fill-color-light); }
.office-selection pre { max-height: 15dvh; margin: 8px 0 0; overflow: auto; padding: 8px 10px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); font: var(--pg-font-note)/1.6 var(--el-font-family-monospace, monospace); white-space: pre-wrap; overflow-wrap: anywhere; }
.office-parent-error { margin: 6px 0 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.office-footer { display: flex; align-items: center; justify-content: space-between; gap: 20px; width: 100%; }
.office-footer > span { display: flex; align-items: center; gap: 6px; min-width: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); text-align: left; }
.office-footer > div { display: flex; flex: none; align-items: center; gap: 8px; }
@media (max-width: 760px) {
  .office-workspace { grid-template-columns: 200px minmax(0, 1fr); }
  .office-files { padding: 10px 8px; }
}
@media (max-width: 600px) {
  .office-workspace:not(.files-collapsed) { grid-template-columns: minmax(0, 1fr); }
  .office-workspace:not(.files-collapsed) > .office-main { display: none; }
  .office-footer > span { display: none; }
  .office-footer { justify-content: flex-end; }
}
@media (prefers-reduced-motion: reduce) { .office-workspace { transition: none; } }
</style>
<style>
.information-office-dialog.el-dialog{height:calc(100dvh - 24px);margin:12px auto;display:flex;flex-direction:column;padding:14px 16px 12px;max-width:none;border-radius:var(--pg-radius-card)}.information-office-dialog>.el-dialog__header{flex:none;margin-right:0;padding:0 36px 10px 2px}.information-office-dialog>.el-dialog__body{flex:1;min-height:0;display:flex;flex-direction:column;padding:0}.information-office-dialog>.el-dialog__footer{flex:none;padding:10px 0 0}@media(max-width:600px){.information-office-dialog.el-dialog{width:100vw!important;height:100dvh;margin:0!important;border-radius:0;padding:10px}.information-office-dialog>.el-dialog__header{padding-bottom:8px}.information-office-dialog>.el-dialog__footer{padding-top:8px}}
</style>

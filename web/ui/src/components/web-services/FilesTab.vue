<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, useId, watch } from "vue";
import { formatSize } from "@/agent/fileRows";
import { failureCode, failureText } from "@/api/webServiceErrors";
import { webUnitsApi, type UnitFile } from "@/api/webUnits";
import { PgButton, PgIconButton, confirmAction } from "@/components/base";
import { ChevronRight, Close, Document, Fail, Folder, FolderOpened, Search } from "@/components/icons/lineIcons";
import FileView from "./FileView.vue";
import WorkspaceOpen from "./WorkspaceOpen.vue";
import { openInWorkspace, openingOf } from "./workspaceOpening";
import SaveVersionDialog from "./SaveVersionDialog.vue";
import { MANIFEST, fileRows, foldersOf, foundFiles, type FileNode } from "./fileTree";
import { keepsFiles, versionNamer, type ServiceItem } from "./model";
import { useServiceWords } from "./useServiceWords";
import { useVersions } from "./useVersions";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * The files of a version (ui-details 52): a tree as on 41 and 47, rows of 32,
 * the manifest first. Which version is chosen at the top left; a file opens in
 * its place. Editing opens the conversation workspace.
 */
const props = defineProps<{ item: ServiceItem; file?: string; tools: string }>();
const panel = useWebServicesPanelState();
const { say, versionWord, locale } = useServiceWords();
/** What opening it in the workspace ran into, from here or from its 更多 (66): said under the bar, with the folders to choose from. */
const opening = computed(() => openingOf(panel.sessionId.value, props.item.id));
const openFolder = (folder: string) => void openInWorkspace({ sessionId: () => panel.sessionId.value, can: () => panel.canOpenWorkspace.value, open: panel.openWorkspace, say }, props.item.id, folder);
const uid = useId();
const { versions, loaded, loading: listing, error: versionsError, load: loadVersions } = useVersions(() => props.item);
/** The versions that have files to show: one that keeps only its record, or only its name, has none (pogo/webunit/records.go). */
const withFiles = computed(() => versions.value.filter(keepsFiles));
const place = computed(() => panel.place.value.kind === "unit" && panel.place.value.id === props.item.id ? panel.place.value : undefined);
const latest = computed(() => props.item.latest);
/**
 * Versions the address named whose files the server said are gone (410 VERSION_RECORD_ONLY) before the list could:
 * as ones that are not there, by service and number, until the list is there to say what is kept of each.
 */
const refused = ref<string[]>([]);
const refusedHere = (n: number) => refused.value.includes(`${props.item.id}\n${n}`);
/** What is shown where none is asked for: the one in use, else the newest. */
const fallback = computed(() => props.item.version || latest.value);
/** The version on show: the one asked for, else the one in use. One whose files are gone is as one that is gone. */
const number = computed(() => {
  const asked = place.value?.version;
  if (asked && (loaded.value ? withFiles.value.some(version => version.number === asked) : !refusedHere(asked))) return asked;
  return fallback.value;
});
/** What a version is called (versionLabel.ts), and the one on show. */
const named = computed(() => versionNamer(props.item, versions.value));
const numberLabel = computed(() => named.value(number.value));
const options = computed(() => {
  const list = withFiles.value.map(version => ({ value: version.number, label: version.current ? say("versionCurrent", { n: named.value(version.number) }) : versionWord(named.value(version.number)) }));
  return list.length || !number.value ? list : [{ value: number.value, label: versionWord(numberLabel.value) }];
});
const show = (value: number) => panel.go({ kind: "unit", id: props.item.id, tab: "files", version: value, ...(props.file ? { file: props.file } : {}) });
const openFile = (path: string) => panel.go({ kind: "unit", id: props.item.id, tab: "files", version: number.value, file: path });

// ── the files ───────────────────────────────────────────────────────────────
const files = shallowRef<UnitFile[]>([]), filesOf = ref(0), error = ref("");
let ticket = 0, controller: AbortController | undefined;
/** A refusal held back while another asking for the list is under way (the panel asks again when the service changes): that list decides. */
let held: { mine: number; wanted: number; text: string } | undefined;
async function load() {
  const wanted = number.value;
  if (!wanted) return;
  const mine = ++ticket, abort = new AbortController();
  controller?.abort(); controller = abort; error.value = ""; held = undefined;
  try { const answer = await webUnitsApi.files(props.item.id, wanted, abort.signal); if (mine === ticket) { files.value = answer.files ?? []; filesOf.value = wanted; } }
  catch (cause) {
    if (mine !== ticket || abort.signal.aborted) return;
    // The one the address names keeps only its record, or its name, by now. Not the one in use itself: that is said.
    const gone = failureCode(cause) === "VERSION_RECORD_ONLY" && wanted === place.value?.version && wanted !== fallback.value;
    // Before the list is there (back from one of its files, say): it is gone as the list will say, and the one in use is
    // shown, without a word of the refusal.
    if (gone && !loaded.value) { refused.value = [...refused.value, `${props.item.id}\n${wanted}`]; return; }
    // The list came before its files were let go, and offers it still: it is asked for again, and leaves it out, so that it
    // is not offered any more and the one in use is shown. Where it still offers it, or cannot be had, the refusal is said.
    if (gone) {
      await loadVersions();
      if (mine !== ticket || number.value !== wanted) return;
      // Overtaken by another asking for the list: said only if that list, too, still offers it or cannot be had.
      if (listing.value) { held = { mine, wanted, text: failureText(cause) }; return; }
    }
    error.value = failureText(cause);
  }
}
watch(() => [props.item.id, number.value].join("\n"), () => void load(), { immediate: true });
watch(listing, now => {
  const was = held;
  if (now || !was) return;
  held = undefined;
  if (was.mine === ticket && number.value === was.wanted) error.value = was.text;
});
onBeforeUnmount(() => { ticket++; controller?.abort(); });

const open = ref(new Set<string>()), focusPath = ref("");
const query = ref(""), searching = ref(false);
const searchInput = ref<HTMLInputElement | null>(null), searchButton = ref<InstanceType<typeof PgIconButton> | null>(null), tree = ref<HTMLElement | null>(null);
const rows = computed(() => fileRows(files.value, open.value));
const found = computed(() => foundFiles(files.value, query.value));
const tabPath = computed(() => rows.value.some(row => row.path === focusPath.value) ? focusPath.value : rows.value[0]?.path ?? "");
const total = computed(() => files.value.reduce((sum, file) => sum + file.size, 0));
const toggle = (path: string, to = !open.value.has(path)) => { const next = new Set(open.value); if (to) next.add(path); else next.delete(path); open.value = next; };
function activate(row: FileNode) { if (row.kind === "dir") toggle(row.path); else openFile(row.path); }
function openSearch() { searching.value = true; void nextTick(() => searchInput.value?.focus()); }
function closeSearch(back = true) { query.value = ""; searching.value = false; if (back) void nextTick(() => (searchButton.value?.$el as HTMLElement | undefined)?.focus()); }
function onSearchKey(event: KeyboardEvent) { if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); closeSearch(); } }
function focusRow(path: string) { focusPath.value = path; void nextTick(() => tree.value?.querySelector<HTMLElement>(`[data-path="${CSS.escape(path)}"]`)?.focus()); }
function onTreeKey(event: KeyboardEvent) {
  if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey) return;
  const path = (event.target as HTMLElement).closest<HTMLElement>("[data-path]")?.dataset.path;
  const at = rows.value.findIndex(row => row.path === path), row = rows.value[at];
  if (!row) return;
  const move = event.key === "ArrowDown" ? at + 1 : event.key === "ArrowUp" ? at - 1 : event.key === "Home" ? 0 : event.key === "End" ? rows.value.length - 1 : -2;
  if (move !== -2) { event.preventDefault(); if (rows.value[move]) focusRow(rows.value[move].path); return; }
  if (event.key === "ArrowRight") { event.preventDefault(); if (row.kind === "dir") { if (!open.value.has(row.path)) toggle(row.path, true); else if (rows.value[at + 1]?.level === row.level + 1) focusRow(rows.value[at + 1].path); } }
  else if (event.key === "ArrowLeft") { event.preventDefault(); if (row.kind === "dir" && open.value.has(row.path)) toggle(row.path, false); else if (row.parent) focusRow(row.parent); }
  else if (event.key === "Enter" || event.key === " ") { event.preventDefault(); activate(row); }
}
// Back from a file: its folders are open and its row has focus.
watch(() => props.file, async (now, before) => {
  if (now) { open.value = new Set([...open.value, ...foldersOf(now)]); focusPath.value = now; return; }
  if (!before || typeof document === "undefined") return;
  await nextTick();
  if (document.activeElement && document.activeElement !== document.body && document.activeElement.isConnected) return;
  focusRow(before);
}, { immediate: true });

// ── what was changed here ───────────────────────────────────────────────────
const drafts = computed(() => panel.drafts.value[props.item.id]);
const changedPaths = computed(() => Object.keys(drafts.value?.files ?? {}));
const newest = computed(() => number.value > 0 && number.value === latest.value);
// Old in-memory drafts can still be recovered as a version. The panel no longer creates drafts.
const saving = ref(false);
function clear() { const all = { ...panel.drafts.value }; delete all[props.item.id]; panel.drafts.value = all; }
async function dropAll() {
  const n = changedPaths.value.length;
  if (await confirmAction({ title: say("files.dropQuestion", { n }, n), body: say("files.dropBody"), confirm: say("files.drop"), cancel: say("cancel"), danger: true, sheet: true })) clear();
}
function stored() { clear(); panel.go({ kind: "unit", id: props.item.id, tab: "versions" }); }
</script>

<template>
  <div class="files" data-testid="web-service-files">
    <FileView v-if="file" :key="file" class="fill" :unit-id="item.id" :number="number" :path="file" :tools="tools" :draft="number === drafts?.base ? drafts?.files[file] : undefined" />
    <template v-else>
      <div class="bar">
        <el-select class="which" :model-value="number" :aria-label="say('files.which')" :disabled="!options.length" data-testid="web-service-files-version" @update:model-value="show"><el-option v-for="option in options" :key="option.value" :value="option.value" :label="option.label" /></el-select>
        <span class="gap" />
        <WorkspaceOpen :unit-id="item.id" quiet />
        <PgIconButton ref="searchButton" :size="28" :label="say('files.find')" :active="searching" :aria-pressed="searching" :disabled="!files.length" data-testid="web-service-files-search" @click="searching ? closeSearch() : openSearch()"><Search /></PgIconButton>
      </div>
      <div v-if="opening.problem || opening.choices.length" class="opening" data-testid="web-service-files-opening">
        <span v-if="opening.problem" class="opening-problem" role="alert">{{ opening.problem }}</span>
        <PgButton v-for="path in opening.choices" :key="path" size="sm" :disabled="opening.busy" @click="openFolder(path)">{{ path }}</PgButton>
      </div>
      <div v-if="searching" class="search">
        <Search class="search-icon" aria-hidden="true" />
        <input ref="searchInput" v-model="query" class="search-input" type="search" :placeholder="say('files.findPlaceholder')" :aria-label="say('files.find')" @keydown="onSearchKey" />
        <PgIconButton :size="28" :label="say('clearSearch')" @click="closeSearch()"><Close /></PgIconButton>
      </div>
      <div v-if="(error || !loaded && versionsError) && filesOf !== number" class="state" role="alert"><Fail class="state-fail" /><p class="state-body">{{ error || versionsError }}</p><PgButton @click="load(); loadVersions()">{{ say('retry') }}</PgButton></div>
      <div v-else-if="!number" class="state"><p class="state-body">{{ say('files.none') }}</p></div>
      <div v-else-if="filesOf !== number" class="scroll" role="status" :aria-label="say('loading')" />
      <div v-else class="scroll">
        <ul v-if="query.trim()" class="found">
          <li v-for="entry in found" :key="entry.path"><button type="button" class="row" @click="openFile(entry.path)"><span class="chev" /><Document class="kind" aria-hidden="true" /><span class="name">{{ entry.path }}</span><span class="end">{{ formatSize(entry.size, locale) }}</span></button></li>
          <li v-if="!found.length" class="none">{{ say('noMatch', { query: query.trim() }) }}</li>
        </ul>
        <div v-else ref="tree" class="tree" role="tree" :aria-label="say('files.tree', { n: numberLabel })" :aria-describedby="`${uid}-hint`" @keydown="onTreeKey">
          <div v-for="row in rows" :key="row.path" class="row" role="treeitem" :tabindex="row.path === tabPath ? 0 : -1" :aria-level="row.level" :aria-expanded="row.kind === 'dir' ? open.has(row.path) : undefined" :data-path="row.path" :style="{ paddingLeft: `${8 + (row.level - 1) * 20}px` }" data-testid="web-service-file-row" @click="activate(row)" @focus="focusPath = row.path">
            <ChevronRight v-if="row.kind === 'dir'" class="chev" :class="{ open: open.has(row.path) }" aria-hidden="true" /><span v-else class="chev" />
            <component :is="row.kind === 'dir' ? (open.has(row.path) ? FolderOpened : Folder) : Document" class="kind" aria-hidden="true" />
            <span class="name">{{ row.name }}</span>
            <span v-if="row.path === MANIFEST" class="tag">{{ say('files.manifest') }}</span>
            <span v-if="newest && drafts?.files[row.path] !== undefined" class="tag changed">{{ say('files.changedTag') }}</span>
            <span class="end">{{ row.kind === 'dir' ? row.files : formatSize(row.file!.size, locale) }}</span>
          </div>
        </div>
      </div>
      <footer v-if="changedPaths.length" class="foot tall"><span class="foot-text">{{ say('files.unsaved', { n: changedPaths.length }, changedPaths.length) }}</span><PgButton variant="text" @click="dropAll">{{ say('files.drop') }}</PgButton><PgButton variant="solid" data-testid="web-service-files-save" @click="saving = true">{{ say('files.saveAs', { n: item.nextLabel }) }}</PgButton></footer>
      <footer v-else-if="filesOf === number && files.length" class="foot"><span class="foot-text">{{ [say('versions.files', { n: files.length }, files.length), formatSize(total, locale)].join(' · ') }}</span></footer>
      <span :id="`${uid}-hint`" class="pg-sr-only">{{ say('files.keys') }}</span>
    </template>
    <SaveVersionDialog v-if="changedPaths.length" :item="item" :open="saving" :base="drafts?.base ?? latest" :files="drafts?.files ?? {}" :builds="item.unit?.builds ?? false" @close="saving = false" @stored="stored" />
  </div>
</template>

<style scoped>
.files { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.fill { flex: 1 1 auto; min-height: 0; }
.bar { flex: none; display: flex; align-items: center; gap: 4px; height: 44px; padding: 0 8px 0 12px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.bar :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-secondary); }
.which { flex: none; width: 168px; }
.which :deep(.el-select__selected-item) { color: var(--el-text-color-primary); }
.which :deep(.el-select__wrapper) { min-height: 28px; padding: 0 10px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); border-radius: var(--pg-radius-control); }
.gap { flex: 1 1 auto; }
/* What opening it in the workspace ran into: a line of its own under the bar, the folders to choose after it. */
.opening { flex: none; display: flex; flex-wrap: wrap; align-items: center; gap: 6px 8px; padding: 8px 8px 8px 12px; border-bottom: 1px solid var(--el-border-color-extra-light); }
.opening-problem { flex: 1 0 100%; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.search { flex: none; display: flex; align-items: center; gap: 8px; height: 40px; padding: 0 8px 0 12px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.search:focus-within { box-shadow: inset 0 -2px 0 var(--pg-accent-line); }
.search-icon { flex: none; width: 16px; height: 16px; color: var(--el-text-color-secondary); }
.search-input { flex: 1 1 auto; min-width: 0; height: 28px; padding: 0; border: 0; outline: 0; background: transparent; color: var(--el-text-color-primary); font: inherit; }
.search-input::-webkit-search-cancel-button { display: none; }
.scroll { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 4px 0; }
.found { margin: 0; padding: 0; list-style: none; }
.none { padding: 8px 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.row { display: flex; align-items: center; gap: 6px; width: 100%; min-height: 32px; padding: 0 12px 0 8px; box-sizing: border-box; border: 0; background: none; color: var(--el-text-color-primary); font: inherit; text-align: left; cursor: pointer; user-select: none; }
.row:hover { background: var(--el-fill-color-light); }
.row:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.chev { flex: 0 0 14px; width: 14px; height: 14px; color: var(--el-text-color-secondary); transition: transform var(--pg-dur-fast) var(--pg-ease); }
.chev.open { transform: rotate(90deg); }
.kind { flex: 0 0 16px; width: 16px; height: 16px; color: var(--el-text-color-regular); }
.name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tag { flex: none; margin-left: 2px; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; }
.tag.changed { background: var(--pg-accent-wash); color: var(--pg-accent-text); }
.end { flex: none; margin-left: auto; padding-left: 8px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.foot { flex: none; display: flex; align-items: center; gap: 8px; height: 36px; padding: 0 12px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.foot.tall { height: 52px; padding: 0 12px 0 16px; }
.foot-text { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.state { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 200px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-body { max-width: 280px; margin: 8px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
@media (max-width: 599px) {
  .bar { height: 52px; padding-right: 4px; }
  .bar :deep(.pg-iconbtn), .search :deep(.pg-iconbtn) { width: 44px; height: 44px; }
  .which :deep(.el-select__wrapper) { min-height: 44px; }
  .search { height: 48px; padding-right: 4px; }
  .row { min-height: 44px; }
}
@media (forced-colors: active) { .row:hover { outline: 1px solid CanvasText; outline-offset: -1px; } }
</style>

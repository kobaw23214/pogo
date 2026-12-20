<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { Icon } from "@iconify/vue/offline";
import { At, ChevronDown, ChevronRight, ChevronUp, Folder, FolderOpened, More } from "@/components/icons/lineIcons";
import { api } from "@/api/client";
import type { FileEntry } from "@/api/types";
import { PgBreathingDot, PgIconButton, vTip } from "@/components/base";
import { formatMoment, formatRelativeShort } from "@/agent/timeText";
import { PAGE, bigFolderCount, folderMarked, formatSize, listedEntries, type FileMark } from "@/agent/fileRows";
import { fileIcon } from "./fileIcons";
import { sortEntries, toggleSort, treeCache, treeExpanded, treeLoadError, treeSort } from "./fileTreeStore";
import type { WorkspaceFileTarget } from "./workspaceFileActions";

/**
 * The workspace file tree (ui-details 41): lazy and recursive. Listings,
 * expansion and errors live in fileTreeStore, so collapsing a folder neither
 * refetches nor forgets what was open inside it.
 *
 * A row is 32 high and each level indents 20. A folder opens in place. The
 * time is how long ago ("2 分钟前", "周一"), the exact one on hover. A file the
 * Agent touched in this conversation carries a mark after its name: a dot
 * for changed, "新" for created, the breathing dot while it is being written.
 * Hovering a row (or reaching it with the keyboard) swaps its size and time
 * for two buttons: put it in the message, and the row's menu — the same one
 * a right-click opens.
 *
 * Names that start with a dot are left out unless asked for, and a folder
 * lists a hundred entries at a time.
 *
 * Keyboard: each row is a stop; ↑↓ move between rows, → opens a folder and
 * ← closes it (or goes to the folder a row is in), Enter opens a file.
 */
const props = withDefaults(defineProps<{
  /** workspace-relative directory this node lists; "" is the root. */
  path: string;
  depth: number;
  /** The file being previewed, for the current-row fill. */
  selected?: string;
  marks?: ReadonlyMap<string, FileMark>;
  showHidden?: boolean;
  /** The folder a drag is over, highlighted with where the drop lands. */
  dropTarget?: string | null;
  /** Offer "put it in the message" on each row. */
  referenceable?: boolean;
}>(), { selected: "", marks: () => new Map(), showHidden: false, dropTarget: null, referenceable: false });
const emit = defineEmits<{
  open: [string];
  directory: [path: string];
  context: [target: WorkspaceFileTarget, x: number, y: number];
  reference: [path: string];
  /** The listing of the root, for the panel's footer. */
  listed: [counts: { shown: number; hidden: number; hiddenFolders: number }];
}>();

const { t, locale } = useI18n();

const entries = ref<FileEntry[] | null>(null);
const truncated = ref(false);
// loading is the first fetch (nothing to show yet); refreshing is a path
// switch — the old listing stays on screen, dimmed, until the new one lands.
const loading = ref(false);
const refreshing = ref(false);
const limit = ref(PAGE);

const listing = computed(() => listedEntries(entries.value ? sortEntries(entries.value, treeSort.key, treeSort.asc) : [], props.showHidden));
const shown = computed(() => listing.value.shown.slice(0, limit.value));
const more = computed(() => Math.max(0, listing.value.shown.length - limit.value));

// The panel's last line counts the outermost level; a folder's own row uses
// its child's count to say how many it holds once that is more than a page.
watch(listing, (value) => emit("listed", { shown: value.shown.length, hidden: value.hidden, hiddenFolders: value.hiddenFolders }), { immediate: true });
const childCounts = reactive(new Map<string, number>());
/** How many a folder holds, when it is open and holds more than one page lists: its row says that instead of its time (board 41). */
const bigCount = (e: FileEntry): number => bigFolderCount(e.dir && treeExpanded.has(childPath(e.name)), childCounts.get(e.name));

async function load() {
  const cached = treeCache.get(props.path);
  if (cached) {
    entries.value = cached;
    treeLoadError.delete(props.path);
    return;
  }
  if (entries.value === null) loading.value = true;
  else refreshing.value = true;
  treeLoadError.delete(props.path);
  try {
    const res = await api.files(props.path);
    treeCache.set(props.path, res.entries);
    entries.value = res.entries;
    truncated.value = !!res.truncated;
  } catch (e) {
    treeLoadError.set(props.path, e instanceof Error ? e.message : String(e));
  } finally {
    loading.value = false;
    refreshing.value = false;
  }
}

onMounted(load);
// Only the root node's path ever changes (the panel re-roots it to the
// session's workspace); child nodes are keyed to their own fixed path.
watch(() => props.path, () => { limit.value = PAGE; void load(); });

function childPath(name: string): string {
  return props.path === "" || props.path === "." ? name : `${props.path}/${name}`;
}

function toggle(e: FileEntry, open?: boolean) {
  const p = childPath(e.name);
  const isOpen = treeExpanded.has(p);
  if (open === undefined ? isOpen : !open) treeExpanded.delete(p);
  else treeExpanded.add(p);
  emit("directory", treeExpanded.has(p) ? p : props.path);
}

function click(e: FileEntry) {
  if (!e.dir) emit("open", childPath(e.name));
  else toggle(e);
}

function target(e: FileEntry): WorkspaceFileTarget {
  return { ...e, path: childPath(e.name) };
}

function context(event: MouseEvent, entry: FileEntry) {
  event.preventDefault(); event.stopPropagation();
  emit("context", target(entry), event.clientX, event.clientY);
}

function moreMenu(event: MouseEvent, entry: FileEntry) {
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect();
  emit("context", target(entry), rect.left, rect.bottom + 4);
}

/** The rows of the whole tree, in screen order, for the arrow keys. */
function rows(from: HTMLElement): HTMLElement[] {
  const root = from.closest(".tree-root") ?? from.closest(".tree");
  return Array.from(root?.querySelectorAll<HTMLElement>(".node") ?? []);
}

function onKey(event: KeyboardEvent, e: FileEntry) {
  const row = event.currentTarget as HTMLElement;
  if (event.key === "ArrowDown" || event.key === "ArrowUp") {
    event.preventDefault();
    const all = rows(row), at = all.indexOf(row);
    all[at + (event.key === "ArrowDown" ? 1 : -1)]?.focus();
  } else if (event.key === "ArrowRight" && e.dir) {
    event.preventDefault();
    if (!treeExpanded.has(childPath(e.name))) toggle(e, true);
    else { const all = rows(row); all[all.indexOf(row) + 1]?.focus(); }
  } else if (event.key === "ArrowLeft") {
    event.preventDefault();
    if (e.dir && treeExpanded.has(childPath(e.name))) toggle(e, false);
    else row.closest(".tree")?.parentElement?.closest(".subtree")?.previousElementSibling?.querySelector<HTMLElement>(".node")?.focus();
  } else if (event.key === "Home" || event.key === "End") {
    event.preventDefault();
    const all = rows(row);
    all[event.key === "Home" ? 0 : all.length - 1]?.focus();
  }
}

// Eight from the panel's edge, twenty more a level (board 41). Kept as a
// variable so the row a file is dragged onto, which sits six in from the
// edges, can keep its content where it was.
const indent = (extra = 0) => ({ "--indent": `${8 + props.depth * 20 + extra}px` });
const markOf = (e: FileEntry): FileMark | "inside" | null => {
  const p = childPath(e.name);
  const mark = props.marks.get(p);
  if (mark) return mark;
  return e.dir && !treeExpanded.has(p) && folderMarked(p, props.marks) ? "inside" : null;
};
// A date in this list always carries its year (2026 年 11 月 3 日), this year's too.
const when = (e: FileEntry) => (e.mtime_ms ? formatRelativeShort(e.mtime_ms, Date.now(), locale.value, { year: "always" }) : "");
const whenFull = (e: FileEntry) => (e.mtime_ms ? formatMoment(e.mtime_ms, locale.value) : "");
</script>

<template>
  <div class="tree" :class="{ refreshing, 'tree-root': depth === 0 }" role="group">
    <div v-if="!entries && loading" class="hint" :style="indent()" role="status">{{ t("common.loading") }}</div>
    <button v-else-if="!entries && treeLoadError.has(path)" type="button" class="hint err" :style="indent()" @click="load">
      {{ t("files.loadFailed") }}
    </button>
    <template v-else-if="entries">
      <!-- Column headers sit at the root only; nested levels indent, so their
           rows cannot line up under a header anyway. Sticky so a long listing
           keeps them visible. -->
      <div v-if="depth === 0" class="colhead">
        <button type="button" class="cell hname" :class="{ on: treeSort.key === 'name' }" :aria-pressed="treeSort.key === 'name'" @click="toggleSort('name')">
          {{ t("files.colName") }}
          <el-icon v-if="treeSort.key === 'name'" class="arrow" aria-hidden="true"><ChevronUp v-if="treeSort.asc" /><ChevronDown v-else /></el-icon>
        </button>
        <button type="button" class="cell hsize" :class="{ on: treeSort.key === 'size' }" :aria-pressed="treeSort.key === 'size'" @click="toggleSort('size')">
          {{ t("files.colSize") }}
          <el-icon v-if="treeSort.key === 'size'" class="arrow" aria-hidden="true"><ChevronUp v-if="treeSort.asc" /><ChevronDown v-else /></el-icon>
        </button>
        <button type="button" class="cell htime" :class="{ on: treeSort.key === 'time' }" :aria-pressed="treeSort.key === 'time'" @click="toggleSort('time')">
          {{ t("files.colTime") }}
          <el-icon v-if="treeSort.key === 'time'" class="arrow" aria-hidden="true"><ChevronUp v-if="treeSort.asc" /><ChevronDown v-else /></el-icon>
        </button>
      </div>
      <template v-for="e in shown" :key="e.name">
        <div
          class="row"
          :class="{ active: !e.dir && selected === childPath(e.name), dropping: e.dir && dropTarget === childPath(e.name) }"
          :data-path="childPath(e.name)"
          :data-dir="e.dir ? '1' : undefined"
        >
          <button
            type="button"
            class="node"
            :style="indent()"
            :aria-expanded="e.dir ? treeExpanded.has(childPath(e.name)) : undefined"
            :data-testid="`file-row-${childPath(e.name)}`"
            @click="click(e)"
            @keydown="onKey($event, e)"
            @contextmenu="context($event, e)"
          >
            <el-icon v-if="e.dir" class="chev" :class="{ open: treeExpanded.has(childPath(e.name)) }" aria-hidden="true"><ChevronRight /></el-icon>
            <span v-else class="chev" aria-hidden="true" />
            <!-- Folders in the line family, as the shortcuts and the library draw them; a file keeps its type's icon. -->
            <FolderOpened v-if="e.dir && treeExpanded.has(childPath(e.name))" class="kind" aria-hidden="true" data-folder="open" />
            <Folder v-else-if="e.dir" class="kind" aria-hidden="true" data-folder="closed" />
            <Icon v-else class="kind" aria-hidden="true" :icon="fileIcon(e.name)" />
            <span class="name">{{ e.name }}</span>
            <span v-if="markOf(e) === 'new'" class="mark-new">{{ t("files.markNew") }}</span>
            <span v-else-if="markOf(e) === 'writing'" class="mark-dot"><PgBreathingDot :size="6" :label="t('files.markWriting')" /></span>
            <span v-else-if="markOf(e) === 'changed' || markOf(e) === 'inside'" v-tip="t(markOf(e) === 'inside' ? 'files.markInside' : 'files.markChanged')" class="mark-changed" role="img" :aria-label="t(markOf(e) === 'inside' ? 'files.markInside' : 'files.markChanged')" />
            <span v-if="dropTarget === childPath(e.name) && e.dir" class="drop-note">{{ t("files.dropHere", { folder: e.name }) }}</span>
            <span v-else-if="bigCount(e)" class="count">{{ t("files.count", { n: bigCount(e) }, bigCount(e)) }}</span>
            <template v-else>
              <span class="size">{{ e.dir ? "" : formatSize(e.size, locale) }}</span>
              <span v-tip="whenFull(e)" class="time">{{ when(e) }}</span>
            </template>
          </button>
          <span class="acts">
            <PgIconButton v-if="referenceable && !e.dir" :size="28" :icon-size="16" :label="t('files.referenceNamed', { name: e.name })" :tip="t('files.reference')" @click="emit('reference', childPath(e.name))">
              <At />
            </PgIconButton>
            <PgIconButton :size="28" :icon-size="16" :label="t('files.moreNamed', { name: e.name })" :tip="t('files.more')" aria-haspopup="menu" @click="moreMenu($event, e)"><More /></PgIconButton>
          </span>
        </div>
        <div v-if="e.dir && treeExpanded.has(childPath(e.name))" class="subtree">
          <FileTree
            :path="childPath(e.name)"
            :depth="depth + 1"
            :selected="selected"
            :marks="marks"
            :show-hidden="showHidden"
            :drop-target="dropTarget"
            :referenceable="referenceable"
            @open="emit('open', $event)"
            @directory="emit('directory', $event)"
            @context="(item, x, y) => emit('context', item, x, y)"
            @reference="emit('reference', $event)"
            @listed="(counts) => childCounts.set(e.name, counts.shown)"
          />
        </div>
      </template>
      <div v-if="more" class="hint page" :style="indent(20)">
        <span>{{ t("files.listedFirst", { n: limit }) }}</span>
        <button type="button" class="link" @click="limit += PAGE">{{ t("files.listMore", { n: Math.min(PAGE, more) }) }}</button>
      </div>
      <div v-else-if="truncated" class="hint" :style="indent(20)">{{ t("files.serverCapped", { n: entries.length }) }}</div>
      <div v-if="!shown.length && depth > 0" class="hint" :style="indent(20)">{{ t("files.emptyFolder") }}</div>
    </template>
  </div>
</template>

<style scoped lang="scss">
.tree {
  font-size: var(--pg-font-aux);
  line-height: var(--pg-line-aux);
  transition: opacity var(--pg-dur-fast) var(--pg-ease);

  /* A path switch (workspace change) keeps the old listing, dimmed, until
     the new one arrives — no blank "加载中" between workspaces. */
  &.refreshing {
    opacity: 0.35;
  }
}

/* Column header row, 32 high: the name over the names, size and time over
   their columns. */
.colhead {
  position: sticky;
  top: 0;
  z-index: 1;
  display: flex;
  align-items: center;
  height: 32px;
  /* The list starts four under the heads. */
  margin-bottom: 4px;
  padding: 0 12px 0 34px;
  background: var(--el-bg-color);
  border-bottom: 1px solid var(--el-border-color-extra-light);
}

.cell {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 1.75rem; /* in rem, like its words (ui-details 46) */
  padding: 0;
  border: 0;
  border-radius: var(--pg-radius-tag);
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-note);
  cursor: pointer;

  &:hover {
    color: var(--el-text-color-primary);
  }

  /* The column the list is sorted by: the regular ink, a little heavier. */
  &.on {
    color: var(--el-text-color-regular);
    font-weight: 500;
  }

  /* It can be pressed again, to turn the order round: it answers the pointer
     like the other two. */
  &.on:hover {
    color: var(--el-text-color-primary);
  }
}

.hname { flex: 1; min-width: 0; }
.hsize, .htime { justify-content: flex-end; font-variant-numeric: tabular-nums; }
.hsize { flex: 0 0 3.25rem; }
.htime { flex: 0 0 7.5rem; margin-left: 6px; }
.arrow { font-size: var(--pg-font-note); }

/* A row runs from one edge of the panel to the other: so does what is behind
   it when it is pointed at or open. */
.row {
  position: relative;
  display: flex;
  align-items: center;

  /* Keyboard focus, not a click: a row clicked with the mouse would keep its
     buttons showing after the pointer has moved on. */
  &:hover,
  &:has(:focus-visible) {
    background: var(--el-fill-color-light);
  }

  /* The file that is open: a shade deeper, its name a little heavier, what
     is beside it in the regular ink. */
  &.active {
    background: var(--el-fill-color);

    .name { font-weight: 500; }
    .kind { color: var(--el-text-color-primary); }
    .size, .time { color: var(--el-text-color-regular); }
  }

  /* Where a drag will land: the row lights up, six in from the edges, and
     says so. Its content stays where it was. */
  &.dropping {
    margin: 0 6px;
    border-radius: var(--pg-radius-control);
    background: var(--pg-accent-wash);
    outline: 2px solid var(--el-color-primary);
    outline-offset: -2px;

    .node { padding-left: calc(var(--indent) - 6px); padding-right: 6px; }
    .chev, .kind { color: var(--pg-accent-text); }
    .name { font-weight: 500; }
  }
}

.node {
  flex: 1 1 auto;
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  height: 32px;
  padding: 0 12px 0 var(--indent);
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;

  /* Inside the row: the list scrolls, and a ring outside it would be cut. */
  &:focus-visible {
    outline-offset: -2px;
  }
}

.chev {
  flex: 0 0 14px;
  width: 14px;
  font-size: 0.875rem;
  color: var(--el-text-color-secondary);
  transition: transform var(--pg-dur-fast) var(--pg-ease);

  &.open {
    transform: rotate(90deg);
  }
}

span.chev {
  display: inline-block;
}

.kind {
  flex: 0 0 auto;
  width: 16px;
  height: 16px;
  color: var(--el-text-color-regular);
}

.name {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--el-text-color-primary);
}

.mark-changed {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--el-color-primary);
}
.mark-dot {
  flex: none;
  display: inline-flex;
}
.mark-new {
  flex: none;
  padding: 0 6px;
  border-radius: var(--pg-radius-tag);
  background: var(--el-color-success-light-9);
  color: var(--pg-success-text);
  font-size: var(--pg-font-note);
  font-weight: 500;
  line-height: 1.125rem;
}

.size,
.time,
.count {
  flex: 0 0 auto;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
  text-align: right;
}

/* Fifty-two and a hundred and twenty at the default text size, the row's own
   six between them; in rem, because they hold text that grows (ui-details 46).
   The time is that wide since its dates carry the year: the widest, Chinese
   "2026 年 10 月 10 日", measures 113 (it was 72 and broke a year onto two). */
.size {
  width: 3.25rem;
  margin-left: auto;
}

.time {
  width: 7.5rem;
  white-space: nowrap;
}

/* A big folder's row: how many it holds, where its time would be. */
.count {
  margin-left: auto;
  white-space: nowrap;
}

.drop-note {
  margin-left: auto;
  color: var(--pg-accent-text);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  white-space: nowrap;
}

/* The row's two buttons take the place of its size and time while the row is
   hovered or reached from the keyboard. They stay in the tab order right
   after their row and show the moment one of them takes focus, so Tab from a
   row lands on them (ui-details 45: a hover-only button appears when its row
   has focus); a row clicked with the mouse does not keep them showing. */
.acts {
  position: absolute;
  right: 8px;
  top: 4px;
  display: flex;
  align-items: center;
  gap: 6px;
  opacity: 0;
  pointer-events: none;
  transition: opacity var(--pg-dur-fast) var(--pg-ease);
}
/* Twenty-four square in a row of thirty-two, with a 16 icon (board 41). */
.acts :deep(.pg-iconbtn) {
  width: 24px;
  height: 24px;
  border-radius: var(--pg-radius-tag);
}
.row:hover .acts,
.row:has(:focus-visible) .acts,
.acts:focus-within {
  opacity: 1;
  pointer-events: auto;
}
.row:hover :is(.size, .time, .count),
.row:has(:focus-visible) :is(.size, .time, .count),
.row:has(.acts:focus-within) :is(.size, .time, .count) {
  visibility: hidden;
}

/* A line of the list that is not a file: "只列了前 100 项", an empty folder,
   a listing that did not load. The list's own size, lined up with the icons
   beside it. */
.hint {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  min-height: 32px;
  padding: 0 12px 0 var(--indent);
  border: 0;
  background: transparent;
  color: var(--el-text-color-secondary);
  font: inherit;
  text-align: left;

  &.err {
    color: var(--pg-danger-text);
    cursor: pointer;
  }
}

.link {
  height: 28px;
  padding: 0;
  border: 0;
  background: none;
  color: var(--el-text-color-regular);
  font: inherit;
  text-decoration: underline;
  text-underline-offset: 3px;
  cursor: pointer;

  &:hover {
    color: var(--el-text-color-primary);
  }
}

@media (max-width: 600px) {
  .node { height: 44px; }
  .acts { top: 0; }
  .acts :deep(.pg-iconbtn) { width: 44px; height: 44px; }
}

/* A touch screen has nothing to hover with, and a phone's long press does not
   always open the menu: each row keeps its "更多", which holds everything the
   row can do (引用到输入框 included), in the place of its time. */
@media (hover: none) {
  .acts {
    opacity: 1;
    pointer-events: auto;
  }
  .acts > :not(:last-child) { display: none; }
  .time,
  .htime { visibility: hidden; }
  /* Hidden, the time keeps only the room "更多" needs: the width it had before
     its dates carried the year, so the names do not lose any. */
  .time { width: 4.5rem; }
  .htime { flex-basis: 4.5rem; }
}
</style>

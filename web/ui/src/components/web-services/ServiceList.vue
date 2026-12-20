<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from "vue";
import { failureText } from "@/api/webServiceErrors";
import { navigateStudio } from "@/api/platform";
import { settingsPathForTab } from "@/agent/studioPresentation";
import { ChevronLeft, ChevronRight, Close, Fail, Import, More as MoreIcon, Plus, Search, Server } from "@/components/icons/lineIcons";
import { PgButton, PgIconButton, PgMenu, type PgMenuEntry } from "@/components/base";
import LinkButton from "@/components/LinkButton.vue";
import ServiceRow from "./ServiceRow.vue";
import KeptCard from "./KeptCard.vue";
import { webUnitsApi, type KeptAsk } from "@/api/webUnits";
import WorkspaceOpen from "./WorkspaceOpen.vue";
import { runningCount, type ServiceItem } from "./model";
import { useServiceActions, useServiceDialogs } from "./useServiceActions";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * The list of the Web services panel (ui-details 50): the Agent's standing
 * services, and under them the ones that go with this conversation, and those
 * whose Agent is gone.
 *
 * Keyboard: the whole list is one stop. ↑ ↓ Home End move between the rows,
 * Enter goes into a service, Space opens its page, → goes to the buttons at
 * the row's end and ← or Esc back, Shift+F10 or the menu key opens 更多.
 */
defineProps<{ phone: boolean }>();
const emit = defineEmits<{ close: [] }>();
const panel = useWebServicesPanelState(), dialogs = useServiceDialogs(), actions = useServiceActions();
// The new services this Agent asked for while nobody could be asked: read when the list is shown.
const creates = ref<KeptAsk[]>([]);
async function loadCreates() {
  const agent = panel.agentId.value;
  if (!agent || panel.unitSupport.value !== "on") { creates.value = []; return; }
  try { creates.value = (await webUnitsApi.createAsks(agent)).asks ?? []; } catch { /* the list stands without them */ }
}
watch([() => panel.agentId.value, () => panel.shown.value, () => panel.unitSupport.value, () => panel.units.value.length], () => { if (panel.shown.value) void loadCreates(); }, { immediate: true });
const { say } = useServiceWords();
const uid = useId();

/** More than this many and the list can be searched (ui-details 50). */
const SEARCH_FROM = 9;
const query = ref(""), searching = ref(false), focusKey = ref("");
const searchInput = ref<HTMLInputElement | null>(null), searchButton = ref<InstanceType<typeof PgIconButton> | null>(null), list = ref<HTMLElement | null>(null);
const rows = new Map<string, InstanceType<typeof ServiceRow>>();

const wanted = computed(() => query.value.trim().toLocaleLowerCase());
const availableShared = computed(() => panel.room.value ? [] : panel.sharedUnits.value);
const shared = computed(() => availableShared.value.filter(unit => unit.name.toLocaleLowerCase().includes(wanted.value)));
const matches = (item: ServiceItem) => !wanted.value || item.name.toLocaleLowerCase().includes(wanted.value);
const units = computed(() => panel.unitItems.value.filter(matches));
const sites = computed(() => panel.siteItems.value.filter(matches));
/** Those whose Agent is gone, folded away: they are nobody's work here, until one is moved to this Agent. */
const detached = computed(() => panel.detachedItems.value.filter(matches));
const unfolded = ref(false);
const unfoldedNow = computed(() => unfolded.value || !!wanted.value);
const shown = computed(() => [...units.value, ...sites.value, ...(unfoldedNow.value ? detached.value : [])]);
const tabKey = computed(() => shown.value.some(item => item.key === focusKey.value) ? focusKey.value : shown.value[0]?.key ?? "");
const searchable = computed(() => panel.items.value.length + availableShared.value.length >= SEARCH_FROM);
watch(searchable, can => { if (!can) closeSearch(false); });

// ── what there is to show ───────────────────────────────────────────────────
const unitsKnown = computed(() => panel.unitsLoaded.value || panel.unitSupport.value === "off" || panel.unitSupport.value === "absent");
const sitesKnown = computed(() => !panel.sessionId.value || panel.sites.listed.value || panel.sites.unavailable.value || !!panel.sites.error.value);
const hasItems = computed(() => panel.items.value.length + availableShared.value.length > 0);
const failed = computed(() => !hasItems.value && (!!panel.unitsFailure.value || !!panel.sites.error.value && !panel.sites.unavailable.value && panel.unitSupport.value !== "on"));
const loading = computed(() => !hasItems.value && !failed.value && panel.support.value !== "off" && (!unitsKnown.value || !sitesKnown.value));
const empty = computed(() => !hasItems.value && !failed.value && !loading.value && panel.support.value !== "off");
/** The list is there and the last look for it failed. */
const stale = computed(() => hasItems.value && (!!panel.unitsFailure.value || panel.sites.stale.value));
const failure = computed(() => panel.unitsFailure.value ? failureText(panel.unitsFailure.value) : panel.sites.error.value);

// The outline of rows only for a wait worth showing one for (31).
const outlined = ref(false);
let outline: ReturnType<typeof setTimeout> | undefined;
watch(loading, waiting => {
  clearTimeout(outline);
  if (waiting) outline = setTimeout(() => { outlined.value = true; }, 300);
  else outlined.value = false;
}, { immediate: true });
onBeforeUnmount(() => clearTimeout(outline));

const footer = computed(() => {
  if (loading.value) return outlined.value ? say("list.loading") : "";
  const units = panel.unitItems.value, counted = units.length ? units : panel.siteItems.value;
  if (!counted.length) return "";
  return [say(units.length ? "list.count" : "list.countHere", { n: counted.length }, counted.length), say("list.running", { n: runningCount(counted) }, runningCount(counted))].join(" · ");
});
function retry() { void panel.load(); void panel.sites.refresh(); }

// ── the bar ─────────────────────────────────────────────────────────────────
const fullTip = computed(() => panel.quotaFull.value ? say("reason.quotaServices", { current: panel.quota.value?.current ?? "", limit: panel.quota.value?.limit ?? "" }) : "");
const barMenu = computed<PgMenuEntry[]>(() => [{ key: "search", label: say("search"), icon: Search }]);
function openSearch() { searching.value = true; void nextTick(() => searchInput.value?.focus()); }
function closeSearch(back = true) {
  query.value = ""; searching.value = false;
  if (back) void nextTick(() => ((searchButton.value?.$el as HTMLElement | undefined) ?? null)?.focus());
}
function onSearchKey(event: KeyboardEvent) {
  if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); closeSearch(); }
  else if (event.key === "ArrowDown" && shown.value.length) { event.preventDefault(); focusRow(shown.value[0].key); }
}

// ── the rows, by keyboard ───────────────────────────────────────────────────
const rowOf = (key: string) => list.value?.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"]`) ?? null;
const mainOf = (key: string) => rowOf(key)?.querySelector<HTMLElement>(".main") ?? null;
function focusRow(key: string) { focusKey.value = key; void nextTick(() => mainOf(key)?.focus()); }
/** The row a service's page was entered from takes focus again. */
function focusItem(key: string): boolean {
  const target = mainOf(key) ?? mainOf(tabKey.value);
  if (!target) return false;
  focusKey.value = key;
  target.focus();
  return true;
}
function setRow(key: string, value: unknown) { if (value) rows.set(key, value as InstanceType<typeof ServiceRow>); else rows.delete(key); }
function onKey(event: KeyboardEvent) {
  if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey) return;
  const target = event.target as HTMLElement, row = target.closest<HTMLElement>("[data-key]");
  if (!row) return;
  const key = row.dataset.key ?? "", item = panel.itemOf(key), at = shown.value.findIndex(other => other.key === key);
  if (!item || at < 0) return;
  if (!target.classList.contains("main")) {
    // At the row's end.
    const buttons = [...row.querySelectorAll<HTMLElement>(".acts button:not([disabled])")], index = buttons.indexOf(target);
    if (event.key === "ArrowLeft" || event.key === "Escape") { event.preventDefault(); event.stopPropagation(); if (event.key === "ArrowLeft" && index > 0) buttons[index - 1].focus(); else mainOf(key)?.focus(); }
    else if (event.key === "ArrowRight" && index >= 0 && index < buttons.length - 1) { event.preventDefault(); buttons[index + 1].focus(); }
    return;
  }
  const move = event.key === "ArrowDown" ? at + 1 : event.key === "ArrowUp" ? at - 1 : event.key === "Home" ? 0 : event.key === "End" ? shown.value.length - 1 : -2;
  if (move !== -2) { event.preventDefault(); if (move >= 0 && move < shown.value.length) focusRow(shown.value[move].key); return; }
  if (event.key === "ArrowRight") { event.preventDefault(); row.querySelector<HTMLElement>(".acts button:not([disabled])")?.focus(); }
  else if (event.key === " ") { event.preventDefault(); actions.open(item); }
  else if (event.key === "ContextMenu" || event.key === "F10" && event.shiftKey) { event.preventDefault(); row.querySelector<HTMLElement>(".acts .more")?.focus(); rows.get(key)?.openMenu(); }
}

// ── a package dropped on the list (53) ──────────────────────────────────────
const dropping = ref(false);
let depth = 0;
const takes = (event: DragEvent) => panel.canCreate.value && !!event.dataTransfer && [...event.dataTransfer.types].includes("Files");
function onDragEnter(event: DragEvent) { if (!takes(event)) return; event.preventDefault(); depth++; dropping.value = true; }
function onDragOver(event: DragEvent) { if (!takes(event)) return; event.preventDefault(); if (event.dataTransfer) event.dataTransfer.dropEffect = "copy"; }
function onDragLeave() { depth = Math.max(0, depth - 1); if (!depth) dropping.value = false; }
function onDrop(event: DragEvent) {
  if (!takes(event)) return;
  event.preventDefault(); depth = 0; dropping.value = false;
  const file = event.dataTransfer?.files?.[0];
  if (file) dialogs.importPackage(file);
}

defineExpose({ focusItem });
</script>

<template>
  <section class="service-list" :class="{ phone }" @dragenter="onDragEnter" @dragover="onDragOver" @dragleave="onDragLeave" @drop="onDrop">
    <header class="head">
      <PgIconButton v-if="phone" class="back" :size="32" :icon-size="18" :label="say('backToChat')" data-testid="web-services-close" @click="emit('close')"><ChevronLeft /></PgIconButton>
      <Server v-else class="head-icon" aria-hidden="true" />
      <h2 class="title">{{ say('title') }}</h2>
      <span class="gap" />
      <template v-if="!failed">
        <PgIconButton v-if="searchable && !phone" ref="searchButton" :size="28" :label="say('search')" :active="searching" :aria-pressed="searching" data-testid="web-services-search-toggle" @click="searching ? closeSearch() : openSearch()"><Search /></PgIconButton>
        <template v-if="panel.canCreate.value">
          <PgIconButton :size="phone ? 32 : 28" :icon-size="phone ? 18 : 16" :label="say('importPackage')" data-testid="web-services-import" @click="dialogs.importPackage()"><Import /></PgIconButton>
          <PgIconButton :size="phone ? 32 : 28" :icon-size="phone ? 18 : 16" :label="say('create')" :tip="fullTip || say('create')" :aria-disabled="panel.quotaFull.value || undefined" data-testid="web-services-create" @click="!panel.quotaFull.value && dialogs.create()"><Plus /></PgIconButton>
        </template>
        <PgMenu v-if="searchable && phone" :items="barMenu" :label="say('more')" :sheet="say('title')" :cancel-label="say('cancel')" placement="bottom-end" @select="openSearch">
          <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" :size="32" :icon-size="18" :label="say('more')"><MoreIcon /></PgIconButton></template>
        </PgMenu>
      </template>
      <PgIconButton v-if="!phone" :size="28" :label="say('close')" data-testid="web-services-close" @click="emit('close')"><Close /></PgIconButton>
    </header>
    <div v-if="searching" class="search-row">
      <Search class="search-icon" aria-hidden="true" />
      <input ref="searchInput" v-model="query" class="search-input" type="search" :placeholder="say('searchPlaceholder')" :aria-label="say('search')" data-testid="web-services-search" @keydown="onSearchKey" />
      <PgIconButton :size="28" :label="say('clearSearch')" @click="closeSearch()"><Close /></PgIconButton>
    </div>

    <div ref="list" class="body" @keydown="onKey">
      <p v-if="panel.notice.value" class="line" role="status" data-testid="web-services-notice">{{ panel.notice.value }}</p>
      <p v-if="stale" class="line" role="status">{{ say('list.stale') }}<LinkButton @click="retry">{{ say('retry') }}</LinkButton></p>
      <!-- A new service the Agent asked for while nobody was there: it has no row yet, so it comes first (board 60（二）H). -->
      <div v-if="creates.length && panel.support.value !== 'off'" class="creates" data-testid="web-services-create-asks">
        <KeptCard v-for="ask in creates" :key="ask.id" :ask="ask" :agent-name="panel.agentName.value" place="panel" @decided="loadCreates(); panel.loadSoon()" />
      </div>

      <div v-if="panel.support.value === 'off'" class="state" data-testid="web-services-off">
        <span class="state-mark"><Server /></span>
        <strong class="state-title">{{ say('list.offTitle') }}</strong>
        <p class="state-body">{{ say(panel.admin.value ? 'list.offAdmin' : 'list.offUser') }}</p>
        <PgButton v-if="panel.admin.value" @click="navigateStudio(settingsPathForTab('general'))">{{ say('list.offAction') }}</PgButton>
      </div>
      <div v-else-if="loading" class="skeleton" role="status" :aria-label="say('list.loading')">
        <template v-if="outlined">
          <div v-for="(widths, index) in [[96, 190], [72, 160], [120, 204], [84, 172]]" :key="index" class="skeleton-row" aria-hidden="true">
            <span class="skeleton-dot" /><span class="skeleton-lines"><span :style="{ width: `${widths[0]}px` }" /><span :style="{ width: `${widths[1]}px` }" /></span>
          </div>
        </template>
      </div>
      <div v-else-if="failed" class="state" role="alert" data-testid="web-services-failed">
        <Fail class="state-fail" />
        <strong class="state-title">{{ say('list.failedTitle') }}</strong>
        <p class="state-body">{{ say('list.failedBody', { reason: failure }) }}</p>
        <PgButton @click="retry">{{ say('retry') }}</PgButton>
      </div>
      <div v-else-if="empty" class="state" data-testid="web-services-empty">
        <span class="state-mark"><Server /></span>
        <strong class="state-title">{{ say('list.emptyTitle') }}</strong>
        <p class="state-body">{{ say(panel.canCreate.value ? 'list.emptyBody' : panel.olderPlatform.value ? 'list.emptyOlder' : 'list.emptyHere') }}</p>
        <div v-if="panel.canCreate.value" class="state-acts">
          <PgButton variant="solid" data-testid="web-services-create-empty" @click="dialogs.create()">{{ say('create') }}</PgButton>
          <PgButton data-testid="web-services-import-empty" @click="dialogs.importPackage()">{{ say('importPackage') }}</PgButton>
        </div>
      </div>
      <p v-else-if="searching && !shown.length && !shared.length" class="line">{{ say('noMatch', { query: query.trim() }) }}<LinkButton @click="query = ''; searchInput?.focus()">{{ say('clearSearch') }}</LinkButton></p>
      <div v-else>
        <ul v-if="units.length" class="rows" role="list" :aria-label="say('list.label')">
          <ServiceRow v-for="item in units" :ref="value => setRow(item.key, value)" :key="item.key" :item="item" :phone="phone" :tabindex="item.key === tabKey ? 0 : -1" :hint-id="`${uid}-hint`" @enter="panel.openItem(item)" @focus="focusKey = item.key" />
        </ul>
        <section v-if="shared.length" data-testid="web-services-shared">
          <h3 class="group">{{ say("workspace.shared") }}</h3>
          <ul class="rows">
            <li v-for="unit in shared" :key="unit.id" class="shared-row">
              <button type="button" class="shared-name" @click="panel.go({ kind: 'unit', id: unit.id, tab: 'files' })">{{ unit.name }}</button>
              <WorkspaceOpen :unit-id="unit.id" :test-id="`web-service-shared-${unit.id}`" />
            </li>
          </ul>
        </section>
        <template v-if="sites.length">
          <h3 :id="`${uid}-sites`" class="group">{{ say(panel.room.value ? 'list.sitesRoom' : 'list.sites') }}</h3>
          <ul class="rows" role="list" :aria-labelledby="`${uid}-sites`">
            <ServiceRow v-for="item in sites" :ref="value => setRow(item.key, value)" :key="item.key" :item="item" :phone="phone" :tabindex="item.key === tabKey ? 0 : -1" :hint-id="`${uid}-hint`" @enter="panel.openItem(item)" @focus="focusKey = item.key" />
          </ul>
        </template>
        <p v-if="panel.olderPlatform.value" class="line older">{{ say('list.older') }}</p>
      </div>
      <section v-if="detached.length && !loading && !failed" class="detached" data-testid="web-services-detached">
        <h3 class="group fold"><button type="button" :aria-expanded="unfoldedNow" :aria-controls="`${uid}-detached`" @click="unfolded = !unfolded"><ChevronRight class="chev" :class="{ open: unfoldedNow }" aria-hidden="true" /><span>{{ say('list.detached') }}</span><span class="fold-count">{{ detached.length }}</span></button></h3>
        <ul v-if="unfoldedNow" :id="`${uid}-detached`" class="rows" role="list" :aria-label="say('list.detached')">
          <ServiceRow v-for="item in detached" :ref="value => setRow(item.key, value)" :key="item.key" :item="item" :phone="phone" :tabindex="item.key === tabKey ? 0 : -1" :hint-id="`${uid}-hint`" @enter="panel.openItem(item)" @focus="focusKey = item.key" />
        </ul>
      </section>
    </div>

    <footer v-if="footer" class="foot" data-testid="web-services-footer"><span class="foot-text">{{ footer }}</span></footer>
    <span v-if="shown.length" :id="`${uid}-hint`" class="pg-sr-only">{{ say('list.keys') }}</span>
    <div v-if="dropping" class="drop" aria-hidden="true"><Import /><span>{{ say('list.drop') }}</span></div>
  </section>
</template>

<style scoped>
.shared-name { background: none; border: 0; color: var(--el-text-color-primary); text-align: start; font: inherit; cursor: pointer; padding: 6px 0; }
.shared-name:hover { color: var(--pg-accent-text); }
.shared-row { display: flex; justify-content: space-between; align-items: center; gap: 12px; min-height: 44px; padding: 4px 12px; overflow-wrap: anywhere; }
.service-list { position: relative; display: flex; flex-direction: column; height: 100%; min-height: 0; min-width: 0; color: var(--el-text-color-primary); background: var(--el-bg-color); }
/* The bar, as on 25 and 47: the name on the left, what can be done on the right. */
.head { flex: none; display: flex; align-items: center; gap: 4px; height: 44px; padding: 0 8px 0 12px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.head :deep(.pg-iconbtn:not(:hover, .is-active)) { color: var(--el-text-color-secondary); }
.head :deep(.pg-iconbtn[aria-disabled="true"]) { color: var(--el-text-color-disabled); cursor: default; background: transparent; }
.head-icon { flex: none; width: 16px; height: 16px; margin-right: 4px; color: var(--el-text-color-regular); }
.title { min-width: 0; margin: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.gap { flex: 1 1 auto; }

.search-row { flex: none; display: flex; align-items: center; gap: 8px; height: 40px; padding: 0 8px 0 12px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.search-icon { flex: none; width: 16px; height: 16px; color: var(--el-text-color-secondary); }
.search-input { flex: 1 1 auto; min-width: 0; height: 28px; padding: 0; border: 0; outline: 0; background: transparent; color: var(--el-text-color-primary); font: inherit; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.search-input::placeholder { color: var(--el-text-color-placeholder); }
.search-input::-webkit-search-cancel-button { display: none; }
.search-row:focus-within { box-shadow: inset 0 -2px 0 var(--pg-accent-line); }

.body { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; padding: 4px 0; display: flex; flex-direction: column; }
.rows { margin: 0; padding: 0; }
.group { display: flex; align-items: center; height: 32px; margin: 0; padding: 10px 12px 0; box-sizing: border-box; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.line { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; margin: 0; padding: 8px 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }

/* Folded away under its heading. */
.detached { flex: none; }
.fold { height: auto; padding: 8px 4px 0; }
.fold button { display: flex; align-items: center; gap: 4px; min-height: 28px; padding: 0 8px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: inherit; font: inherit; cursor: pointer; }
.fold button:hover { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
.fold button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.chev { flex: none; width: 14px; height: 14px; transition: transform var(--pg-dur-fast) var(--pg-ease); }
.chev.open { transform: rotate(90deg); }
.fold-count { margin-left: 4px; font-weight: 400; font-variant-numeric: tabular-nums; }

/* Nothing yet, or nothing loaded: in the middle, one thing to do (09, 17). */
.state { flex: 1 1 auto; display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 240px; padding: 24px; text-align: center; }
.state-mark { display: grid; place-items: center; width: 32px; height: 32px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); color: var(--el-text-color-regular); }
.state-mark :deep(svg) { width: 18px; height: 18px; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-title { margin-top: 12px; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.state-fail + .state-title { margin-top: 8px; }
.state-body { max-width: 252px; margin: 4px 0 16px; color: var(--el-text-color-secondary); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
.state-acts { display: flex; flex-wrap: wrap; justify-content: center; gap: 8px; }
.state-acts :deep(.pg-btn) { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }

.skeleton-row { display: flex; gap: 10px; height: 56px; padding: 11px 12px 0; box-sizing: border-box; }
.skeleton-dot { flex: none; width: 8px; height: 8px; margin: 4px; border-radius: 50%; background: var(--el-fill-color); }
.skeleton-lines { display: flex; flex-direction: column; gap: 8px; min-width: 0; }
.skeleton-lines span { display: block; max-width: 100%; height: 12px; border-radius: 4px; background: var(--el-fill-color); }
.skeleton-lines span + span { height: 10px; }

.foot { flex: none; display: flex; align-items: center; height: 36px; padding: 0 12px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.foot-text { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* A package over the list: the whole of it lights up (53, 41). */
.drop { position: absolute; inset: 52px 8px 8px; z-index: 2; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 6px; border: 1.5px dashed var(--el-color-primary); border-radius: var(--pg-radius-control); background: color-mix(in srgb, var(--pg-accent-wash) 92%, transparent); color: var(--pg-accent-text); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 500; pointer-events: none; }
.drop svg { width: 20px; height: 20px; }

/* A phone's width (13, 50): the panel is the window. */
.phone .head { height: 52px; padding: 0 4px; gap: 0; }
.phone .head :deep(.pg-iconbtn) { width: 44px; height: 44px; }
.phone .title { font-size: var(--pg-font-body); line-height: 1.5rem; }
.phone .foot { height: 40px; padding: 0 16px; }
.phone .group { padding: 10px 16px 0; }
.phone .fold { padding: 4px 8px 0; }
.phone .fold button { min-height: 44px; }
.phone .line { padding: 8px 16px; }
.creates { display: flex; flex-direction: column; gap: 8px; padding: 8px 8px 4px; }
</style>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from "vue";
import { webUnitsApi, type BuildRun, type UnitVersion } from "@/api/webUnits";
import { PgButton, PgIconButton, PgMenu } from "@/components/base";
import { Fail, More } from "@/components/icons/lineIcons";
import LinkButton from "@/components/LinkButton.vue";
import BuildBlock from "./BuildBlock.vue";
import RequestCard from "./RequestCard.vue";
import { useI18n } from "vue-i18n";
import { keepsFiles, outcomeRun, serviceEnded, serviceSwapping, versionInUse, versionNamer, versionTrouble, type ServiceItem } from "./model";
import { versionName } from "./versionLabel";
import { useServiceWords } from "./useServiceWords";
import { useVersionActions } from "./useVersionActions";
import type { UnitBuilds } from "./useUnitBuilds";
import type { UnitRequests } from "./useUnitRequests";
import { useVersions } from "./useVersions";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * A service's versions (ui-details 52), newest first, 76 high each: which and
 * when, what it changed, whose it is and how it went. What is being built, or
 * the newest one that did not make it, stands above them.
 *
 * Keyboard as in the list of services: one stop, ↑ ↓ Home End between the
 * rows, Enter into one, → to the buttons at its end.
 */
const props = defineProps<{ item: ServiceItem; builds: UnitBuilds; requests?: UnitRequests }>();
const panel = useWebServicesPanelState();
const { t } = useI18n();
const { say, versionWord, versionTitle, versionBy, versionSize, versionMade, versionFate, when, seconds } = useServiceWords();
const { versions, loaded, loading, error, load } = useVersions(() => props.item);
const actions = useVersionActions(() => props.item);
const now = ref(Date.now());
const clock = setInterval(() => { now.value = Date.now(); }, 1000);
onBeforeUnmount(() => clearInterval(clock));

const ended = computed(() => serviceEnded(props.item.state));
/** The version that answers requests now, for the sentence that it goes on. */
const running = computed(() => ended.value ? 0 : props.item.version);
/** What a version is called (versionLabel.ts), as the list has it. */
const named = computed(() => versionNamer(props.item, versions.value));
const nameOf = (version: UnitVersion) => versionName(version.label, version.number);

// ── what is above the list ──────────────────────────────────────────────────
const building = computed(() => props.item.activation?.build && props.item.build && props.item.build.build_id === props.item.activation.build.build_id ? props.item.build : props.item.activation?.build);
const target = computed(() => versions.value.find(version => version.number === props.item.activation?.version));
const note = computed(() => target.value ? [versionTitle(target.value), versionBy(target.value, panel.me.value)].join(" · ") : "");
/** One with nothing to build is only started: there are no steps to show of it. */
const starting = computed(() => !building.value && props.item.activation && serviceSwapping(props.item) ? props.item.activation : undefined);
const trouble = computed(() => {
  if (props.item.activation) return undefined;
  const newest = versions.value[0];
  if (!newest || !versionTrouble(newest) || newest.number < props.item.version) return undefined;
  return newest.number > props.item.version || ended.value ? newest : undefined;
});
const troubleRun = computed<BuildRun | undefined>(() => {
  const version = trouble.value;
  if (!version) return undefined;
  // The whole of it says more than what was kept with the version: the step, its tests, what it printed.
  return props.builds.runOf(version.outcome?.build_id) ?? outcomeRun(version);
});
/** The build's page, under the version it is of: 版本 / v26.11.30-rc.2 / 构建 (ui-details 59). */
const output = () => {
  const version = building.value ? props.item.activation?.version : trouble.value?.number;
  panel.go({ kind: "unit", id: props.item.id, tab: "versions", output: building.value?.build_id ?? troubleRun.value?.build_id, ...(version ? { version } : {}) });
};
function cancelled(run: BuildRun) { panel.acceptBuild(props.item.serviceId, run); panel.loadSoon(); }
const cancel = () => webUnitsApi.cancelBuild(props.item.id, building.value!.build_id);

// ── the list ────────────────────────────────────────────────────────────────
const focusKey = ref(0);
const list = ref<HTMLElement | null>(null);
const menus = new Map<number, InstanceType<typeof PgMenu>>();
function setMenu(number: number, value: unknown) { if (value) menus.set(number, value as InstanceType<typeof PgMenu>); else menus.delete(number); }
const tabKey = computed(() => versions.value.some(version => version.number === focusKey.value) ? focusKey.value : versions.value[0]?.number ?? 0);
const open = (version: UnitVersion) => panel.go({ kind: "unit", id: props.item.id, tab: "versions", version: version.number });
const meta = (version: UnitVersion) => [versionBy(version, panel.me.value), versionSize(version), ...versionMade(version, props.builds.runOf(version.build_id))].join(" · ");
/** An Agent asks to have it put into use. */
/** What a version says of itself, for the card that asks about it (board 52). */
const noteOf = (number: number) => { const version = versions.value.find(one => one.number === number); return version ? versionTitle(version) : ""; };
const waits = (version: UnitVersion) => !!props.requests?.requestOf(version.number);
/** How it went, where it did not: of one whose build missed dependencies, how many (ui-details 59). */
const fate = (version: UnitVersion) => {
  const said = versionFate(version);
  const missed = said && versionTrouble(version) !== "rolledBack" ? props.builds.runOf(version.outcome?.build_id)?.missing?.length ?? 0 : 0;
  return missed ? say("versions.missingFailed", { n: missed }, missed) : said;
};
const label = (version: UnitVersion) => version.keeps === "name"
  ? [versionWord(nameOf(version)), kept(version), say("versions.nameGone")].join(say("separator"))
  : [versionWord(nameOf(version)), versionInUse(version, props.item) ? say("versions.current") : back(version) ? say("versions.back") : kept(version), versionTitle(version), fate(version), waits(version) ? say("state.confirm") : "", meta(version), when(version.created_at, now.value)].filter(Boolean).join(say("separator"));
/** The one to go back to: the one in use before, which keeps its files for that. */
const back = (version: UnitVersion) => keepsFiles(version) && version.number === props.item.unit?.previous_version && !versionInUse(version, props.item);
/** What is kept of one that is not whole: its record, or only what it was called. */
const kept = (version: UnitVersion) => version.keeps === "record" ? say("versions.recordOnly") : version.keeps === "name" ? say("versions.nameOnly") : "";
const footer = computed(() => {
  const n = versions.value.length;
  if (!n) return "";
  const whole = versions.value.filter(keepsFiles).length;
  return [say("versions.total", { n }, n), say(whole === n ? "versions.allWithFiles" : "versions.withFiles", { n: whole }, whole)].join(" · ");
});
const rowOf = (number: number) => list.value?.querySelector<HTMLElement>(`[data-version="${number}"]`) ?? null;
function focusRow(number: number) { focusKey.value = number; void nextTick(() => rowOf(number)?.querySelector<HTMLElement>(".main")?.focus()); }
/** The buttons at a row's end that are there: on a phone only the one for the menu is. */
const buttonsOf = (row: HTMLElement) => [...row.querySelectorAll<HTMLElement>(".acts button:not([disabled])")].filter(button => button.offsetParent !== null);
function onKey(event: KeyboardEvent) {
  if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey) return;
  const target = event.target as HTMLElement, row = target.closest<HTMLElement>("[data-version]");
  if (!row) return;
  const number = Number(row.dataset.version), at = versions.value.findIndex(version => version.number === number);
  if (at < 0) return;
  if (!target.classList.contains("main")) {
    const buttons = buttonsOf(row), index = buttons.indexOf(target);
    if (event.key === "ArrowLeft" || event.key === "Escape") { event.preventDefault(); event.stopPropagation(); if (event.key === "ArrowLeft" && index > 0) buttons[index - 1].focus(); else row.querySelector<HTMLElement>(".main")?.focus(); }
    else if (event.key === "ArrowRight" && index >= 0 && index < buttons.length - 1) { event.preventDefault(); buttons[index + 1].focus(); }
    return;
  }
  const move = event.key === "ArrowDown" ? at + 1 : event.key === "ArrowUp" ? at - 1 : event.key === "Home" ? 0 : event.key === "End" ? versions.value.length - 1 : -2;
  if (move !== -2) { event.preventDefault(); if (move >= 0 && move < versions.value.length) focusRow(versions.value[move].number); return; }
  if (event.key === "ArrowRight") { event.preventDefault(); buttonsOf(row)[0]?.focus(); }
  else if (event.key === "ContextMenu" || event.key === "F10" && event.shiftKey) { event.preventDefault(); row.querySelector<HTMLElement>(".acts .more")?.focus(); menus.get(number)?.show(); }
}

// The row a version's page was entered from takes focus again.
watch(() => panel.place.value, (place, before) => {
  if (before?.kind === "unit" && before.version && place.kind === "unit" && place.tab === "versions" && !place.version) focusKey.value = before.version;
});
const outlined = ref(false);
let outline: ReturnType<typeof setTimeout> | undefined;
watch(() => loading.value && !loaded.value, waiting => {
  clearTimeout(outline);
  if (waiting) outline = setTimeout(() => { outlined.value = true; }, 300); else outlined.value = false;
}, { immediate: true });
onBeforeUnmount(() => clearTimeout(outline));
</script>

<template>
  <div class="versions">
    <div class="scroll">
      <BuildBlock :name="item.name" v-if="!item.shared && building" :run="building" :now="now" :version="item.activation?.version" :current="item.version" :running="running" :idle="!running" :named="named" :note="note" :output="builds.prints(building)" :cancel="builds.known.value ? cancel : undefined" @output="output" @logs="panel.go({ kind: 'unit', id: item.id, tab: 'logs' })" @changed="cancelled" />
      <section v-else-if="starting" class="starting" data-testid="web-service-build">
        <h4>{{ say(starting.version === item.version && item.generation > 0 ? 'build.startingAgain' : 'build.starting', { n: named(starting.version) }) }}</h4>
        <span class="aside">{{ say('build.elapsed', { time: seconds(Math.max(1, (now - Date.parse(starting.at)) / 1000)) }) }}</span>
      </section>
      <BuildBlock :name="item.name" v-else-if="!item.shared && trouble && troubleRun" :run="troubleRun" :now="now" :version="trouble.number" :current="item.version" :running="running" :idle="!running" :named="named" :output="builds.prints(troubleRun)" @output="output" @logs="panel.go({ kind: 'unit', id: item.id, tab: 'logs' })" />
      <!-- 等你确认：versions an Agent proposed, a card each, above the list (board 52). -->
      <section v-if="requests && requests.requests.value.length" class="asks" :aria-label="t('webServiceAsk.request.versions', { n: requests.requests.value.length })" data-testid="web-service-version-asks">
        <div class="asks-head"><span>{{ t("webServiceAsk.request.versions", { n: requests.requests.value.length }) }}</span><span v-if="requests.limit.value" class="asks-limit">{{ t("webServiceAsk.request.limit", { n: requests.limit.value }) }}</span></div>
        <RequestCard v-for="request in requests.requests.value" :key="request.id" :item="item" :request="request" :requests="requests" variant="versions" :note="noteOf(request.service_version)" />
      </section>

      <p v-if="error && loaded" class="line" role="status">{{ error }}<LinkButton @click="load">{{ say('retry') }}</LinkButton></p>
      <div v-if="!loaded && error" class="state" role="alert">
        <Fail class="state-fail" /><strong class="state-title">{{ say('versions.failedTitle') }}</strong><p class="state-body">{{ error }}</p><PgButton @click="load">{{ say('retry') }}</PgButton>
      </div>
      <div v-else-if="!loaded" role="status" :aria-label="say('loading')">
        <template v-if="outlined"><div v-for="widths in [[64, 180, 150], [56, 150, 170], [64, 200, 140]]" :key="widths[1]" class="skeleton" aria-hidden="true"><span v-for="width in widths" :key="width" :style="{ width: `${width}px` }" /></div></template>
      </div>
      <ol v-else ref="list" class="rows" :aria-label="say('tab.versions')" @keydown="onKey">
        <li v-for="version in versions" :key="version.number" class="row" :class="{ faded: !keepsFiles(version) }" :data-version="version.number" :data-keeps="version.keeps || 'files'" data-testid="web-service-version">
          <button type="button" class="main" :tabindex="version.number === tabKey ? 0 : -1" :aria-label="label(version)" @click="open(version)" @focus="focusKey = version.number">
            <span class="top"><span class="number">{{ versionWord(nameOf(version)) }}</span><span v-if="versionInUse(version, item)" class="chip">{{ say('versions.current') }}</span><span v-else-if="back(version)" class="chip chip--back">{{ say('versions.back') }}</span><span v-else-if="kept(version)" class="chip chip--kept">{{ kept(version) }}</span><span class="gap" /><span v-if="version.created_at" class="when">{{ when(version.created_at, now) }}</span></span>
            <span class="what">{{ version.keeps === 'name' ? say('versions.nameGone') : versionTitle(version) }}</span>
            <span v-if="version.keeps !== 'name'" class="meta"><span v-if="fate(version)" class="fate">{{ fate(version) }}</span><span v-else-if="waits(version)" class="waits">{{ say('state.confirm') }}</span>{{ fate(version) || waits(version) ? ' · ' : '' }}{{ meta(version) }}</span>
          </button>
          <span class="acts">
            <PgButton v-if="actions.action(version)" size="sm" tabindex="-1" :disabled="!actions.free()" :aria-label="actions.named(version)" data-testid="web-service-version-activate" @click="actions.activate(version)">{{ actions.label(version) }}</PgButton>
            <PgMenu :ref="value => setMenu(version.number, value)" :items="actions.menu(version)" :label="say('moreNamed', { name: versionWord(nameOf(version)) })" :sheet="versionWord(nameOf(version))" :cancel-label="say('cancel')" placement="bottom-end" @select="actions.choose(version, $event)">
              <template #trigger="{ props: bind }"><PgIconButton v-bind="bind" class="more" :size="28" :icon-size="16" tabindex="-1" :label="say('moreNamed', { name: versionWord(nameOf(version)) })" :tip="say('more')"><More /></PgIconButton></template>
            </PgMenu>
          </span>
        </li>
      </ol>
    </div>
    <footer v-if="footer" class="foot">{{ footer }}</footer>
  </div>
</template>

<style scoped>
.versions { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.scroll { flex: 1 1 auto; min-height: 0; overflow: auto; overscroll-behavior: contain; }
.starting { display: flex; align-items: center; gap: 8px; padding: 12px 12px 10px 16px; border-bottom: 1px solid var(--el-border-color-extra-light); }
.starting h4 { flex: 1 1 auto; min-width: 0; margin: 0; font-size: inherit; line-height: inherit; font-weight: 600; }
.aside { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; }
.rows { margin: 0; padding: 0; list-style: none; }
.row { position: relative; min-width: 0; border-bottom: 1px solid var(--el-border-color-extra-light); }
.row:hover, .row:has(:focus-visible), .row:has([aria-expanded="true"]) { background: var(--el-fill-color-light); }
.main { display: flex; flex-direction: column; width: 100%; height: 75px; padding: 9px 12px 0 16px; border: 0; background: none; box-sizing: border-box; color: var(--el-text-color-primary); font: inherit; text-align: left; cursor: pointer; }
.main:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.top { display: flex; align-items: center; gap: 8px; height: 22px; min-width: 0; }
.number { font-weight: 600; white-space: nowrap; }
.chip { flex: none; padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-color-success-light-9); color: var(--pg-success-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; white-space: nowrap; }
.gap { flex: 1 1 auto; }
.when { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); white-space: nowrap; }
.what { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-regular); }
.meta { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.fate { color: var(--pg-danger-text); }
/* Only its record, or its name: said in grey, with what is kept of it. */
.chip--back { background: var(--el-fill-color); color: var(--el-text-color-regular); }
.chip--kept { background: transparent; box-shadow: inset 0 0 0 1px var(--el-border-color); color: var(--el-text-color-secondary); font-weight: 400; }
.faded .number { color: var(--el-text-color-regular); font-weight: 500; }
.faded .what { color: var(--el-text-color-secondary); }
.faded .fate { color: var(--el-text-color-secondary); }
/* Board 52: what waits, above the list, with how many may wait. */
.asks { display: flex; flex-direction: column; gap: 8px; padding: 12px 12px 12px 16px; border-bottom: 1px solid var(--el-border-color-lighter); }
.asks-head { display: flex; align-items: center; gap: 8px; font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); }
.asks-head > span:first-child { flex: 1 1 auto; font-weight: 600; }
.waits { color: var(--pg-accent-text); font-weight: 500; }
.acts { position: absolute; top: 6px; right: 12px; display: flex; align-items: center; gap: 4px; opacity: 0; pointer-events: none; transition: opacity var(--pg-dur-fast) var(--pg-ease); }
.acts :deep(.pg-iconbtn) { width: 24px; height: 24px; border-radius: var(--pg-radius-tag); }
.acts :deep(.pg-iconbtn:hover) { background: var(--el-fill-color); }
.row:hover .acts, .row:has(:focus-visible) .acts, .acts:focus-within, .acts:has([aria-expanded="true"]) { opacity: 1; pointer-events: auto; }
.row:hover .when, .row:has(:focus-visible) .when, .row:has([aria-expanded="true"]) .when { visibility: hidden; }
@media (hover: none) { .acts { opacity: 1; pointer-events: auto; } .when { visibility: hidden; } }
/* A phone's width (13): 更多 always there and 44 to press, with the rest in it. */
@media (max-width: 599px) {
  .main { padding-right: 56px; }
  .acts { top: 0; right: 4px; opacity: 1; pointer-events: auto; }
  .acts :deep(.pg-iconbtn) { width: 44px; height: 44px; }
  .acts :deep(.pg-btn) { display: none; }
  .row .when, .row:hover .when, .row:has(:focus-visible) .when, .row:has([aria-expanded="true"]) .when { visibility: visible; }
}
.foot { flex: none; display: flex; align-items: center; height: 36px; padding: 0 12px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.line { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; margin: 0; padding: 8px 16px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.state { display: flex; flex-direction: column; align-items: center; justify-content: center; min-height: 240px; padding: 24px; text-align: center; }
.state-fail { width: 20px; height: 20px; color: var(--pg-danger-text); }
.state-title { margin-top: 8px; font-size: var(--pg-font-ui); line-height: var(--pg-line-ui); font-weight: 600; }
.state-body { max-width: 280px; margin: 4px 0 16px; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.skeleton { display: flex; flex-direction: column; gap: 10px; height: 76px; padding: 13px 16px 0; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.skeleton span { display: block; max-width: 100%; height: 10px; border-radius: 4px; background: var(--el-fill-color); }
</style>

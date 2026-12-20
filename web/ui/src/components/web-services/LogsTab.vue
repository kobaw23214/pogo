<script setup lang="ts">
import { computed, inject, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { copyPlainText } from "@/agent/copyText";
import { formatSentTime } from "@/agent/timeText";
import { failureText } from "@/api/webServiceErrors";
import { saveBlob, webSitesApi, webUnitsApi } from "@/api/webUnits";
import { PgButton, PgIconButton, PgSegmented, toast } from "@/components/base";
import { ChevronDown, ChevronUp, Close, Copy, Download, Search } from "@/components/icons/lineIcons";
import LinkButton from "@/components/LinkButton.vue";
import OutputView from "./OutputView.vue";
import { plainLog } from "./logHighlight";
import { runFileName, runStart, useLogRun } from "./logRuns";
import { quietLog, type QuietLog } from "./logsQuiet";
import { serviceRuns, type ServiceItem } from "./model";
import { askAgentKey } from "./panelKey";
import { readWhole, TAIL_LINES, useOutput, type OutputRead } from "./useBuildOutput";
import { useServiceWords } from "./useServiceWords";
import { useWebServicesPanelState } from "./useWebServicesPanel";

/**
 * What a service prints (ui-details 51): its current run, the newest lines
 * followed until the reader scrolls up or says 暂停, or the run before it
 * where it is kept (logRuns.ts). Searching, copying what is on show and
 * downloading all of it are beside. Where the platform reads a log from its
 * end (12-05), only its last 200 lines are read at first, and the ones before
 * them as the reader comes up to the first; elsewhere all of it, as before.
 */
const props = defineProps<{ item: ServiceItem }>();
const panel = useWebServicesPanelState();
const { say, locale } = useServiceWords();
const following = ref(true);
const { which, offered, seen } = useLogRun(() => props.item);
const runs = computed(() => serviceRuns(props.item));
const live = computed(() => runs.value && panel.shown.value && which.value === "current");
const read = computed<OutputRead | null>(() => {
  const { kind, id, generation } = props.item, sid = panel.sessionId.value, run = which.value;
  if (!generation) return null;
  if (kind === "unit") return (cursor, signal, tail) => webUnitsApi.logs(id, run, cursor, signal, tail);
  return sid ? (cursor, signal, tail) => webSitesApi.logs(sid, id, generation, cursor, signal, run === "previous", tail) : null;
});
// A service that starts again starts another log; that it went from starting to running does not. Within a generation the
// server says when another run began: the cursor of the old one is refused, and the new one is read from its first line.
const { text, loading, error, cut, last, more, restart, head, above, earlier, earlierError } = useOutput(() => read.value ? { key: [props.item.key, props.item.generation, which.value].join("\n"), read: read.value, live: live.value, paused: !following.value, tail: TAIL_LINES } : null);
watch(last, seen, { immediate: true });
// A new start is followed from its first line.
watch(() => props.item.generation, () => { following.value = true; });
// Either run opens at its end: read from there, the lines before it come as the reader goes up (12-05).
watch(which, () => { following.value = true; });
const runChoices = computed(() => [{ value: "current" as const, label: say("logs.runCurrent") }, { value: "previous" as const, label: say("logs.runPrevious") }]);
// What it printed as it stopped is worth one more look.
watch(runs, now => { if (!now && following.value) setTimeout(more, 600); });

// ── looking for something ───────────────────────────────────────────────────
const searching = ref(false), query = ref(""), at = ref(-1), found = ref(0);
const searchInput = ref<HTMLInputElement | null>(null), searchButton = ref<InstanceType<typeof PgIconButton> | null>(null), output = ref<InstanceType<typeof OutputView> | null>(null);
function openSearch() { searching.value = true; void nextTick(() => searchInput.value?.focus()); }
function closeSearch() { searching.value = false; query.value = ""; at.value = -1; void nextTick(() => (searchButton.value?.$el as HTMLElement | undefined)?.focus()); }
watch(query, () => { at.value = -1; });
function step(by: number) {
  if (!found.value) return;
  following.value = false;
  at.value = at.value < 0 ? (by > 0 ? 0 : found.value - 1) : (at.value + by + found.value) % found.value;
}
function onSearchKey(event: KeyboardEvent) {
  if (event.isComposing) return;
  if (event.key === "Enter") { event.preventDefault(); step(event.shiftKey ? -1 : 1); }
  else if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); closeSearch(); }
}
const count = computed(() => !query.value.trim() ? "" : found.value ? say("logs.found", { at: Math.max(0, at.value) + (at.value < 0 ? 0 : 1), n: found.value }) : say("logs.notFound"));
/** Read from its end, only what was read is looked through: said, with a way to read the rest. */
const partSearched = computed(() => searching.value && !!query.value.trim() && head.value === "more");

async function copy() {
  if (await copyPlainText(output.value?.selectionText() ?? plainLog(text.value))) toast(say("logs.copied"));
  else toast(say("action.copyFailed"), { tone: "error" });
}
const saving = ref(false), abort = new AbortController();
onBeforeUnmount(() => abort.abort());
async function download() {
  const from = read.value;
  if (!from || saving.value) return;
  saving.value = true;
  try { saveBlob(new Blob([plainLog(await readWhole(from, abort.signal))], { type: "text/plain;charset=utf-8" }), runFileName(props.item.name, last.value?.generation || props.item.generation, which.value)); }
  catch (cause) { if (!abort.signal.aborted) toast(failureText(cause), { tone: "error" }); }
  finally { saving.value = false; }
}
function follow() { following.value = true; more(); void nextTick(() => output.value?.toEnd()); }

// ── nothing on it ───────────────────────────────────────────────────────────
// How long this start has been up, and where a log comes from: a program that never prints is not a broken page.
const ask = inject(askAgentKey, null);
const now = ref(Date.now());
let clock: ReturnType<typeof setInterval> | undefined;
onMounted(() => { clock = setInterval(() => { now.value = Date.now(); }, 30_000); });
onBeforeUnmount(() => clearInterval(clock));
// When the current run began, where the server says (a start its supervisor makes after a crash begins one too). Else a
// standing service says when this start began; a conversation's website only when it was made, which is when its first
// start began (its record has no time of a later one).
const startedAt = computed(() => last.value?.started_at ?? props.item.startedAt ?? (props.item.kind === "site" && props.item.generation === 1 ? props.item.site?.created_at : undefined));
const quiet = computed<QuietLog>(() => which.value === "previous" ? { key: "logs.quietPrevious", why: true } : quietLog({ generation: props.item.generation, startedAt: startedAt.value }, !!runs.value, now.value));
const quietLine = computed(() => quiet.value.plural === undefined ? say(quiet.value.key, quiet.value.params ?? {}) : say(quiet.value.key, quiet.value.params ?? {}, quiet.value.plural));
/** Words for the Agent, put in the box the person writes in: they read them, and send them or not. */
const canAsk = computed(() => !!ask && !props.item.shared && quiet.value.why && which.value === "current");
function askForLogs() { ask?.(say(props.item.kind === "site" ? "logs.quietDraftSite" : "logs.quietDraftUnit", { name: props.item.name })); }
const status = computed(() => {
  if (which.value === "previous") {
    const began = runStart(last.value);
    return began === undefined ? say("logs.previousNoteUnknown") : say("logs.previousNote", { time: formatSentTime(began, now.value, locale.value) });
  }
  if (!runs.value) return say("logs.stoppedNote");
  return say(following.value ? "logs.following" : "logs.paused");
});
</script>

<template>
  <div class="logs" data-testid="web-service-logs">
    <div class="bar">
      <PgSegmented v-if="offered" v-model="which" :options="runChoices" :label="say('logs.runPick')" size="sm" data-testid="web-service-logs-run" />
      <span class="gap" />
      <PgIconButton ref="searchButton" :size="28" :label="say('logs.find')" :active="searching" :aria-pressed="searching" data-testid="web-service-logs-search" @click="searching ? closeSearch() : openSearch()"><Search /></PgIconButton>
      <PgIconButton :size="28" :label="say('logs.copy')" :disabled="!text" @click="copy"><Copy /></PgIconButton>
      <PgIconButton :size="28" :label="say('logs.download')" :disabled="!text || saving" @click="download"><Download /></PgIconButton>
    </div>
    <div v-if="searching" class="search">
      <Search class="search-icon" aria-hidden="true" />
      <input ref="searchInput" v-model="query" class="search-input" type="search" :placeholder="say('logs.findPlaceholder')" :aria-label="say('logs.find')" @keydown="onSearchKey" />
      <span class="count" role="status">{{ count }}</span>
      <PgIconButton :size="28" :label="say('logs.prev')" :disabled="!found" @click="step(-1)"><ChevronUp /></PgIconButton>
      <PgIconButton :size="28" :label="say('logs.next')" :disabled="!found" @click="step(1)"><ChevronDown /></PgIconButton>
      <PgIconButton :size="28" :label="say('clearSearch')" @click="closeSearch"><Close /></PgIconButton>
    </div>
    <p v-if="error" class="line" role="status"><span class="bad">{{ error }}</span><LinkButton @click="restart">{{ say('retry') }}</LinkButton></p>
    <p v-if="partSearched" class="line" data-testid="web-service-logs-part">{{ say('logs.searchLoaded') }}<LinkButton @click="earlier(true)">{{ say('logs.loadAll') }}</LinkButton></p>
    <p v-if="cut" class="line">{{ say('logs.cut') }}</p>
    <OutputView ref="output" class="output" :text="text" :label="say(which === 'previous' ? 'logs.previous' : 'logs.current')" :follow="following" :query="query" :at="at" :head="head" :above="above" @left="following = false" @found="n => found = n" @earlier="earlier()">
      <template #head>
        <p v-if="head === 'loading'" class="head" role="status" data-testid="web-service-logs-head">{{ say('logs.loadingEarlier') }}</p>
        <p v-else-if="head === 'more'" class="head" data-testid="web-service-logs-head"><LinkButton @click="earlier()">{{ say('logs.loadEarlier') }}</LinkButton></p>
        <p v-else-if="head === 'failed'" class="head" role="status" data-testid="web-service-logs-head"><span class="bad">{{ earlierError }}</span><LinkButton @click="earlier()">{{ say('retry') }}</LinkButton></p>
        <p v-else-if="head && text" class="head" data-testid="web-service-logs-head">{{ say(head === 'full' ? 'logs.pageFull' : head === 'gone' ? 'logs.startGone' : which === 'previous' ? 'logs.previousStart' : 'logs.runStart') }}</p>
      </template>
      <div v-if="!text && !loading && !error" class="none" data-testid="web-service-logs-quiet">
        <p class="none-line">{{ quietLine }}</p>
        <p v-if="quiet.why" class="none-why">{{ say('logs.quietWhy') }}</p>
        <PgButton v-if="canAsk" class="none-ask" data-testid="web-service-logs-ask" @click="askForLogs">{{ say('logs.quietAsk') }}</PgButton>
      </div>
    </OutputView>
    <footer class="foot"><span class="foot-text">{{ status }}</span><button v-if="live" type="button" class="text-button" data-testid="web-service-logs-follow" @click="following ? (following = false) : follow()">{{ say(following ? 'logs.pause' : 'logs.follow') }}</button></footer>
  </div>
</template>

<style scoped>
.logs { display: flex; flex-direction: column; min-height: 0; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.bar { flex: none; display: flex; align-items: center; gap: 4px; height: 44px; padding: 0 8px 0 12px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.bar :deep(.pg-iconbtn:not(:hover, .is-active, :disabled)), .search :deep(.pg-iconbtn:not(:hover, :disabled)) { color: var(--el-text-color-secondary); }
.gap { flex: 1 1 auto; }
.search { flex: none; display: flex; align-items: center; gap: 4px; height: 40px; padding: 0 8px 0 12px; box-sizing: border-box; border-bottom: 1px solid var(--el-border-color-extra-light); }
.search:focus-within { box-shadow: inset 0 -2px 0 var(--pg-accent-line); }
.search-icon { flex: none; width: 16px; height: 16px; margin-right: 4px; color: var(--el-text-color-secondary); }
.search-input { flex: 1 1 auto; min-width: 0; height: 28px; padding: 0; border: 0; outline: 0; background: transparent; color: var(--el-text-color-primary); font: inherit; }
.search-input::-webkit-search-cancel-button { display: none; }
.count { flex: none; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-variant-numeric: tabular-nums; white-space: nowrap; }
.line { flex: none; display: flex; flex-wrap: wrap; align-items: center; gap: 4px; margin: 0; padding: 8px 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.bad { color: var(--pg-danger-text); }
/* Above the first line read: more to read, being read, or the beginning. In the type of the panel, set back like the line
   that says how many are not drawn; as high as its link in every state, so that nothing below moves when it changes. */
.head { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; min-height: 28px; margin: 0 0 4px; color: var(--el-text-color-secondary); font-family: var(--el-font-family, inherit); }
.output { flex: 1 1 auto; min-height: 0; }
@media (max-width: 599px) {
  .bar { height: 52px; padding-right: 4px; gap: 0; }
  .bar :deep(.pg-iconbtn), .search :deep(.pg-iconbtn) { width: 44px; height: 44px; }
  .bar :deep(.pg-seg__item) { height: 40px; }
  .search { height: 48px; padding-right: 4px; gap: 0; }
  .foot { height: 48px; }
  .text-button { min-height: 44px; padding: 0 12px; }
}
.none { display: flex; flex-direction: column; align-items: flex-start; gap: 6px; max-width: 64ch; margin: 0; font-family: var(--el-font-family, inherit); white-space: normal; }
.none-line { margin: 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.none-why { margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.none-ask { margin-top: 6px; }
@media (max-width: 599px) {
  .none-ask { min-height: 44px; }
}
.foot { flex: none; display: flex; align-items: center; gap: 8px; height: 36px; padding: 0 12px; box-sizing: border-box; border-top: 1px solid var(--el-border-color-extra-light); color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.foot-text { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.text-button { flex: none; min-height: 24px; padding: 0 6px; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); font: inherit; cursor: pointer; }
.text-button:hover { background: var(--el-fill-color-light); color: var(--el-text-color-primary); }
.text-button:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
</style>

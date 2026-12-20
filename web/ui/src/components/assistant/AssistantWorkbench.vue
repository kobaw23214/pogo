<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from "vue";
import { filterChoice, focusIsLost, sheetOpenFor, takePeekReturn } from "./peekFocus";
import { useI18n } from "vue-i18n";
import type { SessionInfo } from "@/api/types";
import { sessionDisplayTitle, sessionRows, sessionRowStatus, type SessionRow } from "@/agent/assistantMode";
import type { RowStatus } from "@/agent/sessionGroups";
import { vToolbar } from "@/a11y/toolbar";
import LanguagePicker from "@/components/LanguagePicker.vue";
import ThemePicker from "@/components/ThemePicker.vue";
import { useAssistantStatus } from "@/agent/assistantStatus";
import { formatMoment, formatRelativeShort } from "@/agent/timeText";
import { PgBreathingDot, PgButton, PgSegmented } from "@/components/base";
import { vTip } from "@/components/base/tip";
import { ChevronLeft, ChevronRight } from "@/components/icons/lineIcons";

// The assistant window's right column (docs/assistant-mode-p0.md, ui-details
// 28): the Agent's sessions and nothing else — no task list, and no mark on
// the sessions the assistant works in. A row is the same kind of row as in
// the sidebar: the title, and at the right the one thing to know about it
// now — waiting for the user, running, queued, or when it last moved. The
// list opens on the sessions that are going on; "All" shows the rest.
// Opening a row shows the whole conversation beside the assistant's.
const props = defineProps<{ agentId: string; enabled: boolean; sessions?: SessionInfo[]; busyIds?: Record<string, boolean>; statusOf?: (session: SessionInfo) => RowStatus }>();
const emit = defineEmits<{ open: [sessionId: string] }>();
const { t } = useI18n();
const status = useAssistantStatus(() => props);
const rows = computed(() => sessionRows(props.sessions ?? [], status.items.value, id => props.busyIds?.[id] === true, status.router.value, props.statusOf));

type Tone = ReturnType<typeof sessionRowStatus>;
function rowTone(row: SessionRow): Tone {
  return sessionRowStatus(row);
}
const active = computed(() => rows.value.filter(row => rowTone(row) !== "idle"));
// Which sessions the list shows. It opens on the ones going on; a choice the
// user makes holds for the Agent while the page is open, including across the
// session panel taking the column's place and giving it back.
const filter = computed<"active" | "all">({
  get: () => filterChoice.get(props.agentId) ?? "active",
  set: (value) => { filterChoice.set(props.agentId, value); },
});
const filters = computed(() => [
  { value: "active" as const, label: t("assistantMode.filterActive", { n: active.value.length }) },
  { value: "all" as const, label: t("assistantMode.filterAll", { n: rows.value.length }) },
]);
const listed = computed(() => filter.value === "active" ? active.value : rows.value);
// Group conversations are listed apart from the Agent's own sessions: who
// else is in them changes what opening one means.
const sessionList = computed(() => listed.value.filter(row => !row.room));
const roomList = computed(() => listed.value.filter(row => !!row.room));

const rowTitle = (row: SessionRow) => sessionDisplayTitle(row.title) || t("assistantMode.untitled");
function rowState(row: SessionRow): string {
  const state = sessionRowStatus(row);
  // In the session page's words: opening the row offers its "继续".
  if (state === "stopped") return t("runNotice.reason.unconfirmed");
  if (state === "waiting") return t("assistantMode.state_waiting_human");
  if (state === "running") return t("assistantMode.state_running");
  if (state === "queued") return t("assistantMode.state_queued");
  return formatRelativeShort(row.updated ?? NaN);
}
/** The rest of what is known of a row, for its tip: when, and how much. */
function rowTip(row: SessionRow): string {
  return [formatMoment(row.updated ?? NaN), t("assistantMode.sessionMessages", { n: row.messages }), row.room ? t("rooms.members", { n: row.room.members }) : ""].filter(Boolean).join(" · ");
}

// On a narrow window (ui-details 13) there is no room beside the conversation:
// the column is a strip under the top bar that says how many sessions want
// you or are running, and the list opens over the page as a sheet. Which of
// the two shows is CSS's business (the same 900px the page uses); this only
// keeps whether the sheet is open.
const sheetOpen = computed<boolean>({
  get: () => sheetOpenFor.get(props.agentId) === true,
  set: (value) => { sheetOpenFor.set(props.agentId, value); },
});
const strip = ref<HTMLElement | null>(null);
const back = ref<HTMLElement | null>(null);
const waitingRows = computed(() => rows.value.filter(row => rowTone(row) === "waiting").length);
const runningRows = computed(() => rows.value.filter(row => rowTone(row) === "running").length);
const stripTone = computed<Tone>(() => waitingRows.value ? "waiting" : runningRows.value ? "running" : "idle");
const stripText = computed(() => waitingRows.value ? t("assistantMode.stripWaiting", { n: waitingRows.value })
  : runningRows.value ? t("assistantMode.stripRunning", { n: runningRows.value }) : t("assistantMode.stripAll", { n: rows.value.length }));
function openSheet() {
  sheetOpen.value = true;
  void nextTick(() => back.value?.focus({ preventScroll: true }));
}
function closeSheet() {
  if (!sheetOpen.value) return;
  sheetOpen.value = false;
  void nextTick(() => strip.value?.focus({ preventScroll: true }));
}

// Back from the session panel: focus returns to the row it was opened from,
// or to the filter when that row is not listed now.
const pane = ref<HTMLElement | null>(null);
onMounted(() => {
  const id = takePeekReturn();
  if (!id) return;
  void nextTick(() => {
    if (!focusIsLost()) return;
    const row = pane.value?.querySelector<HTMLElement>(`[data-session-id="${CSS.escape(id)}"] .ws-open`)
      ?? pane.value?.querySelector<HTMLElement>("[role=radio][tabindex='0']");
    row?.focus({ preventScroll: true });
  });
});
</script>

<template>
  <aside class="assistant-workbench" :class="{ 'sheet-open': sheetOpen }" :aria-label="t('assistantMode.sessionsTitle')" data-testid="assistant-workbench">
    <button ref="strip" type="button" class="wb-strip" :aria-expanded="sheetOpen" aria-controls="assistant-sessions-pane" data-testid="assistant-sessions-strip" @click="openSheet">
      <span class="wb-strip-title">{{ t("assistantMode.sessionsTitle") }}</span>
      <span class="wb-strip-state" :class="`tone-${stripTone}`"><PgBreathingDot v-if="stripTone === 'running'" :size="8" />{{ stripText }}</span>
      <ChevronRight class="wb-strip-more" />
    </button>
    <section id="assistant-sessions-pane" ref="pane" class="wb-pane" data-testid="assistant-sessions" @keydown.esc="closeSheet">
      <div class="wb-head">
        <button ref="back" type="button" class="wb-back" :aria-label="t('assistantMode.sheetBack')" v-tip="t('assistantMode.sheetBack')" @click="closeSheet">
          <ChevronLeft />
        </button>
        <h2 class="wb-title">{{ t("assistantMode.sessionsTitle") }}</h2>
        <PgSegmented v-if="rows.length" v-model="filter" class="wb-filter" size="sm" :options="filters" :label="t('assistantMode.filterLabel')" />
      </div>
      <!-- The rows' states come from the assistant's status; without it they
           would all read as idle, so say so rather than show a wrong list. -->
      <p v-if="status.failed.value" class="wb-note" role="alert" data-testid="assistant-status-failed">
        <span>{{ t("assistantMode.statusFailed") }}</span>
        <PgButton variant="text" size="sm" @click="status.refresh()">{{ t("assistantMode.retryNow") }}</PgButton>
      </p>
      <p v-if="!rows.length && status.loading.value" class="wb-empty" role="status">{{ t("assistantMode.sessionsLoading") }}</p>
      <p v-else-if="!rows.length" class="wb-empty">{{ t("assistantMode.sessionsEmpty") }}</p>
      <div v-else-if="!listed.length" class="wb-empty" data-testid="assistant-sessions-none-active">
        <p>{{ t("assistantMode.noneActive") }}</p>
        <PgButton variant="text" size="sm" @click="filter = 'all'">{{ t("assistantMode.showAllSessions") }}</PgButton>
      </div>
      <ul v-if="sessionList.length" class="ws-list">
        <li v-for="row in sessionList" :key="row.id" class="ws-row" :class="`tone-${rowTone(row)}`" :data-session-id="row.id">
          <button type="button" class="ws-open" v-tip="{ text: rowTip(row), placement: 'left' }" @click="emit('open', row.id)">
            <span class="ws-title">{{ rowTitle(row) }}</span>
            <span class="ws-state"><PgBreathingDot v-if="rowTone(row) === 'running'" :size="8" />{{ rowState(row) }}</span>
          </button>
        </li>
      </ul>
      <template v-if="roomList.length">
        <h3 class="wb-sub">{{ t("rooms.title") }}</h3>
        <ul class="ws-list" data-testid="assistant-rooms">
          <li v-for="row in roomList" :key="row.id" class="ws-row ws-room" :class="`tone-${rowTone(row)}`" :data-session-id="row.id">
            <button type="button" class="ws-open" v-tip="{ text: rowTip(row), placement: 'left' }" @click="emit('open', row.id)">
              <span class="ws-badge" aria-hidden="true">{{ t("rooms.groupBadge") }}</span>
              <span class="ws-title">{{ rowTitle(row) }}</span>
              <span class="ws-state"><PgBreathingDot v-if="rowTone(row) === 'running'" :size="8" />{{ rowState(row) }}</span>
            </button>
          </li>
        </ul>
      </template>
      <!-- Phone-wide the right-hand panels are opened from this sheet, as they
           are from the session drawer in session mode (board 13): the page's
           DockArea draws its rail's buttons into this place. Empty, and not
           shown, on a wider window. (Added by the conv-shell lane.) -->
      <section class="wb-panels" aria-labelledby="pg-assistant-panels-title">
        <h3 id="pg-assistant-panels-title" class="wb-sub">{{ t("agentView.topbar.panels") }}</h3>
        <div id="pg-assistant-panels" />
      </section>
      <footer class="wb-preferences" role="toolbar" :aria-label="t('a11y.sidebarFooter')" v-toolbar>
        <ThemePicker teleported />
        <LanguagePicker :tabindex="-1" />
      </footer>
    </section>
  </aside>
</template>

<style scoped>
.assistant-workbench { display: flex; flex-direction: column; min-height: 0; box-sizing: border-box; overflow: hidden; border-left: 1px solid var(--el-border-color-lighter); background: var(--el-bg-color-page); font-size: var(--pg-font-aux); color: var(--el-text-color-primary); }
.wb-pane { flex: 1 1 auto; display: flex; flex-direction: column; gap: 4px; min-height: 0; box-sizing: border-box; padding: 12px; overflow-y: auto; overscroll-behavior: contain; }
.wb-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 32px; padding: 0 8px; }
.wb-title { margin: 0; font-size: var(--pg-font-ui); font-weight: 600; line-height: 1.375rem; }
.wb-filter { flex: none; }
.wb-sub { margin: 10px 0 0; padding: 10px 8px 0; border-top: 1px solid var(--el-border-color-lighter); font-size: var(--pg-font-note); font-weight: 600; line-height: 1.125rem; color: var(--el-text-color-secondary); }
.wb-empty { margin: 0; padding: 4px 8px; font-size: var(--pg-font-aux); line-height: 1.25rem; color: var(--el-text-color-secondary); }
.wb-empty p { margin: 0 0 4px; }
.wb-empty .pg-btn { margin-left: -8px; }
.wb-note { display: flex; align-items: center; gap: 4px; margin: 0; padding: 6px 4px 6px 10px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-light); font-size: var(--pg-font-note); line-height: 1.125rem; color: var(--el-text-color-regular); }
.wb-note span { flex: 1; min-width: 0; }
/* A row of the sidebar: the title, and at the right what is true of it now. */
.ws-list { display: flex; flex-direction: column; gap: 2px; margin: 0; padding: 0; list-style: none; }
.ws-row { display: flex; border-radius: var(--pg-radius-control); transition: background var(--pg-dur-fast) var(--pg-ease); }
.ws-row:hover { background: var(--pg-chrome-hover, var(--el-fill-color-light)); transition-duration: 0s; }
.ws-open { flex: 1; display: flex; align-items: center; gap: 8px; min-width: 0; min-height: 36px; padding: 6px 8px; border: 0; border-radius: inherit; background: none; color: inherit; font: inherit; text-align: left; cursor: pointer; }
.ws-open:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.ws-title { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--pg-font-ui); line-height: 1.375rem; }
.ws-row.tone-running .ws-title, .ws-row.tone-waiting .ws-title { font-weight: 600; }
.ws-state { flex: none; display: inline-flex; align-items: center; gap: 6px; font-size: var(--pg-font-note); line-height: 1.125rem; color: var(--el-text-color-secondary); white-space: nowrap; }
.ws-row.tone-running .ws-state { color: var(--pg-accent-text); }
/* The accent, as the sidebar marks a row that waits for you. */
.ws-row.tone-waiting .ws-state { padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-color-primary-light-9); color: var(--pg-accent-text); font-weight: 500; }
/* Group conversations, listed apart: the 群 tag leads the row. */
/* "This one is a group chat": the quiet tag the room's own bar carries
   (ui-details 29). The accent wash on this row is for "waiting for you". */
.ws-badge { flex: none; padding: 0 5px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: 1.125rem; font-weight: 500; }
.wb-preferences { display: flex; flex: none; flex-wrap: wrap; align-items: center; gap: 4px 8px; margin-top: auto; padding: 8px 0 0; border-top: 1px solid var(--el-border-color-lighter); }

/* The panels' buttons, when the page draws them here (phone-wide only). */
.wb-panels:not(:has(nav)) { display: none; }
.wb-panels .wb-sub { margin-bottom: 4px; }

/* A narrow window: the strip, and the list as a sheet over the page. */
.wb-strip, .wb-back { display: none; }
@media (max-width: 900px) {
  .assistant-workbench { overflow: visible; border-left: 0; border-bottom: 1px solid var(--el-border-color-lighter); }
  .wb-strip { display: flex; align-items: center; gap: 8px; width: 100%; min-height: 44px; box-sizing: border-box; padding: 0 12px 0 16px; border: 0; background: none; color: inherit; font: inherit; text-align: left; cursor: pointer; }
  .wb-strip:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
  .wb-strip-title { font-size: var(--pg-font-ui); font-weight: 600; line-height: 1.375rem; }
  .wb-strip-state { flex: 1; min-width: 0; display: inline-flex; align-items: center; justify-content: flex-end; gap: 6px; overflow: hidden; font-size: var(--pg-font-aux); line-height: 1.25rem; color: var(--el-text-color-secondary); white-space: nowrap; }
  .wb-strip-state.tone-running { color: var(--pg-accent-text); }
  .wb-strip-state.tone-waiting { color: var(--pg-warning-text); font-weight: 600; }
  .wb-strip-more { flex: none; width: 16px; height: 16px; color: var(--el-text-color-secondary); }
  .wb-pane { display: none; }
  .assistant-workbench.sheet-open .wb-pane { display: flex; position: fixed; inset: 0; z-index: 40; background: var(--el-bg-color-page); }
  .wb-head { justify-content: flex-start; }
  .wb-head .wb-filter { margin-left: auto; }
  .wb-back { display: inline-flex; align-items: center; justify-content: center; flex: none; width: 44px; height: 44px; margin: -6px 0 -6px -8px; border: 0; border-radius: var(--pg-radius-control); background: none; color: inherit; cursor: pointer; }
  .wb-back svg { width: 18px; height: 18px; }
  .wb-back:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
  /* Fingers, not a pointer: a row is 44 high. */
  .ws-open { min-height: 44px; }
  .wb-preferences :deep(button) { min-height: 44px; }
}
</style>

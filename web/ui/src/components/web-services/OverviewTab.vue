<script setup lang="ts">
import EditorAccess from "./EditorAccess.vue";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { formatSize } from "@/agent/fileRows";
import { copyPlainText } from "@/agent/copyText";
import { failureText, memorySize, serviceReason } from "@/api/webServiceErrors";
import { webSitesApi, webUnitsApi, type UnitUsage } from "@/api/webUnits";
import { ArrowUpRight, Check, Copy, OpenExternal, Pin, Warning } from "@/components/icons/lineIcons";
import { PgButton, PgIconButton, toast } from "@/components/base";
import RecentEvents from "./RecentEvents.vue";
import RequestCard from "./RequestCard.vue";
import KeptCard from "./KeptCard.vue";
import { navigateStudio } from "@/api/platform";
import { useI18n } from "vue-i18n";
import type { KeptAsk } from "@/api/webUnits";
import StatusDot from "./StatusDot.vue";
import UsageSummary from "./UsageSummary.vue";
import { BackupsBlock } from "./lazy";
import { askToRaise } from "./resourceAsk";
import { baseStatus, serviceEnded, serviceOpens, type ServiceItem } from "./model";
import { useServiceActions } from "./useServiceActions";
import { useUnitBackups } from "./useUnitBackups";
import { useServiceWords } from "./useServiceWords";
import type { UnitRequests } from "./useUnitRequests";

/**
 * A service's first tab (ui-details 51): how it is and what can be done about
 * it, its address, what it uses (a line of figures; the curves are on its 资源
 * page, the user's word on 11-27), its health, its data and whose it is. Only
 * the block at the top has a dark button.
 */
const props = defineProps<{ item: ServiceItem; requests?: UnitRequests }>();
const { t } = useI18n();
/** What waits for the owner here, of every kind. */
const waitingCount = computed(() => (props.item.awaiting ? props.requests?.requests.value.length ?? 0 : 0) + (props.requests?.asks.value.filter(ask => ask.state === "pending").length ?? 0));
/** "在对话里看": the conversation a request was asked in, where it was asked in one of this Agent's. */
function lookAt(ask: KeptAsk): (() => void) | undefined {
  if (!ask.session || !ask.agent) return undefined;
  return () => void navigateStudio(`/a/${encodeURIComponent(ask.agent)}?c=${encodeURIComponent(ask.session)}`);
}
const { say, statusLine, headline, leftWord, when, locale } = useServiceWords();
const actions = useServiceActions();
const { panel } = actions;
const now = computed(() => actions.now());
const base = computed(() => baseStatus(props.item));
const unit = computed(() => props.item.unit);
const ended = computed(() => serviceEnded(props.item.state));
const code = computed(() => props.item.error?.code ?? "");
const details = computed(() => props.item.error?.details ?? {});
/** That it is not restarted any more, where the reason does not say so itself. */
const gaveUp = computed(() => code.value !== "SERVICE_RESTART_GAVE_UP" && Number(details.value.restarts) > 0);
const outOfMemory = computed(() => code.value === "SERVICE_OUT_OF_MEMORY");
// ── putting its data back (58): under way, or cut short ─────────────────────
/** A restore was cut short by a restart of Pogo, and it has not run since: it waits for the person to say what now. */
const restoreCut = computed(() => props.item.kind === "unit" && ended.value && (unit.value?.lately?.kind === "restore-interrupted" || unit.value?.failure?.code === "RESTORE_INTERRUPTED" || props.item.error?.code === "RESTORE_INTERRUPTED"));
const restoringData = computed(() => base.value.key === "restoring");
/** Its backups, read only then: which one is put back, and whether the data before it was kept. */
const backups = useUnitBackups(() => props.item, () => panel.shown.value && props.item.kind === "unit" && (restoreCut.value || restoringData.value));
const lastRestore = computed(() => backups.list.value?.restore);
const restoreFrom = computed(() => lastRestore.value ? backups.backups.value.find(backup => backup.id === lastRestore.value!.backup_id) : undefined);
/** First that it is stopped, then what became of its data. */
const restoreLine = computed(() => {
  if (restoringData.value) {
    const n = props.item.versionLabel;
    return restoreFrom.value ? say("overview.restoringFrom", { when: when(restoreFrom.value.created_at, now.value), n }) : say("overview.restoringPlain", { n });
  }
  const last = lastRestore.value;
  return say(!last ? "overview.restoreCutUnknown" : last.kept ? "overview.restoreCutKept" : "overview.restoreCutUntouched");
});
const title = computed(() => restoreCut.value ? say("overview.restoreCut") : headline(props.item));
/** How long a start may take, for the line of one that is starting. */
const startLimit = computed(() => usage.value?.resources.start_timeout_seconds ?? 0);
/** Under what happened, the numbers (17): which version, and the limit it ran into. */
const under = computed(() => restoreCut.value || restoringData.value ? restoreLine.value
  : [statusLine(props.item, now.value, startLimit.value), outOfMemory.value && typeof details.value.memory_mib === "number" ? say("overview.memoryLimit", { limit: memorySize(details.value.memory_mib) }) : ""].filter(Boolean).join(" · "));
/** The block's buttons one under another on a phone (51): when something is wrong, or there is one thing to do. */
const stacked = computed(() => ended.value || restoreCut.value || ["unresponsive", "starting"].includes(base.value.key));
const problem = computed(() => actions.problem(props.item));
/** What was last asked for did not come to be, and the service goes on as it was. */
const lastFailed = computed(() => unit.value?.failure && unit.value.failure.code !== "OPERATION_CANCELLED" && !ended.value && !props.item.activation ? unit.value.failure.code === "SERVICE_RESTART_GAVE_UP" ? say("reason.notStarted") : serviceReason(unit.value.failure) : "");

// ── the address ─────────────────────────────────────────────────────────────
const address = computed(() => panel.addressOf(props.item)), addressError = ref("");
let asking: AbortController | undefined;
async function askAddress() {
  asking?.abort();
  if (!serviceOpens(props.item, now.value) || actions.deleting(props.item)) return;
  const abort = new AbortController(); asking = abort;
  try { await panel.address(props.item, abort.signal); addressError.value = ""; }
  catch (cause) { if (!abort.signal.aborted) addressError.value = failureText(cause); }
}
watch([() => props.item.key, () => props.item.generation, () => props.item.state === "ready" || props.item.state === "degraded"], ([, , ready]) => { if (ready && !panel.addressFresh(props.item)) void askAddress(); }, { immediate: true });
onBeforeUnmount(() => asking?.abort());
async function copy() {
  if (!address.value) return;
  if (await copyPlainText(address.value)) toast(say("action.addressCopied"));
  else toast(say("action.copyFailed"), { tone: "error" });
}

// ── what it uses ────────────────────────────────────────────────────────────
const usage = ref<UnitUsage | null>(null);
let usageTimer: ReturnType<typeof setTimeout> | undefined, usageController: AbortController | undefined, ticket = 0;
const reads = computed(() => props.item.kind === "unit" && panel.shown.value && !!props.item.serviceId);
async function readUsage() {
  clearTimeout(usageTimer);
  if (!reads.value) return;
  const mine = ++ticket, abort = new AbortController(); usageController?.abort(); usageController = abort;
  // What it was given and its data come with the curves' own readings; a failure here only leaves them out.
  try { const value = await webUnitsApi.usage(props.item.id, abort.signal); if (mine === ticket) usage.value = value; }
  catch { /* the curves say what could not be read */ }
  if (mine === ticket && reads.value) usageTimer = setTimeout(() => { if (typeof document === "undefined" || document.visibilityState !== "hidden") void readUsage(); else usageTimer = setTimeout(() => void readUsage(), 10_000); }, ended.value ? 60_000 : 10_000);
}
watch([reads, () => props.item.state, () => props.item.generation], () => { if (reads.value) void readUsage(); else clearTimeout(usageTimer); }, { immediate: true });
onBeforeUnmount(() => { ticket++; clearTimeout(usageTimer); usageController?.abort(); });
const dataBytes = computed(() => usage.value?.storage?.data_bytes ?? props.item.site?.storage?.data_bytes);
/** The readings of the last hour for the curves, from the unit or from the conversation the service belongs to. */
const history = (since: number, signal: AbortSignal) => props.item.kind === "unit"
  ? webUnitsApi.usageHistory(props.item.id, since, signal)
  : webSitesApi.usage(panel.sessionId.value ?? "", props.item.id, since, signal);
/** The processors it runs with: CPU is drawn against them. A conversation's service tells them in its settings. */
const siteCpus = ref(0);
let siteAsking: AbortController | undefined;
watch([() => props.item.kind === "site" ? props.item.key : "", () => props.item.generation, () => panel.sessionId.value], async ([key]) => {
  siteAsking?.abort(); siteCpus.value = 0;
  const sid = panel.sessionId.value;
  if (!key || !sid) return;
  const abort = new AbortController(); siteAsking = abort;
  try { const found = await webSitesApi.config(sid, props.item.id, abort.signal); if (!abort.signal.aborted) siteCpus.value = found.running?.cpus || found.effective?.cpus || 0; }
  catch { /* the CPU curve is drawn without its limit */ }
}, { immediate: true });
onBeforeUnmount(() => siteAsking?.abort());
const cpuLimit = computed(() => (props.item.kind === "unit" ? usage.value?.resources.cpus : siteCpus.value) || undefined);
/** Its 资源 page: the curves, and the limits under them. A conversation's service has it as its third tab. */
function seeCurves() { panel.go(props.item.kind === "unit" ? { kind: "unit", id: props.item.id, tab: "resources" } : { kind: "site", id: props.item.id, tab: "config" }); }
/** 调高内存: its 资源 page, with the memory limit open for changing. */
function raiseMemory() { askToRaise(props.item.key, "memory_mib"); seeCurves(); }
const health = computed(() => unit.value?.last_health_check ?? props.item.site?.last_health_check);
const healthy = computed(() => base.value.key === "running");
/** What the health check says, with the path in the type of code. */
const healthParts = computed(() => {
  const found = health.value;
  // A time that was never set is not one to tell, nor is the check of a start that is over.
  if (!found || !(Date.parse(found.checked_at) > 0) || !["running", "unresponsive"].includes(base.value.key)) return null;
  const path = found.relative_path || "/", [before, after] = say(healthy.value ? "overview.healthy" : "overview.unhealthy", { path: "\u0000", time: when(found.checked_at, now.value) }).split("\u0000");
  return { before, path, after: after ?? "" };
});
const restarts = computed(() => usage.value?.restarts ?? 0);
</script>

<template>
  <div class="overview" tabindex="-1">
    <!-- 等你确认：排在最上面，一件一张（board 51、60（二）H） -->
    <section v-if="requests && (item.awaiting && requests.requests.value.length || requests.asks.value.length)" class="waiting" :aria-label="t('webServiceAsk.request.count', { n: waitingCount })">
      <h3 v-if="waitingCount" class="waiting-head">{{ t("webServiceAsk.request.count", { n: waitingCount }) }}</h3>
      <KeptCard v-for="ask in requests.asks.value" :key="ask.id" :ask="ask" :agent-name="panel.agentName.value" place="panel" :look="lookAt(ask)" @decided="requests.load()" />
      <template v-if="item.awaiting">
        <RequestCard v-for="request in requests.requests.value" :key="request.id" :item="item" :request="request" :requests="requests" />
      </template>
    </section>
    <!-- 最近的事：确认卡下面，状态上面（58） -->
    <RecentEvents v-if="item.kind === 'unit'" :item="item" />
    <!-- 现在怎么样 -->
    <section class="now" :aria-label="say('overview.now')">
      <div class="headline"><StatusDot :tone="restoreCut ? 'failed' : base.dot" /><h3>{{ title }}</h3></div>
      <p v-if="under" class="sub">{{ under }}</p>
      <p v-if="item.kind === 'site'" class="sub">{{ [say('line.withConversation'), leftWord(item.expiresAt, now)].join(' · ') }}</p>
      <p v-if="gaveUp && base.key === 'failed'" class="warn"><Warning /><span>{{ say('overview.gaveUp') }}</span></p>
      <!-- A newer version, unless its card above asks about it already. -->
      <p v-if="item.kind === 'unit' && item.latest > item.version && item.version > 0 && !item.activation && !requests?.requestOf(item.latest)" class="sub">{{ say('overview.newer', { n: item.latestLabel }) }}</p>
      <p v-if="lastFailed" class="warn"><Warning /><span>{{ say('overview.lastFailed', { reason: lastFailed }) }}</span></p>
      <p v-if="actions.pending(item)" class="sub" role="status">{{ say('overview.pending') }}</p>
      <p v-if="problem" class="problem" role="alert">{{ problem }}</p>
      <!-- One dark button, for what is likeliest wanted (58). Putting its data back is waited for. -->
      <div v-if="!restoringData" class="acts" :class="{ stacked }">
        <template v-if="restoreCut">
          <PgButton v-if="restoreFrom" variant="solid" :loading="backups.restoring.value === restoreFrom.id" :disabled="backups.held.value" data-testid="web-service-restore-again" @click="restoreFrom && backups.restore(restoreFrom)">{{ say('overview.restoreAgain') }}</PgButton>
          <PgButton :variant="restoreFrom ? 'outline' : 'solid'" :loading="actions.busy(item)" :disabled="!actions.canStart(item) && !actions.busy(item)" data-testid="web-service-start" @click="actions.start(item)">{{ say('overview.startAnyway') }}</PgButton>
        </template>
        <template v-else-if="ended">
          <PgButton v-if="outOfMemory && item.kind === 'unit'" variant="solid" data-testid="web-service-more-memory" @click="raiseMemory">{{ say('overview.moreMemory') }}</PgButton>
          <PgButton :variant="outOfMemory && item.kind === 'unit' ? 'outline' : 'solid'" :loading="actions.busy(item)" :disabled="!actions.canStart(item) && !actions.busy(item)" data-testid="web-service-start" @click="actions.start(item)">{{ say(base.key === 'failed' || item.kind === 'site' ? 'action.restartSite' : 'action.start') }}</PgButton>
          <PgButton v-if="base.key === 'failed'" variant="text" @click="panel.openItem(item, 'logs')">{{ say('overview.seeLogs') }}</PgButton>
          <PgButton v-if="base.key === 'notBuilt'" variant="text" @click="panel.go(item.kind === 'unit' ? { kind: 'unit', id: item.id, tab: 'versions' } : { kind: 'site', id: item.id, tab: 'builds' })">{{ say('overview.seeBuild') }}</PgButton>
        </template>
        <!-- Starting: only stopping it makes sense until it answers. -->
        <template v-else-if="base.key === 'starting'">
          <PgButton :disabled="!actions.canStop(item)" data-testid="web-service-stop" @click="actions.stop(item)">{{ say('action.stop') }}</PgButton>
        </template>
        <!-- Not answering: start it again, or see why. -->
        <template v-else-if="base.key === 'unresponsive'">
          <PgButton variant="solid" :loading="actions.busy(item)" :disabled="!actions.canRestart(item) && !actions.busy(item)" data-testid="web-service-restart" @click="actions.restart(item)">{{ say(item.kind === 'unit' ? 'action.restart' : 'action.restartSite') }}</PgButton>
          <PgButton variant="text" @click="panel.openItem(item, 'logs')">{{ say('overview.seeLogs') }}</PgButton>
        </template>
        <template v-else>
          <PgButton variant="solid" :disabled="!actions.canOpen(item)" data-testid="web-service-overview-open" @click="actions.open(item)"><template #icon><OpenExternal /></template>{{ say('action.open') }}</PgButton>
          <!-- While another version is put in its place, these two are grey, not busy (58). -->
          <PgButton :loading="actions.busy(item)" :disabled="!actions.canRestart(item) && !actions.busy(item)" data-testid="web-service-restart" @click="actions.restart(item)">{{ say(item.kind === 'unit' ? 'action.restart' : 'action.restartSite') }}</PgButton>
          <PgButton :disabled="!actions.canStop(item)" data-testid="web-service-stop" @click="actions.stop(item)">{{ say('action.stop') }}</PgButton>
        </template>
      </div>
      <p v-if="item.kind === 'site'" class="note">{{ say('site.restartHint') }}</p>
    </section>

    <!-- 留下来 -->
    <section v-if="item.kind === 'site' && panel.canKeep.value" class="keep">
      <p>{{ say('site.keepHint') }}</p>
      <PgButton size="sm" :loading="panel.keeping.value === item.id" :disabled="actions.busy(item)" data-testid="web-service-page-keep" @click="actions.keep(item)"><template #icon><Pin /></template>{{ say('action.keep') }}</PgButton>
    </section>

    <!-- 访问地址 -->
    <section v-if="address || addressError || !ended" class="block">
      <h4>{{ say('overview.address') }}</h4>
      <div v-if="address" class="address"><span class="address-text">{{ address }}</span><PgIconButton :size="28" :label="say('action.copyAddress')" @click="copy"><Copy /></PgIconButton></div>
      <p v-else class="note" :class="{ bad: !!addressError }">{{ addressError || say('overview.addressLater') }}</p>
      <p v-if="address" class="note">{{ say(item.kind === 'unit' ? 'overview.addressFixed' : 'site.addressFixed') }}</p>
    </section>

    <!-- 用量：一行数字，曲线在资源页（照用户 11-27 夜的话改） -->
    <UsageSummary v-if="item.serviceId" class="block" :source="item.key" :load="history" :cpu-limit="cpuLimit" :stopped-at-memory="ended && outOfMemory" @curves="seeCurves" />

    <!-- 健康 -->
    <section v-if="health && healthParts && !ended" class="block">
      <h4>{{ say('overview.health') }}</h4>
      <p class="health"><Check v-if="healthy" class="ok" aria-hidden="true" /><Warning v-else class="bad-mark" /><span>{{ healthParts.before }}<code>{{ healthParts.path }}</code>{{ healthParts.after }}</span></p>
      <p v-if="item.kind === 'unit' && usage" class="note indent">{{ restarts ? say('overview.restarts', { n: restarts }, restarts) : say('overview.noRestarts') }}</p>
    </section>

    <!-- 运行数据 -->
    <section v-if="item.kind === 'unit' || dataBytes !== undefined || item.site?.storage_warning" class="block">
      <h4>{{ say('overview.data') }}</h4>
      <p v-if="dataBytes !== undefined" class="value">{{ formatSize(dataBytes, locale) }}</p>
      <p v-if="unit?.storage_warning || item.site?.storage_warning" class="warn" role="status"><Warning /><span>{{ say('overview.storageWarning') }}</span></p>
      <p class="note">{{ say(item.kind === 'unit' ? 'overview.dataStays' : 'site.dataGoes') }}</p>
      <!-- Its backups (the unit line's 2.2): a part of the page of its own, fetched when it is shown. -->
      <BackupsBlock v-if="item.kind === 'unit'" :item="item" :active="panel.shown.value" />
    </section>

    <!-- 谁能改 -->
    <section v-if="item.kind === 'unit'" class="block">
      <h4>{{ say('overview.who') }}</h4>
      <template v-if="item.detached">
        <p class="note">{{ say('overview.whoGone') }}</p>
        <div class="move"><PgButton size="sm" :loading="panel.unitBusy.value[item.id] === 'move'" :disabled="actions.busy(item)" data-testid="web-service-move" @click="actions.moveHere(item)"><template #icon><ArrowUpRight /></template>{{ say('action.moveHere') }}</PgButton></div>
      </template>
      <p v-else-if="panel.agentName.value" class="chips"><span class="chip">{{ panel.agentName.value }}</span></p>
      <EditorAccess :unit-id="item.id" />
    </section>
  </div>
</template>

<style scoped>
.overview { overflow: auto; overscroll-behavior: contain; padding: 16px; display: flex; flex-direction: column; gap: 20px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); outline: none; }
.now, .block { display: flex; flex-direction: column; min-width: 0; }
/* The cards that wait are 8 apart, and 16 above what is below them (51). */
/* What waits for the owner: a line that counts it, then one card each (board 60（二）H). */
.waiting { display: flex; flex-direction: column; gap: 8px; }
.waiting-head { display: flex; align-items: center; height: 24px; margin: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; color: var(--el-text-color-secondary); }
.headline { display: flex; align-items: center; gap: 10px; min-width: 0; }
.headline h3 { min-width: 0; margin: 0; font-size: var(--pg-font-body); line-height: 1.5rem; font-weight: 600; overflow-wrap: anywhere; }
.sub { margin: 2px 0 0; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.warn { display: flex; gap: 8px; margin: 6px 0 0; color: var(--pg-warning-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }
.warn svg { flex: none; width: 16px; height: 16px; margin-top: 1px; }
.problem { margin: 6px 0 0; color: var(--pg-danger-text); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.acts { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 12px; }
.acts :deep(.pg-btn) { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.note { margin: 6px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); overflow-wrap: anywhere; }
.note.bad { color: var(--pg-danger-text); }
.note.indent { margin-top: 4px; padding-left: 24px; }
.keep { display: flex; align-items: center; gap: 12px; padding: 12px 12px 12px 14px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-card); background: var(--el-fill-color-extra-light); }
.keep p { flex: 1 1 auto; min-width: 0; margin: 0; color: var(--el-text-color-regular); }
.block h4 { display: flex; align-items: center; justify-content: space-between; gap: 8px; min-height: 24px; margin: 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; }
.address { display: flex; align-items: center; gap: 8px; height: 36px; margin-top: 4px; padding: 0 4px 0 12px; border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); }
.address-text { flex: 1 1 auto; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--el-text-color-regular); font-family: var(--pg-mono); font-size: var(--pg-font-note); line-height: var(--pg-line-note); user-select: all; }
.health { display: flex; align-items: flex-start; gap: 8px; margin: 2px 0 0; overflow-wrap: anywhere; }
.health code { font: var(--pg-font-note)/var(--pg-line-aux) var(--pg-mono); }
.health svg { flex: none; width: 16px; height: 16px; margin-top: 2px; }
.ok { color: var(--pg-success-text); }
.bad-mark { color: var(--pg-warning-text); }
.value { margin: 2px 0 0; color: var(--el-text-color-regular); }
.move { display: flex; margin-top: 8px; }
.chips { display: flex; flex-wrap: wrap; gap: 6px; margin: 4px 0 0; }
.chip { padding: 1px 6px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color-light); color: var(--el-text-color-regular); font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 500; }
/* A phone (58, 66): the block's buttons share the row, 44 high; once it stopped, one under another with the
   likeliest on top. The address is a row of 44. */
@media (max-width: 599px) {
  .acts { display: grid; grid-auto-flow: column; grid-auto-columns: minmax(0, 1fr); }
  .acts > :deep(.pg-btn) { min-width: 0; height: 44px; }
  .acts.stacked { grid-auto-flow: row; }
  .address { height: 44px; padding-right: 8px; }
}
</style>

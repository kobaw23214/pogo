<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, onBeforeUnmount, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { usePopoverFocus } from "@/a11y/popoverFocus";
import { ChevronRight } from "@/components/icons/lineIcons";
import ContextRing from "./ContextRing.vue";
import { entryLabel } from "@/agent/contextWords";
import { breakdownFromSession, breakdownFromWire, contextBreakdown, formatTokens, formatWindow, type ContextBreakdownWire, type BreakdownItem, type ContextDetail, type RowKey, type DeferredKey } from "@/agent/contextBreakdown";
import { api } from "@/api/client";
import ContextBreakdown from "./ContextBreakdown.vue";
import { chooseLever, contextLevel, createContextEstimator } from "@/agent/contextEstimate";
import { createContextUsageReader, projectContextMessages } from "@/agent/contextUsage";
import { compactionReduction } from "@/agent/compactionPresentation";
import type { CompactionView, ContextMessage, Message, OverheadPart, ToolResult, Usage } from "@/api/types";

// Three layers now. The button answers "how much runway is left" at a glance; the
// popover answers "what is eating it"; and the footer answers "so what do I do",
// which the breakdown is the only thing in the app able to decide.
//
// That last layer is why the breakdown earns its complexity. Old tool output is
// dropped from the prompt automatically and can be fetched again, so a
// tools-dominated context is already being managed and compaction would buy
// little. Conversation text is the shape nothing handles by itself, and the one
// compaction exists for. Same numbers, opposite advice — see `lever`.
//
// The absolute number is the server's measured or estimated prompt size;
// character estimates only split it up.
const props = defineProps<{
  /** The conversation, for the server's breakdown of its context (core-context). */
  sessionId?: string | null;
  /** used is the latest turn's prompt size, not the session total. */
  used: number;
  /** A retained reading from a previous model is approximate until measured again. */
  estimated?: boolean;
  /** window is 0 for a model that is not in the catalog; the meter hides itself. */
  window: number;
  /** overhead is the server's fixed-cost estimate (system prompt + tool schemas). */
  overhead: number;
  /** What overhead is made of, itemized by the server in the same units. */
  overheadBreakdown?: OverheadPart[];
  messages: Message[];
  results: Record<string, ToolResult>;
  /** Compacted model-facing history; undefined for an ordinary session. */
  contextMessages?: ContextMessage[];
  latestCompaction?: CompactionView | null;
  /**
   * clearTrigger is the prompt size at which the server starts dropping old tool
   * results, 0 when clearing is off. The warning bands are measured against it — see
   * contextLevel for why fractions of the window are the wrong thing to use.
   */
  clearTrigger?: number;
  /** disabled while a run is in flight — compacting mid-run returns 409. */
  disabled?: boolean;
  /** compacting is true for the length of the summarising call, which is a turn. */
  compacting?: boolean;
  /** Session-cumulative billing, folded in from the old UsageMeter: the meter's
   * question is "how much runway is left", this section's is "what has the
   * session burned" — one entry point, two ledgers. Absent/zero hides it. */
  usage?: Usage;
}>();

const emit = defineEmits<{ compact: [] }>();

const { t, te, locale } = useI18n();

const open = ref(false);
const entryButton = ref<HTMLButtonElement | null>(null);
// Opened from the keyboard, focus goes in and comes back (a11y/popoverFocus.ts).
usePopoverFocus(open, ".ctx-pop");

// Settled messages and results are immutable (the stream appends, never edits
// in place), so the per-object cache turns each event's transcript rescan into
// lookups for everything but the newcomer.
const estimator = createContextEstimator();
const readContextUsage = createContextUsageReader();
const reading = computed(() => readContextUsage(props));

// Character estimates of what was said and of what tools sent back, for the
// one judgement on this panel: whether compacting would help (chooseLever).
// Thinking blocks are left out: they are not replayed to the model, so they
// occupy nothing.
const raw = computed(() => {
  let user = 0;
  let assistant = 0;
  let tools = 0;
  const projected = projectContextMessages(props.contextMessages);
  for (const m of projected?.messages ?? props.messages) {
    const { tokens } = estimator.ofMessage(m);
    if (m.role === "user") user += tokens;
    else assistant += tokens;
  }
  for (const r of projected?.results ?? Object.values(props.results)) tools += estimator.ofResult(r);
  return { user, assistant, tools };
});

const total = computed(() => reading.value.used);

const percent = computed(() => {
  return reading.value.percent;
});

const usagePrefix = computed(() => reading.value.source === "estimated" ? "~" : "");
const sourceNote = computed(() => t(`contextMeter.sources.${reading.value.source}`));

const level = computed(() => contextLevel(total.value, props.window, props.clearTrigger));

// ── Session-cumulative ledger (merged UsageMeter) ──────────────────────────
// cache_read is a slice of input, not an addition (llm.Usage on the Go side):
// the rows below keep that arithmetic visible instead of letting the reader
// add them up wrong.
const uTotal = computed(() => (props.usage ? props.usage.input + props.usage.output : 0));
const cachePct = computed(() => {
  const u = props.usage;
  if (!u?.cache_read || !u.input) return 0;
  return Math.round((u.cache_read / u.input) * 100);
});
const fresh = computed(() =>
  props.usage ? Math.max(props.usage.input - (props.usage.cache_read ?? 0), 0) : 0,
);
const grouped = (n: number) => n.toLocaleString(locale.value);

// The entry's name, for its tip and for a screen reader: what it is and the
// numbers behind the ring. The rest — where the reading comes from, what the
// conversation has spent — is in the panel, a click away.
const hint = computed(() => percent.value === null || reading.value.source === "unknown"
  ? t("contextUsage.entryUnknown")
  : t("contextUsage.entryTip", { pct: Math.round(percent.value), used: usagePrefix.value + short(total.value), window: formatWindow(props.window) }));

// Which mechanism this shape calls for. Extracted rather than inlined because it is
// the one piece of judgement on this panel, and advice that is wrong is worse than
// no advice — see chooseLever for the asymmetry it encodes.
const lever = computed(() => {
  const r = raw.value;
  return chooseLever(r.user, r.assistant, r.tools);
});

// An empty session has nothing a summary could replace: the button says so
// instead of offering a no-op that would still spend a model call.
const empty = computed(() => props.messages.length === 0);
const compactionStatus = computed(() => {
  const compaction = props.latestCompaction;
  if (!compaction) return null;
  const current = compaction.after >= props.messages.length;
  const reduction = compactionReduction(compaction.before_tokens, compaction.after_tokens);
  const key = reduction === null ? "statusSummary" : current ? "statusCurrent" : "statusPrevious";
  return { current, text: t(`contextMeter.compact.${key}`, { n: compaction.before, pct: reduction ?? 0 }) };
});
const alreadyCompacted = computed(() => compactionStatus.value?.current === true && props.contextMessages?.length === 1);

function askCompact() {
  if (props.disabled || props.compacting || empty.value || alreadyCompacted.value) return;
  open.value = false;
  emit("compact");
}

// ── What the context holds, by category (ui-details 26, after Claude Code's panel) ──
// The breakdown is the server's: the request's measured size and its own
// itemization of the fixed part; ContextBreakdown draws it.
// The server's own breakdown (GET /api/sessions/{sid}/context, core-context's
// handover "怎么接"), asked for when the panel opens and again, while it is
// open, after a run ends, a compaction or a change of window. Until it
// answers — or when this server has none (404), or a run is not measured yet
// (409) — the panel is drawn from what the conversation itself carries.
const served = ref<ContextBreakdownWire | null>(null);
let asking: AbortController | null = null;
async function askServer() {
  const sid = props.sessionId;
  if (!sid || !open.value) return;
  asking?.abort();
  const controller = new AbortController();
  asking = controller;
  try {
    const wire = await api.sessionContext(sid, controller.signal);
    if (asking === controller && props.sessionId === sid && open.value) served.value = wire && Array.isArray(wire.categories) ? wire : null;
  } catch {
    if (asking === controller && props.sessionId === sid) served.value = null;
  }
}
watch(() => props.sessionId, () => {
  asking?.abort();
  asking = null;
  served.value = null;
  detailTrigger = null;
  detailOpen.value = false;
  cancelDetail();
  if (open.value) void askServer();
}, { flush: "sync" });
watch(open, (isOpen) => { if (!isOpen) { asking?.abort(); asking = null; } });
watch([open, () => props.used, () => props.latestCompaction, () => props.window], () => { if (open.value) void askServer(); });
const breakdown = computed(() => contextBreakdown(served.value ? breakdownFromWire(served.value) : breakdownFromSession({
  used: total.value,
  window: props.window,
  overhead: props.overhead,
  parts: props.overheadBreakdown,
  estimated: reading.value.source === "estimated",
})));
/** A reading the server has: the session's own may still be unknown. */
const breakdownUnknown = computed(() => !served.value && reading.value.source === "unknown");
/** The footer's words: how far automatic compaction is, or, until the server says where it starts, the room left. */
const roomText = computed(() => {
  if (breakdownUnknown.value) return "";
  const view = breakdown.value;
  return view.untilCompact !== null
    ? t("contextBreakdown.untilCompact", { size: formatWindow(view.untilCompact) })
    : t("contextBreakdown.roomLeft", { size: formatWindow(view.free) });
});

// Details live outside the popover so opening a dialog cannot unmount its content.
// Every response is tied to both a session and the selected snapshot item.
const detailOpen = ref(false);
let detailTrigger: HTMLElement | null = null;
const detailItem = ref<BreakdownItem | null>(null);
const detailCategory = ref<RowKey | DeferredKey>("systemPrompt");
const detail = ref<ContextDetail | null>(null);
const detailLoading = ref(false);
const detailError = ref(false);
let detailRequest: AbortController | null = null;
function cancelDetail() {
  detailRequest?.abort();
  detailRequest = null;
  detailLoading.value = false;
  detail.value = null;
  detailError.value = false;
}
const detailTitle = computed(() => {
  const name = detailItem.value?.name;
  const key = `contextBreakdown.parts.${name}`;
  if ((detailCategory.value === "systemPrompt" || detailCategory.value === "mcpInstructions") && te(key)) return t(key);
  return detail.value?.title || name || t("contextBreakdown.detailTitle");
});
const detailTokenLabel = computed(() => {
  if (detailItem.value?.status === "on_demand") return "contextBreakdown.detailOnDemandTokens";
  if (detailCategory.value === "memory" || detail.value?.kind === "skill_available" || (detailCategory.value === "skills" && detailItem.value?.status === "available")) return "contextBreakdown.detailIndexTokens";
  return "contextBreakdown.detailTokens";
});
const detailNote = computed(() => {
  if (detail.value?.kind === "skill_available") return t("contextBreakdown.detailSkillAvailable");
  if (detailCategory.value === "memory") return t("contextBreakdown.detailMemoryIndex");
  if (detailCategory.value === "memoryRead") return t("contextBreakdown.detailMemoryRead");
  return t("contextBreakdown.detailSnapshot");
});
async function loadDetail() {
  const sid = props.sessionId, id = detailItem.value?.detailId;
  if (!sid || !id || !detailOpen.value) return;
  cancelDetail();
  const controller = new AbortController();
  detailRequest = controller;
  detailLoading.value = true;
  try {
    const result = await api.sessionContextDetail(sid, id, controller.signal);
    if (detailRequest === controller && props.sessionId === sid && detailItem.value?.detailId === id && detailOpen.value) detail.value = result;
  } catch {
    if (detailRequest === controller && props.sessionId === sid && detailOpen.value) detailError.value = true;
  } finally {
    if (detailRequest === controller) { detailRequest = null; detailLoading.value = false; }
  }
}
function inspectContext(item: BreakdownItem, category: RowKey | DeferredKey, trigger: HTMLElement) {
  if (!item.detailId || !props.sessionId) return;
  cancelDetail();
  detailTrigger = trigger;
  detailItem.value = item;
  detailCategory.value = category;
  detailOpen.value = true;
  void loadDetail();
}
function refreshDetailIndex() {
  detailOpen.value = false;
  void askServer();
}
// The dialog is teleported outside the panel. Ignore the popover's blur and
// outside-click dismissals until the dialog has finished leaving.
function setPanelVisible(visible: boolean) {
  if (!detailItem.value) open.value = visible;
}
function restoreDetailFocus() {
  detailItem.value = null;
  const trigger = detailTrigger;
  detailTrigger = null;
  if (trigger) (open.value && trigger.isConnected ? trigger : entryButton.value)?.focus({ preventScroll: true });
}
watch(detailOpen, (isOpen) => { if (!isOpen) cancelDetail(); });
onBeforeUnmount(() => { asking?.abort(); cancelDetail(); });

// Esc closes the panel from the entry too: the popover only hears the key
// once focus is inside it, and it opens with focus still on the entry.
function closeFromEntry(event: KeyboardEvent) {
  if (!open.value) return;
  event.stopPropagation();
  event.preventDefault();
  open.value = false;
}
/** What the entry says beside its ring. */
const entryText = computed(() => entryLabel(level.value, percent.value));
/** The conversation's bill, folded away until asked for. */
const usageOpen = ref(false);

// Tokens are written one way across the panel and its ring (walkthrough 23):
// the panel's ("11.0k / 200k"), where the ring said "11.0K" and the bill
// "83.1K" beside it.
const short = (n: number) => (n >= 1000 ? formatTokens(n) : String(Math.round(n)));
</script>

<template>
  <el-popover
    v-if="window"
    :visible="open"
    :hide-after="0"
    @update:visible="setPanelVisible"
    placement="top-start"
    trigger="click"
    role="dialog"
    :width="380"
    teleported
    :popper-options="{ modifiers: [{ name: 'preventOverflow', options: { altAxis: true, tether: false, padding: 12 } }] }"
    popper-class="ctx-pop"
  >
    <template #reference>
      <!-- The entry (ui-details 26): a ring and the percentage. Past 70% it says
           what the number is, near the top that it is nearly full — the words
           carry what the colour does. -->
      <button ref="entryButton" type="button" class="meter-btn tip" :class="level" :data-tip="open ? undefined : hint" :aria-label="hint" :aria-expanded="open" data-testid="context-entry" @keydown.esc="closeFromEntry">
        <ContextRing :percent="percent" />
        <span class="meter-text">{{ entryText }}</span>
      </button>
    </template>

    <div class="ctx-pop-content" data-testid="context-panel">
      <!-- What the context holds, by category: how much of how much, a bar in
           segments, a row a category (ui-details 26, after Claude Code's panel). -->
      <ContextBreakdown :view="breakdown" :unknown="breakdownUnknown" :stale="!!served?.stale" @inspect="inspectContext" />

      <div class="act">
        <div v-if="compactionStatus" class="compaction-status" data-testid="context-compaction-status">
          <span class="status-mark" aria-hidden="true" />
          <span>{{ compactionStatus.text }}</span>
        </div>
        <p v-if="compactionStatus?.current" class="advice compacted">{{ t("contextMeter.compact.currentAdvice") }}</p>
        <div class="ctx-foot">
        <span class="ctx-room" data-testid="context-room">{{ roomText }}</span>
        <button
          class="compact-btn"
          :class="{ suggested: level !== 'low' && !empty && !compactionStatus?.current && lever?.kind === 'conversation' }"
          :disabled="disabled || compacting || empty || alreadyCompacted"
          v-tip="
            disabled
              ? t('contextMeter.compact.disabledTitle')
              : empty
                ? t('contextMeter.compact.emptyTitle')
                : alreadyCompacted
                  ? t('contextMeter.compact.doneTitle')
                  : t('contextMeter.compact.title')
          "
          @click="askCompact"
        >
          {{
            compacting
              ? t("contextMeter.compact.compacting")
              : empty
                ? t("contextMeter.compact.emptyLabel")
                : alreadyCompacted
                  ? t("contextMeter.compact.doneLabel")
                  : compactionStatus?.current
                    ? t("contextMeter.compact.again")
                    : t("contextMeter.compact.label")
          }}
        </button>
        </div>
      </div>


      <!-- What the conversation has spent so far: a second ledger, folded away
           by default — the question here is the room left, not the bill. -->
      <div v-if="usage && uTotal > 0" class="usage-sec">
        <button type="button" class="usage-head" :aria-expanded="usageOpen" data-testid="context-usage-toggle" @click="usageOpen = !usageOpen">
          <el-icon class="chev" :class="{ down: usageOpen }"><ChevronRight /></el-icon>
          <span class="name">{{ t("contextUsage.sessionUsage") }}</span>
          <span v-if="cachePct" class="cache-tag">{{ cachePct }}%</span>
          <span class="val">{{ short(uTotal) }}</span>
        </button>
        <template v-if="usageOpen">
          <div class="urows">
          <div class="urow">
            <span class="name">{{ t("contextMeter.usageRows.inputTotal") }}</span>
            <span class="val">{{ grouped(usage.input) }}</span>
          </div>
          <div v-if="usage.cache_read" class="urow sub">
            <span class="name">{{ t("contextMeter.usageRows.cacheHit") }}</span>
            <span class="val cache">{{ grouped(usage.cache_read) }}</span>
          </div>
          <div class="urow" :class="{ sub: usage.cache_read }">
            <span class="name">{{ t("contextMeter.usageRows.billedInput") }}</span>
            <span class="val">{{ grouped(fresh) }}</span>
          </div>
          <div class="urow">
            <span class="name">{{ t("contextMeter.usageRows.output") }}</span>
            <span class="val">{{ grouped(usage.output) }}</span>
          </div>
          <div v-if="usage.reasoning" class="urow sub">
            <span class="name">{{ t("contextMeter.usageRows.reasoning") }}</span>
            <span class="val">{{ grouped(usage.reasoning) }}</span>
          </div>
          </div>
          <p class="reading-source" data-testid="context-reading-source">{{ sourceNote }}</p>
          <p class="foot">{{ t("contextMeter.foot") }}</p>
        </template>
      </div>
      <p v-else class="reading-source" data-testid="context-reading-source">{{ sourceNote }}</p>
    </div>
  </el-popover>
  <el-dialog v-model="detailOpen" :title="detailTitle" width="min(880px, calc(100vw - 32px))" append-to-body align-center destroy-on-close class="ctx-detail-dialog" @closed="restoreDetailFocus">
    <div class="ctx-detail">
      <p class="ctx-detail-note">{{ detailNote }}</p>
      <p v-if="detailItem" class="ctx-detail-meta">{{ t(detailTokenLabel, { n: Math.round(detailItem.tokens).toLocaleString(locale) }) }}</p>
      <div v-if="detailLoading" class="ctx-detail-loading" role="status" aria-live="polite">
        <span>{{ t("contextBreakdown.detailLoading") }}</span>
        <span v-for="n in 4" :key="n" class="ctx-detail-skeleton" aria-hidden="true" />
      </div>
      <div v-else-if="detailError" class="ctx-detail-error" role="alert">
        <p>{{ t("contextBreakdown.detailError") }}</p>
        <el-button @click="loadDetail">{{ t("contextBreakdown.detailRetry") }}</el-button>
        <el-button text @click="refreshDetailIndex">{{ t("contextBreakdown.detailRefresh") }}</el-button>
      </div>
      <template v-else-if="detail">
        <p v-if="detail.path" class="ctx-detail-path"><span>{{ t("contextBreakdown.detailPath") }}: </span>{{ detail.path }}</p>
        <p v-if="detail.description" class="ctx-detail-description">{{ detail.description }}</p>
        <pre v-if="detail.content" class="ctx-detail-content" tabindex="0">{{ detail.content }}</pre>
        <p v-else class="ctx-detail-note">{{ t("contextBreakdown.detailEmpty") }}</p>
      </template>
    </div>
  </el-dialog>
</template>

<style scoped lang="scss">
.ctx-detail { max-height: min(72dvh, 760px); overflow-y: auto; scrollbar-gutter: stable; }
.ctx-detail-note, .ctx-detail-meta, .ctx-detail-path { margin: 0 0 12px; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: 1.6; }
.ctx-detail-path { overflow-wrap: anywhere; }
.ctx-detail-description { margin: 0 0 12px; color: var(--el-text-color-regular); white-space: pre-wrap; overflow-wrap: anywhere; }
.ctx-detail-content { margin: 0; padding: 16px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); color: var(--el-text-color-primary); font-family: var(--pg-font-mono, ui-monospace, monospace); font-size: var(--pg-font-note); line-height: 1.65; white-space: pre-wrap; overflow-wrap: anywhere; tab-size: 2; }
.ctx-detail-content:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: -2px; }
.ctx-detail-loading { display: flex; flex-direction: column; gap: 12px; padding: 12px 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); }
.ctx-detail-skeleton { height: 16px; border-radius: var(--pg-radius-tag); background: var(--el-fill-color); animation: var(--pg-skeleton); }
.ctx-detail-skeleton:nth-last-child(1) { width: 62%; }
.ctx-detail-skeleton:nth-last-child(2) { width: 82%; }

/* The entry (ui-details 26): a 14px ring and the percentage, in the row's own
   quiet voice while there is room; an amber then a red pill, with words,
   once there is less. */
.meter-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 9px;
  border: 1px solid transparent;
  border-radius: var(--pg-radius-control);
  background: transparent;
  color: var(--el-text-color-regular);
  font-size: var(--pg-font-note);
  line-height: 1;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  cursor: pointer;
  transition: background var(--pg-dur-fast) var(--pg-ease);

  &:hover {
    background: var(--el-fill-color-light);
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }

  &.mid {
    border-color: color-mix(in srgb, var(--el-color-warning) 45%, transparent);
    background: var(--el-color-warning-light-9);
    color: var(--pg-warning-text);
  }

  &.high {
    border-color: color-mix(in srgb, var(--el-color-danger) 45%, transparent);
    background: var(--el-color-danger-light-9);
    color: var(--pg-danger-text);
  }
}

/* In a narrow input card (board 05: under 560) every control of the row gives
   up its name. Here the ring stays, and so do its words once they are a
   warning. The rule lives with the entry rather than with the row, so the row
   can be rearranged without knowing what is inside this button. */
@container composer (max-width: 560px) {
  .meter-btn:not(.mid):not(.high) .meter-text {
    display: none;
  }
}

:global(.ctx-pop) {
  padding: 16px !important;
  border-radius: var(--pg-radius-card) !important;
  max-width: calc(100vw - 24px);
  box-sizing: border-box;
}

.ctx-pop-content {
  max-height: min(720px, calc(100dvh - 48px));
  overflow-y: auto;
  scrollbar-gutter: stable;
}
.reading-source { margin: 8px 0 0; color: var(--el-text-color-secondary); font-size: var(--pg-font-note); line-height: var(--pg-line-note); }

@media (max-width: 640px) {
  .panel-hint { display: none; }
}

.act {
  margin-top: 12px;
}

/* The footer: how far automatic compaction is, and the way to do it now. */
.ctx-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding-top: 10px;
  border-top: 1px solid var(--el-border-color-extra-light);
}
.ctx-room {
  min-width: 0;
  color: var(--el-text-color-secondary);
  font-size: var(--pg-font-note);
  line-height: var(--pg-line-note);
  font-variant-numeric: tabular-nums;
}
.ctx-foot .compact-btn {
  flex: none;
  width: auto;
  padding: 0 12px;
}

.compaction-status {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  margin: 0 0 10px;
  padding: 9px 10px;
  border: 1px solid var(--el-color-success-light-7);
  border-radius: var(--pg-radius-control);
  background: var(--el-color-success-light-9);
  color: var(--pg-success-text);
  font-size: var(--pg-font-note);
  line-height: 1.6;
}
.status-mark {
  flex: 0 0 6px;
  width: 6px;
  height: 6px;
  margin-top: 5px;
  border-radius: 50%;
  background: currentColor;
}

.advice {
  margin: 0 0 8px;
  font-size: var(--pg-font-note);
  line-height: 1.6;
  color: var(--el-text-color-regular);

  strong {
    font-weight: 600;
    color: var(--el-text-color-primary);
  }
}

.compact-btn {
  width: 100%;
  height: 32px;
  border: 1px solid var(--el-border-color);
  border-radius: var(--pg-radius-control);
  background: transparent;
  font-size: var(--pg-font-ui);
  color: var(--el-text-color-primary);
  cursor: pointer;
  transition:
    background var(--pg-dur-fast) var(--pg-ease), border-color var(--pg-dur-fast) var(--pg-ease);

  &:hover:not(:disabled) {
    background: var(--el-fill-color-light);
  }

  /* Suggested only when the breakdown says so: a button that always looks like
     the recommended action stops carrying information. */
  &.suggested {
    border-color: var(--el-color-primary);
    color: var(--pg-accent-text);
  }

  &:disabled {
    opacity: 0.5;
    cursor: default;
  }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 1px;
  }
}

.foot {
  margin: 6px 0 0;
  font-size: var(--pg-font-note);
  line-height: 1.5;
  color: var(--el-text-color-secondary);
}

.usage-sec {
  margin-top: 12px;
}

/* The conversation's bill: one line until it is opened. */
.usage-head {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  min-height: 28px;
  padding: 0;
  border: 0;
  background: none;
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: var(--pg-font-aux);
  text-align: left;
  cursor: pointer;

  &:hover { color: var(--el-text-color-primary); }

  &:focus-visible {
    outline: 2px solid var(--el-color-primary);
    outline-offset: 2px;
    border-radius: var(--pg-radius-tag);
  }

  .chev {
    font-size: 0.75rem;
    transition: transform var(--pg-dur-fast) var(--pg-ease);

    &.down { transform: rotate(90deg); }
  }

  .val {
    margin-left: auto;
    font-variant-numeric: tabular-nums;
  }
}

.cache-tag {
  padding: 1px 7px;
  border-radius: var(--pg-radius-control);
  background: color-mix(in srgb, var(--el-color-success) 12%, transparent);
  color: var(--pg-success-text);
  font-size: var(--pg-font-note);
}

.urow {
  display: flex;
  align-items: center;
  padding: 3px 2px;
  font-size: 0.75rem;

  .name {
    color: var(--el-text-color-regular);
  }

  &.sub .name {
    padding-left: 12px;
    color: var(--el-text-color-secondary);
  }

  .val {
    margin-left: auto;
    font-variant-numeric: tabular-nums;
    color: var(--el-text-color-primary);

    &.cache {
      color: var(--pg-success-text);
    }
  }
}
</style>

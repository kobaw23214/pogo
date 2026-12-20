<script setup lang="ts">
import { computed, defineAsyncComponent, inject, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from "vue";
import PgButton from "./base/PgButton.vue";
import PgMenu from "./base/PgMenu.vue";
import { vTip } from "./base/tip";
import { gateMoreItems } from "@/agent/gateMore";
import BlockGlyph from "./blocks/BlockGlyph.vue";
import { ROOM_GATE_POLICY } from "@/agent/roomGate";
import { useI18n } from "vue-i18n";
import type { PendingGate, RuleSpec } from "@/api/types";
import { approvalUiKey } from "@/agent/approvalState";
import { summarizeGate } from "@/agent/gateSummary";
import { defaultGroupName, ruleLabelFor } from "@/agent/allowRules";
import { formatCountdown } from "@/agent/timeText";
import { resolveToolIdentity, useToolIdentityCatalog } from "@/agent/toolIdentity";
import { webServicesPanelKey } from "./web-services/panelKey";
import { webUnitsApi } from "@/api/webUnits";
import { storeAskedSecret } from "@/agent/webServiceAsks";
import { failureText } from "@/api/webServiceErrors";
import { toast } from "@/components/base";
import { Check, Code, Delete, Edit, Forward, Globe, Lock, Sparkles, Terminal, Tool, Warning } from "@/components/icons/lineIcons";

// What a proposed version changes, file by file, when asked for (board 54).
const SwapChanges = defineAsyncComponent(() => import("./web-service-steps/SwapChanges.vue"));

/**
 * The confirmation card (board 01).
 *
 * One question, the thing being decided, and the answer. It is shown once, above
 * the composer (ApprovalBar); the step in the transcript only says that it is
 * waiting. What it shows is worked out in agent/gateSummary.ts — a command as
 * a command, a file change as the change, anything else as labelled lines —
 * never the call's arguments as JSON.
 *
 * Keys, while focus is on the card: Enter takes the primary answer and Esc
 * refuses. A call that matched a danger pattern swaps them around — its
 * primary answer is to refuse, so a reflexive Enter cannot run it — and it
 * cannot be remembered.
 */
const { t, locale } = useI18n();

const props = defineProps<{
  gate: PendingGate;
  /** live is false when the gate can no longer be answered here. */
  live: boolean;
  /** Kept for callers of the old two-size card; there is one size now. */
  compact?: boolean;
  serverOffset?: number | null;
  /** Group conversations: set when another member decides; names who. */
  waitingFor?: string;
  /** Group conversations: every call is confirmed on its own. */
  noRemember?: boolean;
  /** The conversation's working directory, named on a command's card. */
  cwd?: string;
}>();
// The open conversation's room rules reach cards that no prop path does;
// explicit props still win.
const roomGate = inject(ROOM_GATE_POLICY, null);
const waitingLine = computed(() => props.waitingFor || roomGate?.value.waitingFor || "");
const rememberOff = computed(() => !!props.noRemember || !!roomGate?.value.noRemember);

const emit = defineEmits<{
  decide: [{ allow: boolean; args?: unknown; remember?: "tool" | "command" | "rule"; rule?: RuleSpec; reason?: string }];
  freeze: [];
  thaw: [];
}>();
const approval = inject(approvalUiKey, undefined);
const toolCatalog = useToolIdentityCatalog();
const toolIdentity = computed(() => resolveToolIdentity(props.gate.tool, props.gate.args, undefined, toolCatalog.value));
// A subagent's call and a group conversation's call may never become a
// standing grant; the server enforces both, this only hides the offer.
// "Always deny" only narrows: anything but a group conversation may save it.
// A Web service of the page's Agent, as its panel knows it: what it is called, and whether it builds.
const services = inject(webServicesPanelKey, null);
const service = computed(() => {
  const id = (props.gate.args as { service_id?: unknown } | undefined)?.service_id;
  const unit = typeof id === "string" && id ? services?.units.value.find(one => one.id === id) : undefined;
  return unit ? { name: unit.name, builds: unit.builds } : undefined;
});
const summary = computed(() => summarizeGate(props.gate, toolIdentity.value.name, !props.gate.origin && !rememberOff.value, props.cwd, !rememberOff.value, service.value));
const askRuleNote = computed(() => {
  if (!props.gate.ask_rule) return "";
  const rule = ruleLabelFor(props.gate.ask_rule, String((props.gate.args as { command?: unknown } | undefined)?.command ?? ""));
  // Since board 67 a rule is in a group: named, or the page's own name for it.
  const group = props.gate.ask_group_name || (props.gate.ask_group ? defaultGroupName(props.gate.ask_group) : undefined);
  return group ? t("allowRules.askedBecauseGroup", { group, rule }) : t("allowRules.askedBecause", { rule });
});
const titleId = `gate-title-${useId()}`;
/** The card of something an Agent asks to be done to a Web service, or null. */
const askBody = computed(() => { const body = summary.value.body; return body.kind === "ask" ? body : null; });

// The countdown is display only; the server's clock decides. It is computed from
// an absolute deadline rather than counted down from a duration, which is why a
// page reload still shows the right number.
const now = ref(Date.now());
let timer: ReturnType<typeof setInterval> | undefined;
onMounted(() => { timer = setInterval(() => (now.value = Date.now()), 250); });
onBeforeUnmount(() => { if (timer !== undefined) clearInterval(timer); });

const remaining = computed(() => props.gate.frozen ? Math.max(0, props.gate.remaining_ms ?? 0) :
  Math.max(0, props.gate.deadline - (now.value + (props.serverOffset ?? approval?.serverOffset.value ?? 0))));
const live = computed(() => approval ? approval.canDecide && approval.activeGateIds.value.has(props.gate.gate_id) : props.live);
const expired = computed(() => !live.value || (!props.gate.frozen && props.gate.deadline > 0 && remaining.value === 0));
const risky = computed(() => summary.value.risky);

const rewriting = ref(false);
const draft = ref("");
const parseError = ref("");
const localDeciding = ref(false);
const deciding = computed(() => approval ? !!approval.pending.value[props.gate.gate_id] : localDeciding.value);
const decisionError = computed(() => approval?.errors.value[props.gate.gate_id]);
const root = ref<HTMLElement | null>(null);

// The answers in one row when they fit; when they do not — a long language,
// a narrow column — one above the other, each full width, the answer on top
// (board 44). Whether they fit is measured: the widths of the controls side by
// side, taken while they are in one row and kept while they are stacked.
const actionsEl = ref<HTMLElement | null>(null);
const stacked = ref(false);
let rowWidth = 0;
function fitActions() {
  const el = actionsEl.value;
  if (!el || typeof window === "undefined") return;
  if (!stacked.value) {
    const parts = Array.from(el.children).filter(child => !child.classList.contains("gate-spacer")) as HTMLElement[];
    const gap = parseFloat(getComputedStyle(el).columnGap) || 0;
    rowWidth = parts.reduce((sum, part) => sum + part.getBoundingClientRect().width, 0) + gap * Math.max(0, parts.length - 1);
  }
  stacked.value = rowWidth > el.clientWidth + 0.5;
}
let fitObserver: ResizeObserver | undefined;
watch(actionsEl, el => {
  fitObserver?.disconnect();
  fitObserver = undefined;
  if (!el || typeof ResizeObserver === "undefined") return;
  // A frame later: the layout fitting changes must not count as a resize within the same frame.
  fitObserver = new ResizeObserver(() => requestAnimationFrame(fitActions));
  fitObserver.observe(el);
  fitActions();
}, { flush: "post" });
onBeforeUnmount(() => fitObserver?.disconnect());
const editor = ref<HTMLTextAreaElement | null>(null);

watch(
  () => `${approval?.sessionId.value ?? ""}:${props.gate.gate_id}`,
  () => { rewriting.value = false; localDeciding.value = false; parseError.value = ""; changesOpen.value = false; reasonOpen.value = false; reason.value = ""; secretValue.value = ""; secretShown.value = false; askProblem.value = ""; saving.value = false; createName.value = askBody.value?.create?.name ?? ""; },
);

const args = computed(() => (props.gate.args ?? {}) as Record<string, unknown>);

function startRewrite() {
  if (expired.value || deciding.value || !summary.value.rewrite) return;
  parseError.value = "";
  draft.value = summary.value.rewrite === "command" ? String(args.value.command ?? "") : JSON.stringify(args.value, null, 2);
  rewriting.value = true;
  // Editing takes time, and being judged as "did not answer" while typing would
  // be wrong. The server freezes its clock and reports the new deadline on thaw.
  emit("freeze");
  void nextTick(() => editor.value?.focus());
}

function cancelRewrite() {
  rewriting.value = false;
  emit("thaw");
  void nextTick(focusPrimary);
}

function submitRewrite() {
  if (expired.value || deciding.value) return;
  let next: unknown;
  if (summary.value.rewrite === "command") {
    next = { ...args.value, command: draft.value };
  } else {
    try {
      next = JSON.parse(draft.value);
    } catch {
      parseError.value = t("gateCard.invalidJson");
      return;
    }
  }
  localDeciding.value = true;
  emit("decide", { allow: true, args: next });
}

async function approve(remember = false) {
  if (expired.value || deciding.value || waitingLine.value || saving.value) return;
  // A secret an Agent asked for: its value goes from this box to the service's
  // secrets, through the owner's own route, and nowhere else. Only then is the
  // card answered, and the answer carries nothing but yes.
  const secret = askBody.value?.secret;
  if (secret) {
    saving.value = true;
    askProblem.value = "";
    const stored = await storeAskedSecret(secret, secretValue.value, webUnitsApi.setSecret);
    saving.value = false;
    if (stored !== "stored") {
      askProblem.value = stored === "empty" ? t("webServiceAsk.secret.empty") : failureText(stored.failed);
      void nextTick(() => secretInput.value?.focus());
      return;
    }
    secretValue.value = "";
  }
  // A new service named otherwise on the card: the name goes back with the yes, and nothing else does.
  const create = askBody.value?.create;
  if (create) {
    const name = createName.value.trim();
    if (!name) {
      askProblem.value = t("webServiceAsk.create.nameEmpty");
      void nextTick(() => nameInput.value?.focus());
      return;
    }
    if (name !== create.name) {
      localDeciding.value = true;
      emit("decide", { allow: true, args: { ...args.value, name } });
      return;
    }
  }
  localDeciding.value = true;
  emit("decide", { allow: true, remember: remember ? summary.value.remember?.scope : undefined });
}

// "以后都允许": allow this call and save the rule for this Agent, in every
// conversation. The server checks the rule covers the call; when it refuses
// to save one, it remembers the command for this conversation instead and
// says why (the page shows that as a notice).
// Everything but allowing and refusing is under "更多" (ux-decisions-20261114 #1, #2).
const moreItems = computed(() => [...gateMoreItems(summary.value, risky.value, {
  rewrite: t(summary.value.rewrite === "command" ? "gateCard.rewriteCommand" : "gateCard.rewriteArguments"),
  always: t("gateCard.rememberAlways"),
  never: t("allowRules.alwaysDeny"),
}), ...(summary.value.offers ?? []).map(offer => ({ key: offer.key, label: offer.label, ...(offer.description ? { description: offer.description } : {}) }))]);
// Other words or other buttons: measure again from one row.
watch([risky, () => moreItems.value.length, () => rewriting.value, locale], () => {
  stacked.value = false;
  void nextTick(fitActions);
});
function onMore(key: string) {
  if (key === "rewrite") startRewrite();
  else if (key === "remember") approve(true);
  else if (key.startsWith("rule:")) approveAlways(Number(key.slice(5)));
  else if (key.startsWith("deny:")) rejectAlways(Number(key.slice(5)));
}
// "总是拒绝": refuse this call and save the deny rule for this Agent; the next
// call it names is refused without a card, in every conversation.
function rejectAlways(index: number) {
  const choice = summary.value.denies?.[index];
  if (!choice || expired.value || deciding.value || waitingLine.value) return;
  localDeciding.value = true;
  emit("decide", { allow: false, remember: "rule", rule: choice.rule });
}
function approveAlways(index = 0) {
  const choice = summary.value.rules?.[index];
  if (!choice || expired.value || deciding.value || waitingLine.value) return;
  localDeciding.value = true;
  emit("decide", { allow: true, remember: "rule", rule: choice.rule });
}
function reject() {
  if (expired.value || deciding.value || waitingLine.value || saving.value) return;
  localDeciding.value = true;
  const why = reason.value.trim();
  emit("decide", { allow: false, ...(reasonOpen.value && why ? { reason: why } : {}) });
}

// What an Agent asks for: the secret's box, and saving it or the owner's
// standing yes before the card is answered.
const secretValue = ref("");
const secretShown = ref(false);
const secretInput = ref<HTMLInputElement | null>(null);
const askProblem = ref("");
const saving = ref(false);
/** When the secret that would be replaced was saved: "已保存 · 11 月 20 日". */
const secretSaved = computed(() => {
  const at = String((args.value as { secret_updated_at?: unknown }).secret_updated_at ?? "");
  const day = at ? new Date(at) : null;
  return t("webServiceAsk.secret.saved", { date: day && !Number.isNaN(day.getTime()) ? day.toLocaleDateString(locale.value, { month: "long", day: "numeric" }) : "" }).replace(/ · $/, "");
});
// Typing a secret takes time: a card with a countdown pauses it once typing starts (board 60, G4).
let secretFroze = false;
function onSecretInput() {
  askProblem.value = "";
  if (secretFroze || !(props.gate.deadline > 0) || props.gate.frozen) return;
  secretFroze = true;
  emit("freeze");
}
function onSecretKey(event: KeyboardEvent) {
  if (event.key !== "Enter" || event.isComposing || event.shiftKey || event.altKey) return;
  event.preventDefault();
  event.stopPropagation();
  void approve();
}
// A new service's name, as the card has it and the owner may change it.
const createName = ref(askBody.value?.create?.name ?? "");
const nameInput = ref<HTMLInputElement | null>(null);
function onNameKey(event: KeyboardEvent) {
  if (event.key !== "Enter" || event.isComposing || event.shiftKey || event.altKey) return;
  event.preventDefault();
  event.stopPropagation();
  void approve();
}
// "重启，以后不用问": saved in the service's settings, as the switch there saves
// it, and this restart is allowed with it. Four seconds to take it back (27).
async function allowRestarts() {
  const body = askBody.value;
  if (!body?.unit || expired.value || deciding.value || waitingLine.value || saving.value) return;
  saving.value = true;
  askProblem.value = "";
  const unit = body.unit;
  try {
    await webUnitsApi.setConfig(unit, { agent_restart: true });
    toast(t("webServiceAsk.allowedRestart", { name: body.name }), { action: { label: t("webServiceAsk.undo"), run: () => void webUnitsApi.setConfig(unit, { agent_restart: false }).catch(() => undefined) } });
  } catch (cause) {
    askProblem.value = failureText(cause);
    saving.value = false;
    return;
  }
  saving.value = false;
  void approve();
}

// A swap (board 54): its changes are a click away, and "先不换" can say why — the Agent reads it.
const changesOpen = ref(false);
const reasonOpen = ref(false);
const reason = ref("");
const reasonInput = ref<HTMLInputElement | null>(null);
function giveReason() {
  reasonOpen.value = true;
  void nextTick(() => reasonInput.value?.focus());
}
function onReasonKey(event: KeyboardEvent) {
  if (event.key !== "Enter" || event.isComposing || event.shiftKey || event.altKey) return;
  event.preventDefault();
  event.stopPropagation();
  reject();
}

/** The answer Enter gives: allow, or refuse when the call is flagged. */
function primaryAction() {
  if (rewriting.value) submitRewrite();
  else if (risky.value) reject();
  // Enter from the composer on a secret's card goes to its box first: nothing empty is stored (board 60, G4).
  else if (askBody.value?.secret && !secretValue.value) secretInput.value?.focus();
  else void approve();
}

function focusPrimary() {
  (root.value?.querySelector<HTMLElement>("[data-gate-primary]") ?? root.value)?.focus?.();
}

function onKey(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || event.altKey) return;
  const target = event.target as HTMLElement | null;
  if (event.key === "Escape") {
    event.preventDefault();
    event.stopPropagation();
    if (rewriting.value) cancelRewrite();
    else reject();
    return;
  }
  if (event.key !== "Enter") return;
  if (rewriting.value) {
    // In the editor Enter is a new line; the platform's send chord submits.
    if (event.metaKey || event.ctrlKey) { event.preventDefault(); submitRewrite(); }
    return;
  }
  if (event.metaKey || event.ctrlKey || event.shiftKey) return;
  // A focused button or link answers for itself.
  if (target?.closest("button, a, input, select, textarea")) return;
  event.preventDefault();
  primaryAction();
}

defineExpose({ primaryAction, reject, focusPrimary, rewriting, risky });
</script>

<template>
  <section ref="root" class="gate" :class="{ expired, risky, deciding, swap: summary.body.kind === 'swap' || summary.body.kind === 'ask' }" :data-gate-id="gate.gate_id" :data-gate-kind="summary.body.kind === 'swap' || summary.body.kind === 'ask' ? summary.body.kind : summary.icon"
    role="group" :aria-labelledby="titleId" :aria-describedby="askRuleNote && !rewriting ? `${titleId}-ask` : undefined" tabindex="-1" @keydown="onKey">
    <header class="gate-head">
      <span v-if="summary.icon !== 'none'" class="gate-icon" aria-hidden="true">
        <Warning v-if="risky" width="14" height="14" />
        <Terminal v-else-if="summary.icon === 'command'" width="14" height="14" />
        <Edit v-else-if="summary.icon === 'change'" width="14" height="14" />
        <Globe v-else-if="summary.icon === 'service'" width="14" height="14" />
        <Delete v-else-if="summary.icon === 'delete'" width="14" height="14" />
        <Sparkles v-else-if="summary.icon === 'delegate'" width="14" height="14" />
        <Tool v-else width="14" height="14" />
      </span>
      <h3 :id="titleId" class="gate-title">{{ expired ? t("gateCard.expired") : summary.title }}</h3>
      <template v-if="summary.body.kind === 'change'">
        <span v-if="summary.body.added" class="gate-stat added">{{ t("gateCard.addedLines", { n: summary.body.added }, summary.body.added) }}</span>
        <span v-if="summary.body.removed" class="gate-stat removed">{{ t("gateCard.removedLines", { n: summary.body.removed }, summary.body.removed) }}</span>
      </template>
      <span class="gate-spacer" />
      <!-- Not a live region: a countdown read out every second is noise. -->
      <!-- Only a run nobody is in has a deadline: a person's card waits for them. -->
      <span v-if="!expired && gate.deadline > 0" class="gate-clock">{{ gate.frozen ? t("gateCard.paused") : t("gateCard.timeLeft", { time: formatCountdown(remaining) }) }}</span>
    </header>

    <template v-if="rewriting">
      <textarea ref="editor" v-model="draft" class="gate-editor" :rows="summary.rewrite === 'command' ? 3 : 8" spellcheck="false"
        :aria-label="t(summary.rewrite === 'command' ? 'gateCard.commandEditor' : 'gateCard.argumentsEditor')" />
      <p v-if="parseError" class="gate-error" role="alert">{{ parseError }}</p>
      <div ref="actionsEl" class="gate-actions" :class="{ stacked }">
        <span class="gate-spacer" />
        <PgButton :disabled="deciding" @click="cancelRewrite">{{ t("gateCard.cancelRewrite") }}<kbd>Esc</kbd></PgButton>
        <PgButton variant="solid" data-gate-primary :disabled="deciding || expired" @click="submitRewrite">{{ t(summary.rewrite === "command" ? "gateCard.runRewritten" : "gateCard.allowRewritten") }}</PgButton>
      </div>
    </template>

    <template v-else>
      <pre v-if="summary.body.kind === 'command'" class="gate-command" tabindex="0"><span class="gate-prompt" aria-hidden="true">$ </span><template v-for="(segment, index) in summary.body.segments" :key="index"><mark v-if="segment.risky" class="gate-risk">{{ segment.text }}</mark><template v-else>{{ segment.text }}</template></template></pre>

      <div v-else-if="summary.body.kind === 'change'" class="gate-diff" tabindex="0" role="group" :aria-label="summary.body.path">
        <div v-for="(line, index) in summary.body.lines" :key="index" class="gate-diff-line" :class="{ add: line.sign === '+', del: line.sign === '-' }">
          <span class="gate-diff-no">{{ line.no ?? "" }}</span>
          <span class="gate-diff-sign">{{ line.sign === "-" ? "−" : line.sign }}</span>
          <span class="gate-diff-text">{{ line.text }}</span>
        </div>
        <div v-if="summary.body.hidden" class="gate-diff-more">{{ t("gateCard.moreLines", { n: summary.body.hidden }, summary.body.hidden) }}</div>
      </div>

      <template v-else-if="summary.body.kind === 'swap'">
        <!-- What the version changes, in the Agent's words, and the facts that decide it: files, tests. -->
        <p v-if="summary.body.message" class="gate-message">{{ summary.body.message }}</p>
        <ul class="gate-facts" data-testid="swap-facts">
          <li v-for="fact in summary.body.facts" :key="fact.text" :class="fact.tone">
            <svg class="gate-fact-mark" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <template v-if="fact.mark === 'files'"><path d="M8 3h8l4 4v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z" /><path d="M8 11h8M8 15h5" /></template>
              <path v-else-if="fact.mark === 'pass'" d="M5 12.5l4.5 4.5L19 7.5" />
              <template v-else-if="fact.mark === 'fail'"><circle cx="12" cy="12" r="8.5" /><path d="M9.5 9.5l5 5M14.5 9.5l-5 5" /></template>
              <circle v-else cx="12" cy="12" r="8.5" stroke-dasharray="2 2" />
            </svg>{{ fact.text }}
          </li>
        </ul>
        <SwapChanges v-if="changesOpen" :id="`${titleId}-changes`" :args="gate.args" />
        <div v-if="reasonOpen" class="gate-reason-box">
          <label :for="`${titleId}-reason`">{{ t("webServiceSteps.card.reasonLabel") }}</label>
          <input :id="`${titleId}-reason`" ref="reasonInput" v-model="reason" type="text" maxlength="1000" :aria-describedby="`${titleId}-reason-hint`" :disabled="deciding" @keydown="onReasonKey" />
          <p :id="`${titleId}-reason-hint`">{{ t("webServiceSteps.card.reasonHint") }}</p>
        </div>
      </template>

      <template v-else-if="summary.body.kind === 'ask'">
        <!-- What the Agent asks for, in its words, and the facts Pogo worked out (board 60; agent/webServiceAsks.ts). -->
        <p v-if="summary.body.message" class="gate-message">{{ summary.body.message }}</p>
        <!-- A new service: its name may be changed here; its language and Agent are as they are (G1). -->
        <div v-if="summary.body.create" class="gate-create" data-testid="ask-create">
          <label class="gate-create-label" :for="`${titleId}-name`">{{ t("webServiceAsk.create.name") }}</label>
          <div class="gate-create-value">
            <input :id="`${titleId}-name`" ref="nameInput" v-model="createName" type="text" maxlength="80" :aria-label="t('webServiceAsk.create.nameLabel')"
              :aria-invalid="!!askProblem && !createName.trim()" :disabled="deciding || expired || !!waitingLine" data-testid="ask-name" @keydown="onNameKey" />
          </div>
          <span v-if="summary.body.create.language" class="gate-create-label">{{ t("webServiceAsk.create.language") }}</span>
          <span v-if="summary.body.create.language" class="gate-create-value">{{ summary.body.create.language }}</span>
          <span class="gate-create-label">{{ t("webServiceAsk.create.agent") }}</span>
          <span class="gate-create-value"><span class="gate-agent-mark" aria-hidden="true"><Code width="12" height="12" /></span><span>{{ summary.body.create.agent }}</span><span v-if="summary.body.create.quota" class="gate-quiet gate-quota">· {{ summary.body.create.quota }}</span></span>
        </div>
        <ul v-if="summary.body.facts.length" class="gate-facts" data-testid="ask-facts">
          <li v-for="fact in summary.body.facts" :key="fact.text" :class="[fact.tone, `mark-${fact.mark}`]">
            <span v-if="fact.mark === 'now'" class="gate-fact-dot" aria-hidden="true" />
            <svg v-else class="gate-fact-mark" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <template v-if="fact.mark === 'files'"><path d="M8 3h8l4 4v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z" /><path d="M8 11h8M8 15h5" /></template>
              <path v-else-if="fact.mark === 'pass'" d="M5 12.5l4.5 4.5L19 7.5" />
              <template v-else-if="fact.mark === 'fail'"><circle cx="12" cy="12" r="8.5" /><path d="M9.5 9.5l5 5M14.5 9.5l-5 5" /></template>
              <template v-else-if="fact.mark === 'restart'"><path d="M20 11a8 8 0 1 0-2.3 5.7" /><path d="M20 4v7h-7" /></template>
              <path v-else-if="fact.mark === 'play'" d="M8 5.5v13l10.5-6.5z" />
              <template v-else-if="fact.mark === 'link'"><path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1" /><path d="M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1" /></template>
              <template v-else-if="fact.mark === 'clock'"><circle cx="12" cy="12" r="8.5" /><path d="M12 7.5V12l3 2" /></template>
              <template v-else-if="fact.mark === 'agent'"><rect x="4" y="5" width="16" height="14" rx="3" /><path d="M9 10.5v1M15 10.5v1M9.5 15h5" /></template>
              <template v-else-if="fact.mark === 'server'"><rect x="4" y="4.5" width="16" height="6" rx="1.5" /><rect x="4" y="13.5" width="16" height="6" rx="1.5" /><path d="M8 7.5h.01M8 16.5h.01" /></template>
              <template v-else><circle cx="12" cy="12" r="8.5" /><path d="M12 11v5.5" /><path d="M12 7.6v.2" /></template>
            </svg>{{ fact.text }}
          </li>
        </ul>
        <p v-if="summary.body.versionNote" class="gate-version-note"><span class="gate-quiet">{{ summary.body.versionNote.label }}</span>{{ summary.body.versionNote.note }}</p>
        <!-- Each setting as it is and as it would be: a table, read row by row; what is now is not struck out (G3). -->
        <div v-if="summary.body.settings.length" class="gate-settings" role="table" :aria-label="t('webServiceAsk.table.label')" data-testid="ask-settings">
          <div class="gate-setting gate-setting-head" role="row">
            <span role="columnheader">{{ t("webServiceAsk.table.setting") }}</span><span role="columnheader">{{ t("webServiceAsk.table.now") }}</span><span aria-hidden="true" /><span role="columnheader">{{ t("webServiceAsk.table.after") }}</span>
          </div>
          <div v-for="row in summary.body.settings" :key="row.label" class="gate-setting" role="row">
            <span role="cell" class="gate-setting-name">{{ row.label }}</span>
            <span role="cell" class="gate-before">{{ row.before }}<span v-if="row.beforeDefault">{{ t("webServiceAsk.value.defaultMark") }}</span></span>
            <Forward class="gate-arrow" width="14" height="14" />
            <span role="cell" class="gate-after" :class="{ removed: row.removed }">{{ row.after }}<span v-if="row.afterDefault" class="gate-quiet">{{ t("webServiceAsk.value.defaultMark") }}</span></span>
          </div>
        </div>
        <SwapChanges v-if="changesOpen" :id="`${titleId}-changes`" :args="gate.args" />
        <!-- A secret: typed here and stored as the service's, never given to the Agent (G4). -->
        <div v-if="summary.body.secret" class="gate-secret">
          <p v-if="summary.body.secret.set" class="gate-secret-saved"><Check width="16" height="16" /><span class="gate-secret-when">{{ secretSaved }}</span><span class="gate-quiet">{{ t("webServiceAsk.secret.replaces") }}</span></p>
          <label :for="`${titleId}-secret`" :class="{ mono: !summary.body.secret.set }">{{ summary.body.secret.set ? t("webServiceAsk.secret.newValue") : summary.body.secret.name }}</label>
          <div class="gate-secret-box" :class="{ invalid: !!askProblem }">
            <input :id="`${titleId}-secret`" ref="secretInput" v-model="secretValue" :type="secretShown ? 'text' : 'password'" autocomplete="new-password" autocapitalize="off" autocorrect="off" spellcheck="false"
              :placeholder="t('webServiceAsk.secret.placeholder')" :aria-label="t('webServiceAsk.secret.label', { secret: summary.body.secret.name })" :aria-invalid="!!askProblem"
              :aria-describedby="askProblem ? `${titleId}-secret-problem` : `${titleId}-secret-hint`" :disabled="deciding || saving || expired || !!waitingLine" data-testid="ask-secret" @keydown="onSecretKey" @input="onSecretInput" />
            <button type="button" class="gate-secret-show" :aria-pressed="secretShown" :aria-label="t('webServiceAsk.secret.show')" v-tip="t('webServiceAsk.secret.show')" :disabled="deciding || saving || expired" data-testid="ask-secret-show" @click="secretShown = !secretShown">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <template v-if="secretShown"><path d="M3 3l18 18" /><path d="M10.6 5.2A10.5 10.5 0 0 1 12 5c6.5 0 10 7 10 7a17 17 0 0 1-3.1 3.9" /><path d="M6.6 6.6C3.8 8.4 2 12 2 12s3.5 7 10 7a9.8 9.8 0 0 0 5.4-1.6" /><path d="M9.9 9.9a3 3 0 0 0 4.2 4.2" /></template>
                <template v-else><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z" /><circle cx="12" cy="12" r="3" /></template>
              </svg>
            </button>
          </div>
          <p v-if="askProblem" :id="`${titleId}-secret-problem`" class="gate-error" role="alert">{{ askProblem }}</p>
          <p v-else :id="`${titleId}-secret-hint`" class="gate-secret-hint"><Lock width="14" height="14" />{{ t("webServiceAsk.secret.hint") }}</p>
        </div>
        <p v-if="summary.body.note" class="gate-note" :class="{ risk: summary.body.note.tone === 'bad' }">{{ summary.body.note.text }}</p>
        <div v-if="reasonOpen" class="gate-reason-box">
          <label :for="`${titleId}-reason`">{{ t("webServiceAsk.reasonLabel") }}</label>
          <input :id="`${titleId}-reason`" ref="reasonInput" v-model="reason" type="text" maxlength="1000" :aria-describedby="`${titleId}-reason-hint`" :disabled="deciding" @keydown="onReasonKey" />
          <p :id="`${titleId}-reason-hint`">{{ t("webServiceAsk.reasonHint") }}</p>
        </div>
      </template>

      <dl v-else-if="summary.body.rows.length" class="gate-fields">
        <template v-for="row in summary.body.rows" :key="row.label">
          <dt>{{ row.label }}</dt>
          <dd :class="{ mono: row.mono }">{{ row.value }}</dd>
        </template>
      </dl>

      <p v-if="summary.body.kind === 'change' && summary.body.path.includes('/')" class="gate-note gate-path">{{ summary.body.path }}</p>
      <!-- Why the model asks to leave the conversation's boundary, in its own words. -->
      <p v-if="summary.escalate" class="gate-note gate-reason" data-testid="gate-escalate">{{ t("gateCard.escalateReason", { reason: summary.escalate }) }}</p>
      <p v-if="summary.note" class="gate-note">{{ summary.note }}</p>
      <p v-if="summary.outboundNote" class="gate-note gate-outbound" data-testid="gate-outbound">{{ summary.outboundNote }}</p>
      <p v-if="summary.externalNote" class="gate-note" data-testid="gate-external">{{ summary.externalNote }}</p>
      <p v-if="summary.riskNote" class="gate-note risk">{{ summary.riskNote }}</p>
      <p v-if="askRuleNote" :id="`${titleId}-ask`" class="gate-note" data-testid="gate-ask-rule">{{ askRuleNote }}</p>

      <!-- In a group conversation the card is also shown to those who do not
           decide; it must not offer them the answer. -->
      <p v-if="!expired && waitingLine" class="gate-waiting" role="status">{{ waitingLine }}</p>
      <div v-else-if="!expired" ref="actionsEl" class="gate-actions" :class="{ stacked }">
        <!-- Two answers and "更多" (ux-decisions-20261114 #1, #2): the rest — change it, don't ask again, always allow — is a menu, so nothing that allows for good sits beside "允许". -->
        <PgMenu v-if="moreItems.length" :items="moreItems" :label="t('gateCard.more')" placement="top-start" @select="onMore">
          <template #trigger="{ props: trigger }">
            <PgButton v-bind="trigger" variant="text" class="gate-more" data-gate-more :disabled="deciding"><span class="gate-more-wide">{{ t("gateCard.more") }}</span><span class="gate-more-narrow">{{ t("gateCard.moreOptions") }}</span><BlockGlyph class="gate-caret" name="chevron-down" /></PgButton>
          </template>
        </PgMenu>
        <template v-if="summary.body.kind === 'swap'">
          <PgButton variant="text" class="gate-link" data-swap-changes :aria-expanded="changesOpen" :aria-controls="changesOpen ? `${titleId}-changes` : undefined" @click="changesOpen = !changesOpen">{{ t(changesOpen ? "webServiceSteps.card.hideChanges" : "webServiceSteps.card.seeChanges") }}</PgButton>
          <PgButton v-if="!reasonOpen" variant="text" class="gate-link" data-swap-reason :disabled="deciding" @click="giveReason">{{ t("webServiceSteps.card.giveReason") }}</PgButton>
        </template>
        <template v-else-if="summary.body.kind === 'ask'">
          <PgButton v-if="summary.body.changes" variant="text" class="gate-link" data-swap-changes :aria-expanded="changesOpen" :aria-controls="changesOpen ? `${titleId}-changes` : undefined" @click="changesOpen = !changesOpen">{{ t(changesOpen ? "webServiceSteps.card.hideChanges" : "webServiceSteps.card.seeChanges") }}</PgButton>
          <PgButton v-if="!reasonOpen" variant="text" class="gate-link" data-ask-reason :disabled="deciding || saving" @click="giveReason">{{ t("webServiceAsk.giveReason") }}</PgButton>
        </template>
        <span class="gate-spacer" />
        <template v-if="risky">
          <PgButton danger data-gate-answer="allow" :disabled="deciding || saving" :loading="saving" @click="approve()">{{ summary.answers?.allowAnyway ?? t(summary.body.kind === "command" ? "gateCard.runAnyway" : "gateCard.allowAnyway") }}</PgButton>
          <PgButton variant="solid" data-gate-primary data-gate-answer="reject" :disabled="deciding || saving" @click="reject">{{ summary.answers?.reject ?? t("gateCard.reject") }}<kbd aria-hidden="true">↵</kbd></PgButton>
        </template>
        <template v-else>
          <PgButton data-gate-answer="reject" :disabled="deciding || saving" @click="reject">{{ summary.answers?.reject ?? t("gateCard.reject") }}<kbd aria-hidden="true">Esc</kbd></PgButton>
          <PgButton v-if="summary.answers?.always" data-gate-answer="always" data-testid="ask-restart-always" :disabled="deciding || saving" @click="allowRestarts">{{ summary.answers.always }}</PgButton>
          <PgButton variant="solid" data-gate-primary data-gate-answer="allow" :disabled="deciding || saving" :loading="saving" @click="approve()">{{ summary.answers?.allow ?? t("gateCard.allow") }}<kbd aria-hidden="true">↵</kbd></PgButton>
        </template>
      </div>
      <p v-if="expired" class="gate-note">{{ t("gateCard.staleNote") }}</p>
    </template>
    <p v-if="askProblem && !askBody?.secret" class="gate-error" role="alert">{{ askProblem }}</p>
    <p v-if="decisionError" class="gate-error" role="alert">{{ decisionError }}</p>
  </section>
</template>

<style scoped lang="scss">
/* Board 01: the width of the composer, radius 16, padding 16. White on the
   page with the floating shadow — it is the one thing waiting on a person, so
   it sits above the transcript's plane like the composer does. On a dark skin
   that is the lighter surface inside its line and no shadow (board 12): the
   theme's float tokens carry both, and the fills and the well drawn on it. */
.gate {
  --gate-good: var(--pg-success-text);
  --gate-bad: var(--pg-danger-text);
  box-sizing: border-box;
  min-width: 0;
  padding: 16px;
  border: 1px solid var(--el-border-color-light);
  border-radius: var(--pg-radius-bubble);
  background: var(--el-bg-color-overlay);
  box-shadow: var(--pg-shadow-float);
  color: var(--el-text-color-primary);
  font-size: 0.875rem;
  line-height: 1.375rem;
  animation: gate-in var(--pg-dur-mid) var(--pg-ease);
  /* A column, so that short of room — a small window, a long change — the
     card gives up height in its body, which scrolls inside its own frame.
     The question and the buttons stay whole. */
  display: flex;
  flex-direction: column;

  > * { flex: 0 0 auto; }
  &:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
  &.expired { box-shadow: none; background: var(--el-fill-color-lighter); color: var(--el-text-color-secondary); }
}
.gate > .gate-command, .gate > .gate-diff, .gate > .gate-fields, .gate > .swap-changes { flex: 0 1 auto; min-height: 44px; }
@keyframes gate-in {
  from { opacity: 0; transform: translateY(8px); }
}
@keyframes gate-fade {
  from { opacity: 0; }
}
@media (prefers-reduced-motion: reduce) {
  .gate { animation: gate-fade var(--pg-dur-fast) linear; }
}

.gate-head { display: flex; align-items: center; gap: 10px; min-height: 24px; min-width: 0; }
.gate-icon {
  display: flex; align-items: center; justify-content: center;
  flex: 0 0 24px; height: 24px; border-radius: var(--pg-radius-tag);
  background: var(--pg-float-fill-strong); color: var(--el-text-color-regular);
}
.risky .gate-icon { background: var(--el-color-danger-light-9); color: var(--pg-danger-text); }
.gate-title { margin: 0; min-width: 0; font-size: 0.875rem; line-height: 1.375rem; font-weight: 600; overflow-wrap: anywhere; }
.gate-stat { flex: 0 0 auto; font-size: 0.75rem; line-height: 1.125rem; font-weight: 500; font-variant-numeric: tabular-nums; white-space: nowrap; }
.gate-stat.added { color: var(--gate-good); }
.gate-stat.removed { color: var(--gate-bad); }
.gate-spacer { flex: 1 1 auto; }
.gate-clock { flex: 0 0 auto; font-size: 0.75rem; line-height: 1.125rem; color: var(--el-text-color-secondary); font-variant-numeric: tabular-nums; white-space: nowrap; }

/* The command itself: monospace 13/20 on the lightest fill, six lines before
   it scrolls. Wrapped anywhere — a long path must not widen the card. */
.gate-command, .gate-editor {
  box-sizing: border-box;
  width: 100%;
  margin: 12px 0 0;
  padding: 10px 12px;
  border: 0;
  border-radius: var(--pg-radius-card);
  background: var(--pg-float-well);
  color: inherit;
  font: 0.8125rem/1.25rem var(--pg-mono);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  word-break: break-all;
}
.gate-command { max-height: 140px; overflow-y: auto; }
.gate-command:focus-visible, .gate-diff:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 2px; }
.gate-prompt { color: var(--el-text-color-secondary); user-select: none; }
.gate-risk { padding: 1px 4px; border-radius: 4px; background: var(--el-color-danger-light-9); color: var(--gate-bad); }
.gate-editor { display: block; resize: vertical; min-height: 60px; outline: none; border: 1px solid var(--el-border-color); background: var(--el-bg-color); }
.gate-editor:focus-visible { border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }

/* A file change as the change: numbered lines for a whole new file, signed
   lines for a replacement. Ten rows, then it scrolls inside its own frame. */
.gate-diff {
  margin-top: 12px;
  max-height: 222px;
  overflow: auto;
  border: 1px solid var(--el-border-color-lighter);
  border-radius: var(--pg-radius-card);
  font: 0.8125rem/1.375rem var(--pg-mono);
}
.gate-diff-line { display: flex; min-height: 22px; min-width: max-content; }
.gate-diff-line.add { background: var(--el-color-success-light-9); }
.gate-diff-line.del { background: var(--el-color-danger-light-9); }
.gate-diff-no { flex: 0 0 40px; padding-right: 10px; text-align: right; font-size: 0.75rem; color: var(--el-text-color-secondary); user-select: none; }
.gate-diff-sign { flex: 0 0 16px; color: var(--el-text-color-secondary); user-select: none; }
.add .gate-diff-sign { color: var(--gate-good); }
.del .gate-diff-sign { color: var(--gate-bad); }
.gate-diff-text { white-space: pre; padding-right: 12px; }
.gate-diff-more { padding: 2px 12px 2px 56px; font-size: 0.75rem; line-height: 1.125rem; color: var(--el-text-color-secondary); }

/* Anything else: the arguments as labelled lines. */
.gate-fields {
  display: grid;
  grid-template-columns: max-content minmax(0, 1fr);
  gap: 4px 12px;
  margin: 12px 0 0;
  padding: 10px 12px;
  max-height: 180px;
  overflow-y: auto;
  border-radius: var(--pg-radius-card);
  background: var(--pg-float-well);
  font-size: 0.8125rem;
  line-height: 1.25rem;
}
.gate-fields dt { color: var(--el-text-color-secondary); white-space: nowrap; }
.gate-fields dd { margin: 0; min-width: 0; white-space: pre-wrap; overflow-wrap: anywhere; }
.gate-fields dd.mono { font-family: var(--pg-mono); }

.gate-note { margin: 6px 0 0; font-size: 0.75rem; line-height: 1.125rem; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.gate-note.risk { margin-top: 8px; color: var(--gate-bad); }
.gate-path { font-family: var(--pg-mono); }
.gate-waiting { margin: 12px 0 0; font-size: 0.8125rem; line-height: 1.25rem; color: var(--el-text-color-secondary); }
.gate-error { margin: 8px 0 0; font-size: 0.75rem; line-height: 1.125rem; color: var(--gate-bad); overflow-wrap: anywhere; }

/* Buttons 32 high, the answer on the right: "更多" at the left, then refuse, allow. */
.gate-more-narrow { display: none; }
.gate-actions { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin-top: 14px; }
/* The buttons are the base button (32 high): refuse, remember, allow, the
   answer on the right. What is the card's own is the key cap on the button
   that key answers with. */
.gate-actions kbd {
  padding: 0 5px; border: 1px solid var(--el-border-color-light); border-radius: 4px;
  font-family: inherit; font-size: 0.75rem; line-height: 1.125rem; font-weight: 400; color: var(--el-text-color-secondary);
}
.gate-actions .pg-btn--solid kbd { border-color: transparent; background: color-mix(in srgb, currentColor 16%, transparent); color: inherit; }
/* An outlined button takes the card's own surface, not the page's: on a dark skin the page is darker than the card. */
.gate-actions .pg-btn--outline:not(.is-danger) { background: transparent; }
.gate-actions .pg-btn--outline:not(.is-danger):hover:not(:disabled) { background: var(--pg-float-fill); }
/* The answers do not fit in one row (a long language, a narrow column): one
   above the other, each full width, the answer on top (board 44). The order in
   the markup is more, refuse, allow; reversed, allow comes first. */
.gate-actions.stacked { flex-direction: column-reverse; flex-wrap: nowrap; align-items: stretch; }
.gate-actions.stacked .gate-spacer { display: none; }
.gate-actions.stacked :deep(.pg-menu-anchor) { display: flex; }
.gate-actions.stacked .pg-btn { width: 100%; }
/* Phone-wide (board 13) the card waiting in the composer column is a sheet at
   the foot of the window: edge to edge, square at the bottom, lifted by a
   shadow that falls upward; the question in 16/24; the buttons 48 high in a
   column with the answer first and refusing last, as plain text. The key caps
   are not drawn — there are no keys. (Added by the conv-shell lane with the
   rest of the phone layout; the wide card above is untouched.) */
@media (max-width: 599px) {
  .compose-col .gate {
    padding: 16px 16px 18px;
    border-width: 1px 0 0;
    border-radius: var(--pg-radius-bubble) var(--pg-radius-bubble) 0 0;
    box-shadow: var(--pg-shadow-sheet);
  }
  .compose-col .gate-head { flex-wrap: wrap; row-gap: 4px; }
  .compose-col .gate-icon { flex-basis: 28px; height: 28px; border-radius: var(--pg-radius-control); }
  .compose-col .gate-icon svg { width: 16px; height: 16px; }
  .compose-col .gate-title { font-size: 1rem; line-height: 1.5rem; }
  .compose-col .gate-actions { flex-direction: column-reverse; flex-wrap: nowrap; align-items: stretch; gap: 8px; margin-top: 16px; }
  .compose-col .gate-actions .gate-spacer { display: none; }
  .compose-col .gate-actions :deep(.pg-menu-anchor) { display: flex; }
  .compose-col .gate-actions .pg-btn { flex: none; width: 100%; height: 48px; border-radius: var(--pg-radius-card); font-size: 1rem; line-height: 1.5rem; }
  .compose-col .gate-actions .pg-btn--text,
  .compose-col .gate-actions .pg-btn[data-gate-answer="reject"]:not([data-gate-primary]) { height: 44px; border-color: transparent; background: transparent; color: var(--el-text-color-regular); }
  .compose-col .gate-actions kbd { display: none; }
  /* Under the two answers, one line of small text: "更多选项". */
  .compose-col .gate-actions .pg-btn.gate-more { height: 44px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); color: var(--el-text-color-secondary); }
  .compose-col .gate-more-wide { display: none; }
  .compose-col .gate-more-narrow { display: inline; }
}
/* A swap (board 54): no mark before the question; under it the Agent's line, 14/22, and the facts in 13/20. */
.gate-message { margin: 2px 0 0; color: var(--el-text-color-regular); overflow-wrap: anywhere; white-space: pre-wrap; }
.gate-facts { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 14px; margin: 6px 0 0; padding: 0; list-style: none; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); color: var(--el-text-color-regular); }
.gate-facts li { display: inline-flex; align-items: center; gap: 6px; min-width: 0; overflow-wrap: anywhere; }
.gate-fact-mark { flex: none; color: var(--el-text-color-regular); }
.gate-facts .good .gate-fact-mark { color: var(--pg-success-text); }
.gate-facts .bad, .gate-facts .bad .gate-fact-mark { color: var(--gate-bad); }
.gate-link { color: var(--pg-accent-text); }
.gate-reason-box { display: flex; flex-direction: column; gap: 4px; margin-top: 12px; }
.gate-reason-box label { font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); }
.gate-reason-box input { box-sizing: border-box; width: 100%; height: 32px; padding: 0 10px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: inherit; font: inherit; font-size: var(--pg-font-aux); }
.gate-reason-box input:focus-visible { outline: none; border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.gate-reason-box p { margin: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); }
/* What an Agent asks for: the version's own note, the settings as they are and would be, and the secret's box. */
.gate-version-note { margin: 6px 0 0; color: var(--el-text-color-regular); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); overflow-wrap: anywhere; }
/* G3: three columns, setting · now → becomes; "now" in the secondary ink and not struck out. */
.gate > .gate-settings { flex: 0 1 auto; min-height: 44px; }
.gate-settings { display: flex; flex-direction: column; margin: 10px 0 0; max-height: 220px; overflow-y: auto; border-radius: var(--pg-radius-card); background: var(--pg-float-well); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.gate-setting { display: grid; grid-template-columns: minmax(0, 11em) minmax(0, 1fr) 20px minmax(0, 1fr); gap: 0 8px; align-items: center; min-height: 34px; padding: 6px 12px; border-top: 1px solid var(--el-border-color-light); min-width: 0; }
.gate-setting-head { min-height: 30px; padding-top: 0; padding-bottom: 0; border-top: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); font-weight: 600; color: var(--el-text-color-secondary); }
.gate-setting-name { color: var(--el-text-color-regular); overflow-wrap: anywhere; }
.gate-before { min-width: 0; color: var(--el-text-color-secondary); overflow-wrap: anywhere; }
.gate-arrow { color: var(--el-text-color-secondary); }
.gate-after { min-width: 0; color: var(--el-text-color-primary); font-weight: 600; overflow-wrap: anywhere; }
.gate-after.removed { color: var(--pg-danger-text); }
.gate-after .gate-quiet { font-weight: 400; }
/* G4: 38's secret box: dots while typed, "显示" at its right, the line under it says where the value goes. */
.gate-secret { display: flex; flex-direction: column; gap: 6px; margin-top: 12px; }
.gate-secret label { font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); font-weight: 500; color: var(--el-text-color-primary); }
.gate-secret label.mono { font-family: var(--pg-mono); }
.gate-secret-box { display: flex; align-items: center; gap: 8px; height: 36px; padding: 0 4px 0 10px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); }
.gate-secret-box:focus-within { border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.gate-secret-box.invalid { border-color: var(--pg-danger-text); }
.gate-secret-box input { flex: 1 1 auto; min-width: 0; height: 100%; padding: 0; border: 0; outline: none; background: none; color: inherit; font: inherit; font-family: var(--pg-mono); font-size: var(--pg-font-aux); }
.gate-secret-show { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 28px; height: 28px; padding: 0; border: 0; border-radius: var(--pg-radius-tag); background: none; color: var(--el-text-color-regular); cursor: pointer; }
.gate-secret-show:hover { background: var(--el-fill-color-light); }
.gate-secret-show:focus-visible { outline: 2px solid var(--el-color-primary); outline-offset: 1px; }
.gate-secret-hint { display: flex; gap: 6px; margin: 0; font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); }
.gate-secret-hint svg { flex: none; margin-top: 2px; }
.gate-secret-saved { display: flex; align-items: center; gap: 8px; margin: 0 0 4px; height: 32px; padding: 0 8px 0 10px; border: 1px solid var(--el-border-color-light); border-radius: var(--pg-radius-control); background: var(--el-fill-color-lighter); font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.gate-secret-saved svg { flex: none; color: var(--pg-success-text); }
.gate-secret-when { flex: 1 1 auto; min-width: 0; color: var(--el-text-color-regular); }
.gate-secret .gate-error { margin: 0; }
/* G1: the new service's name, language and Agent, a label at the left of each. */
.gate-create { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 4px 12px; align-items: center; margin-top: 12px; font-size: var(--pg-font-aux); line-height: var(--pg-line-aux); }
.gate-create-label { font-size: var(--pg-font-note); line-height: var(--pg-line-note); color: var(--el-text-color-secondary); white-space: nowrap; }
.gate-create-value { min-width: 0; min-height: 28px; display: flex; align-items: center; flex-wrap: wrap; overflow-wrap: anywhere; }
.gate-create input { box-sizing: border-box; width: 100%; height: 32px; padding: 0 10px; border: 1px solid var(--el-border-color); border-radius: var(--pg-radius-control); background: var(--el-bg-color); color: inherit; font: inherit; }
.gate-create input:focus-visible { outline: none; border-color: var(--el-border-color-hover); box-shadow: var(--pg-ring); }
.gate-create input[aria-invalid="true"] { border-color: var(--pg-danger-text); }
.gate-agent-mark { flex: none; display: inline-flex; align-items: center; justify-content: center; width: 18px; height: 18px; margin-right: 6px; border-radius: var(--pg-radius-tag); background: var(--el-color-primary-light-9); color: var(--pg-accent-text); }
.gate-quota { margin-left: 0.35em; }
.gate-quiet { color: var(--el-text-color-secondary); }
/* The dot of "现在：…", as the service's row has it. */
.gate-fact-dot { flex: none; width: 8px; height: 8px; margin: 0 4px; border-radius: 50%; background: var(--el-text-color-secondary); }
.good > .gate-fact-dot { background: var(--pg-success-text); }
.warn > .gate-fact-dot { background: var(--pg-warning-text); }
.bad > .gate-fact-dot { background: var(--pg-danger-text); }
.off > .gate-fact-dot { background: none; box-shadow: inset 0 0 0 1.5px var(--el-text-color-secondary); }
@media (max-width: 599px) {
  /* A setting in two lines: its name, then now → becomes (board 60, 手机宽度). */
  .gate-setting { grid-template-columns: auto 20px minmax(0, 1fr); }
  .gate-setting-head { display: none; }
  .gate-setting-name { grid-column: 1 / -1; }
  /* 16 px keeps a phone from zooming into the box. */
  .compose-col .gate-secret-box, .compose-col .gate-reason-box input, .compose-col .gate-create input { height: 44px; font-size: 1rem; }
  .compose-col .gate-secret-box input { font-size: 1rem; }
}
/* The reason for leaving the boundary is the model's own sentence: read as text, wrapped. */
.gate-reason { color: var(--el-text-color-regular); overflow-wrap: anywhere; white-space: pre-wrap; }
.gate-caret { margin-left: 4px; font-size: 0.875rem; }
</style>

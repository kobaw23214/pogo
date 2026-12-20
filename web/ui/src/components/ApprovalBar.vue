<script setup lang="ts">
import { vTip } from "@/components/base/tip";
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import type { PendingGate, RuleSpec } from "@/api/types";
import GateCard from "./GateCard.vue";
import PgIconButton from "./base/PgIconButton.vue";
import { announce } from "@/agent/announcer";
import { swapAtRisk, WEB_SERVICE_SWAP } from "@/agent/webServiceSteps";
import { askAnswers, askCardOf, askRisky, WEB_SERVICE_REQUEST } from "@/agent/webServiceAsks";

/**
 * Where a confirmation is answered: one card above the composer (board 01).
 *
 * The transcript's own step only says that it is waiting; this is the single
 * place the question and its buttons appear. With several waiting they are
 * taken one at a time, in the order they were asked, with a pager to look
 * ahead.
 *
 * Keyboard. Enter takes the card's primary answer and Esc refuses:
 *  - with focus inside the card (GateCard handles it);
 *  - with focus nowhere at all — the page body — when this bar was asked to
 *    listen (`keyboard`, one bar per page);
 *  - from the empty composer, which calls answer() itself (AgentView).
 * Focus is never moved onto the card on its own: a button that takes focus
 * while someone is typing turns their next space into an answer. It is one
 * key away instead — Shift+Tab from the composer calls focus().
 */
const props = defineProps<{
  gates: PendingGate[];
  waitingFor?: string;
  noRemember?: boolean;
  /** Answer Enter / Esc pressed while focus is on the page body. */
  keyboard?: boolean;
  /** The conversation's working directory, named on a command's card. */
  cwd?: string;
}>();
const emit = defineEmits<{
  decide: [{ gateId: string; allow: boolean; args?: unknown; remember?: "tool" | "command" | "rule"; rule?: RuleSpec; reason?: string }];
  freeze: [string]; thaw: [string];
  /** A card went away; `focused` says it was answered from inside it. */
  closed: [focused: boolean];
}>();
const { t } = useI18n();
const selected = ref("");
watch(() => props.gates.map(g => g.gate_id), ids => {
  if (!ids.includes(selected.value)) selected.value = ids[0] ?? "";
}, { immediate: true });
const index = computed(() => Math.max(0, props.gates.findIndex(g => g.gate_id === selected.value)));
const gate = computed(() => props.gates[index.value]);
function move(by: number) { selected.value = props.gates[(index.value + by + props.gates.length) % props.gates.length]!.gate_id; }

const root = ref<HTMLElement | null>(null);
const card = ref<InstanceType<typeof GateCard> | null>(null);
/** How long a card must have been on screen before a key may answer it. */
const ANSWER_AFTER_MS = 400;
let shownAt = Date.now();

/**
 * Give the card one of its two keyboard answers. Returns false when there is
 * nothing to answer here — another member decides, or the card is being
 * edited — so the caller leaves the key alone.
 */
function answer(key: "Enter" | "Escape"): boolean {
  if (!card.value || props.waitingFor || card.value.rewriting) return false;
  // A key already on its way down when the card appeared was meant for
  // something else. It is swallowed, not passed on: half a second later the
  // same key would have answered.
  if (Date.now() - shownAt < ANSWER_AFTER_MS) return true;
  if (key === "Enter") card.value.primaryAction();
  else card.value.reject();
  return true;
}

// Whether the answer just given came from inside the card — a click on one of
// its buttons, or Tab and Enter. Read when the answer is given, not when the
// card goes: the card disables its buttons while the answer is on its way, and
// a disabled button has already given focus up by then.
let answeredInside = false;
function decide(answer: { allow: boolean; args?: unknown; remember?: "tool" | "command" | "rule"; rule?: RuleSpec; reason?: string }) {
  answeredInside = typeof document !== "undefined" && !!root.value?.contains(document.activeElement);
  emit("decide", { gateId: gate.value!.gate_id, ...answer });
}

function onDocumentKey(event: KeyboardEvent) {
  if (!props.keyboard || event.defaultPrevented || event.isComposing) return;
  if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
  if (event.key !== "Enter" && event.key !== "Escape") return;
  // Only when focus is nowhere: a focused control, ours included, has its own keys.
  if (event.target !== document.body && event.target !== document.documentElement) return;
  if (answer(event.key)) event.preventDefault();
}
/** Whether the card on show is a risky one: Enter declines it — a command that matched a danger pattern, a version whose tests did not pass. */
const risky = computed(() => !!gate.value?.danger?.length || swapAtRisk(gate.value) || gate.value?.tool === WEB_SERVICE_REQUEST && askRisky(gate.value.args));
/** The card on show asks whether to put a version of a Web service into use. */
const swap = computed(() => gate.value?.tool === WEB_SERVICE_SWAP);
/** The card on show is something an Agent asks to be done to a Web service: answered in its own words. */
const ask = computed(() => gate.value?.tool === WEB_SERVICE_REQUEST);
// A new question is said aloud once, with the keys that answer it (board 46);
// the countdown is not.
watch(() => gate.value?.gate_id, (id, before) => {
  shownAt = Date.now();
  // The card that was answered is gone and the next one is up: focus goes
  // back to where typing continues, never onto the new card's buttons.
  if (before && answeredInside) { answeredInside = false; emit("closed", true); }
  if (id && !props.waitingFor) void nextTick(() => {
    const title = root.value?.querySelector(".gate-title")?.textContent;
    if (!title) return;
    // A swap is answered with its own words: "Enter 换上，Esc 先不换"; so is what an Agent asks for: "Enter 重启，Esc 先不重启".
    if (ask.value) {
      const words = askAnswers(gate.value?.args), secret = askCardOf(gate.value?.args).kind === "secret";
      announce(t(secret ? "webServiceAsk.announceSecret" : risky.value ? "webServiceAsk.announceRisky" : "webServiceAsk.announce", { title, allow: words.allow, reject: words.reject }), { now: true });
      return;
    }
    const key = swap.value ? risky.value ? "webServiceSteps.card.announceRisky" : "webServiceSteps.card.announce" : risky.value ? "gateCard.announceRisky" : "gateCard.announce";
    announce(t(key, { title }), { now: true });
  });
}, { immediate: true });
onMounted(() => { if (typeof document !== "undefined") document.addEventListener("keydown", onDocumentKey); });
onBeforeUnmount(() => {
  if (typeof document === "undefined") return;
  document.removeEventListener("keydown", onDocumentKey);
  emit("closed", answeredInside || !!root.value?.contains(document.activeElement));
});
/** Put focus on the card's primary answer (Shift+Tab from the composer); false when the viewer does not decide. */
function focus(): boolean {
  if (!card.value || props.waitingFor) return false;
  card.value.focusPrimary();
  return true;
}
/** The arguments of the card on show when it is something an Agent asks for: the composer's line names its keys (board 60). */
const askArgs = computed(() => ask.value ? gate.value?.args : undefined);
defineExpose({ answer, focus, risky, swap, askArgs });
</script>

<template>
  <section v-if="gate" ref="root" class="approval-bar" role="region" :aria-label="t('gateCard.pendingRegion')" data-testid="approval-bar">
    <!-- Who is asking and how many are waiting; absent for the common case of
         one question from this conversation. -->
    <div v-if="gates.length > 1 || gate.origin || waitingFor" class="approval-meta">
      <span v-if="waitingFor" class="approval-origin">{{ t('rooms.pendingOthers') }}</span>
      <span v-else-if="gate.origin" class="approval-origin" v-tip="gate.origin">{{ t('gateCard.fromSubagent', { name: gate.origin }) }}</span>
      <span class="approval-spacer" />
      <nav v-if="gates.length > 1" class="approval-pager" :aria-label="t('gateCard.position', { n: index + 1, total: gates.length })">
        <PgIconButton :label="t('gateCard.previous')" :size="28" @click="move(-1)">‹</PgIconButton>
        <span aria-hidden="true">{{ index + 1 }} / {{ gates.length }}</span>
        <PgIconButton :label="t('gateCard.next')" :size="28" @click="move(1)">›</PgIconButton>
      </nav>
    </div>
    <GateCard ref="card" :key="gate.gate_id" :gate="gate" :live="true" :waiting-for="waitingFor" :no-remember="noRemember" :cwd="cwd"
      @decide="decide"
      @freeze="emit('freeze', gate!.gate_id)" @thaw="emit('thaw', gate!.gate_id)" />
  </section>
</template>

<style scoped lang="scss">
/* The bar adds no surface of its own: the card is the surface. It is a size
   container so the card can stack its buttons in a narrow column. */
.approval-bar { display: flex; flex: 0 1 auto; flex-direction: column; min-width: 0; container-type: inline-size; }
/* When the column it sits in is short, the card shrinks (GateCard: its body
   scrolls) rather than pushing the composer out of the window. */
.approval-bar > * { flex: 0 0 auto; }
.approval-bar > .gate { flex: 0 1 auto; }
.approval-meta { display: flex; align-items: center; gap: 8px; min-height: 24px; padding: 0 4px 6px; font-size: 0.75rem; line-height: 1.125rem; color: var(--el-text-color-secondary); }
.approval-origin { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.approval-spacer { flex: 1 1 auto; }
.approval-pager { display: flex; flex: 0 0 auto; align-items: center; gap: 6px; font-variant-numeric: tabular-nums; white-space: nowrap; }
/* Phone-wide the card is a sheet from edge to edge (GateCard): the line above it keeps the page's sixteen. */
@media (max-width: 599px) {
  .compose-col > .approval-bar > .approval-meta { padding: 0 16px 6px; }
}
</style>

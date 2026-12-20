<script lang="ts">
/** Requests already said aloud on this page: a card drawn again is not news. */
const said = new Set<string>();
</script>

<script setup lang="ts">
import { computed, onMounted, provide, ref } from "vue";
import { useI18n } from "vue-i18n";
import { api } from "@/api/client";
import { announce } from "@/agent/announcer";
import type { PendingGate } from "@/api/types";
import { approvalUiKey, type ApprovalUiState } from "@/agent/approvalState";
import GateCard from "../GateCard.vue";

/**
 * Another member's Agent waits for the viewer's confirmation (the viewer
 * asked it): the card, on the group chat page itself. It used to take a trip
 * to that Agent's conversation; the decision is the same call on that
 * Agent's session, which the host allows the run's driver and the owner.
 *
 * The card is board 01's, as anywhere: what will run or change, then the
 * buttons. Every call is confirmed on its own in a room, so nothing is
 * offered to remember. It answers its own buttons only, not the page's Enter
 * and Esc, which belong to the composer's own card.
 *
 * The page provides its own approval state for its own session's cards; this
 * card is about another session, so it carries its own.
 */
const props = defineProps<{
  sessionId: string;
  gate: PendingGate;
  /** The other Agent's name, for the screen reader's label of the region. */
  agent: string;
}>();
const { t } = useI18n();

const pending = ref<Record<string, boolean>>({});
const errors = ref<Record<string, string>>({});
const state: ApprovalUiState = {
  pending,
  errors,
  activeGateIds: computed(() => new Set([props.gate.gate_id])),
  serverOffset: ref(null),
  canDecide: true,
  sessionId: computed(() => props.sessionId),
};
provide(approvalUiKey, state);

const message = (e: unknown) => (e instanceof Error ? e.message : String(e));
async function decide(choice: { allow: boolean; args?: unknown; reason?: string }) {
  const id = props.gate.gate_id;
  if (pending.value[id]) return;
  pending.value = { ...pending.value, [id]: true };
  errors.value = { ...errors.value, [id]: "" };
  try {
    // Nothing to remember in a room: the host refuses it anyway.
    await api.decideGate(props.sessionId, id, choice.allow, { ...(choice.args === undefined ? {} : { args: choice.args }), ...(choice.reason ? { reason: choice.reason } : {}) });
  } catch (e) {
    errors.value = { ...errors.value, [id]: t("rooms.peerDecideFailed", { error: message(e) }) };
  } finally {
    pending.value = { ...pending.value, [id]: false };
  }
}
// "改一下再运行": the clock stops while the command is being rewritten.
async function clock(frozen: boolean) {
  try {
    if (frozen) await api.freezeGate(props.sessionId, props.gate.gate_id);
    else await api.thawGate(props.sessionId, props.gate.gate_id);
  } catch {
    // The card keeps counting down; the host decides on its own clock.
  }
}
const label = computed(() => t("rooms.peerGateRegion", { agent: props.agent }));

// Said at once when it comes up, as the composer's own card is
// (ApprovalBar): nothing else on the page tells a screen reader that someone
// waits. Without the keys that card names: here Enter and Esc answer the card
// only while it has focus, and Enter in the composer sends a message.
onMounted(() => {
  if (said.has(props.gate.gate_id)) return;
  said.add(props.gate.gate_id);
  announce(label.value, { now: true });
});
</script>

<template>
  <section class="room-peer-gate" role="region" :aria-label="label" data-testid="room-peer-gate">
    <GateCard :gate="gate" :live="true" no-remember @decide="decide" @freeze="clock(true)" @thaw="clock(false)" />
  </section>
</template>

<style scoped>
/* Eight under the line that says it waits for the viewer. */
.room-peer-gate {
  margin: 8px 0 0;
}
/* Enter and Esc answer the card while it has focus, and only then: with the
   keyboard in the composer Enter sends a message. So the keycaps on the
   buttons are drawn while the card has focus and not before (they used to
   promise a key that did something else). A phone has no keys to name
   (ui-details 13), as on the composer's own card. */
.room-peer-gate:not(:focus-within) :deep(.gate-actions kbd) {
  display: none;
}
@media (max-width: 599px) {
  .room-peer-gate :deep(.gate-actions kbd) {
    display: none;
  }
}
</style>
